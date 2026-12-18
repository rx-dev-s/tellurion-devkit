package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tellurion-devkit/internal/isolateddb"
)

const (
	exitOK    = 0
	exitFail  = 1
	exitUsage = 2
)

type Config struct {
	Action string
	File   string
	DSN    string
	DryRun bool
	JSON   bool
}

// Gateway / Tx 让写库路径可注入假实现：负控测试要证明「校验失败时根本没连库」。
type Gateway interface {
	Begin(ctx context.Context) (Tx, error)
	Close()
}

type Tx interface {
	Exec(ctx context.Context, sql string, args ...any) (int64, error)
	Commit(ctx context.Context) error
	Rollback(ctx context.Context) error
}

type Deps struct {
	Connect func(ctx context.Context, dsn string) (Gateway, error)
}

type TableSummary struct {
	Table    string `json:"table"`
	Inserted int64  `json:"inserted"`
	Deleted  int64  `json:"deleted"`
}

type Result struct {
	OK       bool              `json:"ok"`
	Action   string            `json:"action"`
	DryRun   bool              `json:"dry_run"`
	Scenario string            `json:"scenario"`
	Scope    string            `json:"scope"`
	Target   string            `json:"target"`
	Tables   []TableSummary    `json:"tables"`
	Exports  map[string]string `json:"exports,omitempty"`
}

func main() {
	os.Exit(mainWith(os.Args[1:], os.Getenv, os.Stdout, os.Stderr, Deps{Connect: connectPG}))
}

func mainWith(args []string, getenv func(string) string, stdout, stderr io.Writer, deps Deps) int {
	cfg, err := parseConfig(args, getenv)
	if err != nil {
		fmt.Fprintf(stderr, "fixture-loader: FAIL — %v\n", err)
		return exitUsage
	}
	target, err := isolateddb.ValidateDSN(cfg.DSN)
	if err != nil {
		fmt.Fprintf(stderr, "fixture-loader: FAIL — 隔离库校验未通过（拒绝写入）：%v\n", err)
		return exitFail
	}
	sc, err := loadScenario(cfg.File)
	if err != nil {
		fmt.Fprintf(stderr, "fixture-loader: FAIL — %v\n", err)
		return exitFail
	}
	plan, err := BuildPlan(sc, cfg.Action)
	if err != nil {
		fmt.Fprintf(stderr, "fixture-loader: FAIL — 场景校验未通过：%v\n", err)
		return exitFail
	}

	res := Result{
		Action:   cfg.Action,
		DryRun:   cfg.DryRun,
		Scenario: plan.Scenario,
		Scope:    plan.Scope,
		Target:   isolateddb.MaskDSN(target),
		Tables:   []TableSummary{},
		Exports:  plan.Exports,
	}
	if cfg.DryRun {
		res.Tables = plannedSummaries(plan)
		res.OK = true
	} else {
		if deps.Connect == nil {
			fmt.Fprintln(stderr, "fixture-loader: FAIL — 未注入数据库连接器")
			return exitFail
		}
		ctx := context.Background()
		gw, err := deps.Connect(ctx, cfg.DSN)
		if err != nil {
			fmt.Fprintf(stderr, "fixture-loader: FAIL — 连接隔离库失败：%v\n", err)
			return exitFail
		}
		defer gw.Close()
		tables, err := executePlan(ctx, gw, plan)
		if err != nil {
			fmt.Fprintf(stderr, "fixture-loader: FAIL — %v\n", err)
			return exitFail
		}
		res.Tables = tables
		res.OK = true
	}

	if cfg.JSON {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
	} else {
		printResult(stdout, res)
	}
	return exitOK
}

func parseConfig(args []string, getenv func(string) string) (Config, error) {
	cfg := Config{
		DSN: strings.TrimSpace(getenv("FIXTURE_DATABASE_DSN")),
	}
	rest := args
	if len(rest) > 0 && (rest[0] == actionApply || rest[0] == actionCleanup) {
		cfg.Action = rest[0]
		rest = rest[1:]
	}
	fs := flag.NewFlagSet("fixture-loader", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&cfg.Action, "action", cfg.Action, "apply | cleanup")
	fs.StringVar(&cfg.File, "file", cfg.File, "声明式场景 JSON 文件")
	fs.StringVar(&cfg.DSN, "dsn", cfg.DSN, "隔离库 DSN（缺省取 FIXTURE_DATABASE_DSN）")
	fs.BoolVar(&cfg.DryRun, "dry-run", cfg.DryRun, "只输出计划，不连接数据库")
	fs.BoolVar(&cfg.JSON, "json", cfg.JSON, "JSON 输出")
	if err := fs.Parse(rest); err != nil {
		return cfg, err
	}
	if fs.NArg() > 0 {
		return cfg, fmt.Errorf("多余参数：%v", fs.Args())
	}
	if cfg.Action == "" {
		return cfg, fmt.Errorf("缺少动作：usage: fixture-loader apply|cleanup --file <scenario.json> --dsn <isolated-dsn> [--dry-run] [--json]")
	}
	if cfg.Action != actionApply && cfg.Action != actionCleanup {
		return cfg, fmt.Errorf("未知动作 %q（只允许 apply / cleanup）", cfg.Action)
	}
	if strings.TrimSpace(cfg.File) == "" {
		return cfg, fmt.Errorf("缺少 --file（声明式场景 JSON 文件）")
	}
	if strings.TrimSpace(cfg.DSN) == "" {
		return cfg, fmt.Errorf("缺少 DSN：--dsn 或 FIXTURE_DATABASE_DSN")
	}
	return cfg, nil
}

func plannedSummaries(plan *Plan) []TableSummary {
	agg := newTableAgg()
	for _, op := range plan.Ops {
		switch op.Kind {
		case opInsert:
			agg.add(op.Table, 1, 0)
		case opDelete:
			agg.add(op.Table, 0, 1)
		}
	}
	return agg.list()
}

func executePlan(ctx context.Context, gw Gateway, plan *Plan) ([]TableSummary, error) {
	agg := newTableAgg()
	if len(plan.Ops) == 0 {
		return agg.list(), nil
	}
	tx, err := gw.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("开启事务失败：%w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(ctx)
		}
	}()
	for i, op := range plan.Ops {
		n, err := tx.Exec(ctx, op.SQL, op.Args...)
		if err != nil {
			return nil, fmt.Errorf("第 %d 条语句（%s %s）失败：%w", i+1, op.Kind, op.Table, err)
		}
		switch op.Kind {
		case opInsert:
			agg.add(op.Table, n, 0)
		case opDelete:
			agg.add(op.Table, 0, n)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("提交事务失败：%w", err)
	}
	committed = true
	return agg.list(), nil
}

type tableAgg struct {
	order []string
	rows  map[string]*TableSummary
}

func newTableAgg() *tableAgg {
	return &tableAgg{rows: map[string]*TableSummary{}}
}

func (a *tableAgg) add(table string, inserted, deleted int64) {
	row, ok := a.rows[table]
	if !ok {
		row = &TableSummary{Table: table}
		a.rows[table] = row
		a.order = append(a.order, table)
	}
	row.Inserted += inserted
	row.Deleted += deleted
}

func (a *tableAgg) list() []TableSummary {
	out := make([]TableSummary, 0, len(a.order))
	for _, t := range a.order {
		out = append(out, *a.rows[t])
	}
	return out
}

func printResult(w io.Writer, res Result) {
	mode := "execute"
	if res.DryRun {
		mode = "dry-run"
	}
	fmt.Fprintf(w, "fixture-loader: OK — action=%s mode=%s scenario=%s scope=%s target=%s\n",
		res.Action, mode, res.Scenario, res.Scope, res.Target)
	if res.DryRun {
		fmt.Fprintln(w, "  (dry-run：以下为计划行数，未连接数据库)")
	}
	for _, t := range res.Tables {
		fmt.Fprintf(w, "  %-32s inserted=%d deleted=%d\n", t.Table, t.Inserted, t.Deleted)
	}
	for _, k := range sortedKeys(res.Exports) {
		fmt.Fprintf(w, "  export %s=%s\n", k, res.Exports[k])
	}
}

type pgGateway struct{ pool *pgxpool.Pool }

func connectPG(ctx context.Context, dsn string) (Gateway, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	return &pgGateway{pool: pool}, nil
}

func (g *pgGateway) Begin(ctx context.Context) (Tx, error) {
	tx, err := g.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &pgTx{tx: tx}, nil
}

func (g *pgGateway) Close() { g.pool.Close() }

type pgTx struct{ tx pgx.Tx }

func (t *pgTx) Exec(ctx context.Context, sql string, args ...any) (int64, error) {
	tag, err := t.tx.Exec(ctx, sql, args...)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
func (t *pgTx) Commit(ctx context.Context) error   { return t.tx.Commit(ctx) }
func (t *pgTx) Rollback(ctx context.Context) error { return t.tx.Rollback(ctx) }
