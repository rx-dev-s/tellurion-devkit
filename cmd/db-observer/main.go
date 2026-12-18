package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"tellurion-devkit/internal/isolateddb"
)

const (
	exitOK    = 0
	exitFail  = 1
	exitUsage = 2

	defaultLimit = 100
	maxLimit     = 1000
)

type Config struct {
	DSN            string
	Template       string
	SQL            string
	ListTemplates  bool
	RunID          string
	ProtocolHash   string
	TrialID        string
	DefinitionHash string
	Limit          int
}

type Fetcher interface {
	QueryReadOnly(ctx context.Context, sql string, args []any) (columns []string, rows [][]any, err error)
	Close()
}

type Deps struct {
	Connect func(ctx context.Context, dsn string) (Fetcher, error)
}

type Output struct {
	OK        bool             `json:"ok"`
	Template  string           `json:"template,omitempty"`
	CustomSQL bool             `json:"custom_sql,omitempty"`
	Target    string           `json:"target"`
	SQL       string           `json:"sql"`
	Columns   []string         `json:"columns"`
	Rows      []map[string]any `json:"rows"`
	RowCount  int              `json:"row_count"`
}

type TemplatesOutput struct {
	OK        bool           `json:"ok"`
	Templates []TemplateInfo `json:"templates"`
}

func main() {
	os.Exit(mainWith(os.Args[1:], os.Getenv, os.Stdout, os.Stderr, Deps{Connect: connectPG}))
}

func mainWith(args []string, getenv func(string) string, stdout, stderr io.Writer, deps Deps) int {
	cfg, err := parseConfig(args, getenv)
	if err != nil {
		fmt.Fprintf(stderr, "db-observer: FAIL — %v\n", err)
		return exitUsage
	}
	if cfg.ListTemplates {
		out := TemplatesOutput{OK: true, Templates: make([]TemplateInfo, 0, len(templates))}
		for _, t := range templates {
			out.Templates = append(out.Templates, TemplateInfo{Name: t.Name, Description: t.Description, SQL: t.SQL})
		}
		writeJSON(stdout, out)
		return exitOK
	}
	target, err := isolateddb.ValidateDSN(cfg.DSN)
	if err != nil {
		fmt.Fprintf(stderr, "db-observer: FAIL — 隔离库校验未通过（拒绝查询）：%v\n", err)
		return exitFail
	}

	var (
		sqlText  string
		sqlArgs  []any
		tmplName string
		custom   bool
	)
	filters := Filters{
		RunID:          strings.TrimSpace(cfg.RunID),
		ProtocolHash:   strings.TrimSpace(cfg.ProtocolHash),
		TrialID:        strings.TrimSpace(cfg.TrialID),
		DefinitionHash: strings.TrimSpace(cfg.DefinitionHash),
		Limit:          cfg.Limit,
	}
	if strings.TrimSpace(cfg.SQL) != "" {
		clean, err := ValidateReadOnlySQL(cfg.SQL)
		if err != nil {
			fmt.Fprintf(stderr, "db-observer: FAIL — 拒绝 SQL：%v\n", err)
			return exitFail
		}
		sqlText = clean
		custom = true
	} else {
		def, ok := findTemplate(cfg.Template)
		if !ok {
			fmt.Fprintf(stderr, "db-observer: FAIL — 未知模板 %q（可用：%s）\n", cfg.Template, templateNames())
			return exitUsage
		}
		clean, err := ValidateReadOnlySQL(def.SQL)
		if err != nil {
			fmt.Fprintf(stderr, "db-observer: FAIL — 模板 SQL 未通过只读校验：%v\n", err)
			return exitFail
		}
		sqlText = clean
		sqlArgs = def.Args(filters)
		tmplName = def.Name
	}

	if deps.Connect == nil {
		fmt.Fprintln(stderr, "db-observer: FAIL — 未注入数据库连接器")
		return exitFail
	}
	ctx := context.Background()
	fetcher, err := deps.Connect(ctx, cfg.DSN)
	if err != nil {
		fmt.Fprintf(stderr, "db-observer: FAIL — 连接隔离库失败：%v\n", err)
		return exitFail
	}
	defer fetcher.Close()
	columns, rawRows, err := fetcher.QueryReadOnly(ctx, sqlText, sqlArgs)
	if err != nil {
		fmt.Fprintf(stderr, "db-observer: FAIL — 只读查询失败：%v\n", err)
		return exitFail
	}
	rows := make([]map[string]any, 0, len(rawRows))
	for _, vals := range rawRows {
		row := make(map[string]any, len(columns))
		for i, col := range columns {
			if i < len(vals) {
				row[col] = normalizeValue(vals[i])
			} else {
				row[col] = nil
			}
		}
		rows = append(rows, row)
	}
	if columns == nil {
		columns = []string{}
	}
	out := Output{
		OK:        true,
		Template:  tmplName,
		CustomSQL: custom,
		Target:    isolateddb.MaskDSN(target),
		SQL:       sqlText,
		Columns:   columns,
		Rows:      rows,
		RowCount:  len(rows),
	}
	writeJSON(stdout, out)
	return exitOK
}

func parseConfig(args []string, getenv func(string) string) (Config, error) {
	dsn := strings.TrimSpace(getenv("DB_OBSERVER_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(getenv("FIXTURE_DATABASE_DSN"))
	}
	cfg := Config{DSN: dsn, Limit: defaultLimit}
	fs := flag.NewFlagSet("db-observer", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&cfg.DSN, "dsn", cfg.DSN, "隔离库 DSN（缺省取 DB_OBSERVER_DSN，再退到 FIXTURE_DATABASE_DSN）")
	fs.StringVar(&cfg.Template, "template", "", "白名单模板名（--list-templates 查看）")
	fs.StringVar(&cfg.SQL, "sql", "", "自定义只读 SELECT（单条；与 --template 互斥）")
	fs.BoolVar(&cfg.ListTemplates, "list-templates", false, "列出白名单模板并退出（不需要 DSN）")
	fs.StringVar(&cfg.RunID, "run-id", "", "按 run_id 过滤（reference_runs/run_provenance/explore_runs/run_evidence）")
	fs.StringVar(&cfg.ProtocolHash, "protocol-hash", "", "按 protocol_hash 过滤（research_attempts）")
	fs.StringVar(&cfg.TrialID, "trial-id", "", "按 trial_id 过滤（research_attempts）")
	fs.StringVar(&cfg.DefinitionHash, "definition-hash", "", "按 definition_hash 过滤（promotion_transitions/promotion_reviews）")
	fs.IntVar(&cfg.Limit, "limit", cfg.Limit, "最多返回行数（1..1000）")
	if err := fs.Parse(args); err != nil {
		return cfg, err
	}
	if fs.NArg() > 0 {
		return cfg, fmt.Errorf("多余参数：%v", fs.Args())
	}
	if cfg.ListTemplates {
		return cfg, nil
	}
	cfg.Template = strings.TrimSpace(cfg.Template)
	cfg.SQL = strings.TrimSpace(cfg.SQL)
	if cfg.Template == "" && cfg.SQL == "" {
		return cfg, fmt.Errorf("缺少 --template 或 --sql（或 --list-templates）")
	}
	if cfg.Template != "" && cfg.SQL != "" {
		return cfg, fmt.Errorf("--template 与 --sql 互斥")
	}
	if strings.TrimSpace(cfg.DSN) == "" {
		return cfg, fmt.Errorf("缺少 DSN：--dsn 或 DB_OBSERVER_DSN / FIXTURE_DATABASE_DSN")
	}
	if cfg.Limit < 1 || cfg.Limit > maxLimit {
		return cfg, fmt.Errorf("--limit 必须在 1..%d（当前 %d）", maxLimit, cfg.Limit)
	}
	return cfg, nil
}

func writeJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func normalizeValue(v any) any {
	if v == nil {
		return nil
	}
	switch x := v.(type) {
	case []byte:
		if utf8.Valid(x) {
			return string(x)
		}
		return base64.StdEncoding.EncodeToString(x)
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	}
	if b, err := json.Marshal(v); err == nil {
		var out any
		if json.Unmarshal(b, &out) == nil {
			return out
		}
	}
	return fmt.Sprint(v)
}

type pgFetcher struct{ conn *pgx.Conn }

func connectPG(ctx context.Context, dsn string) (Fetcher, error) {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Exec(ctx, "SET default_transaction_read_only = on"); err != nil {
		_ = conn.Close(ctx)
		return nil, fmt.Errorf("设置会话只读失败：%w", err)
	}
	return &pgFetcher{conn: conn}, nil
}

func (f *pgFetcher) Close() {
	_ = f.conn.Close(context.Background())
}

func (f *pgFetcher) QueryReadOnly(ctx context.Context, sql string, args []any) ([]string, [][]any, error) {
	tx, err := f.conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, nil, fmt.Errorf("开启只读事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	fields := rows.FieldDescriptions()
	columns := make([]string, len(fields))
	for i, f := range fields {
		columns[i] = f.Name
	}
	out := [][]any{}
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return nil, nil, err
		}
		out = append(out, vals)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return columns, out, nil
}
