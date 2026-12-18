package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const isolatedDSN = "postgres://postgres:secret@127.0.0.1:15432/env_rounda"

type recordedOp struct {
	sql  string
	args []any
}

type fakeTx struct {
	ops        []recordedOp
	failAt     int
	failErr    error
	committed  bool
	rolledBack bool
}

func (t *fakeTx) Exec(_ context.Context, sql string, args ...any) (int64, error) {
	if t.failAt > 0 && len(t.ops)+1 == t.failAt {
		return 0, t.failErr
	}
	t.ops = append(t.ops, recordedOp{sql: sql, args: append([]any(nil), args...)})
	return 1, nil
}
func (t *fakeTx) Commit(context.Context) error   { t.committed = true; return nil }
func (t *fakeTx) Rollback(context.Context) error { t.rolledBack = true; return nil }

type fakeGateway struct {
	tx     *fakeTx
	calls  int
	closed bool
}

func (g *fakeGateway) Begin(context.Context) (Tx, error) {
	g.calls++
	return g.tx, nil
}
func (g *fakeGateway) Close() { g.closed = true }

func runMain(t *testing.T, args []string, env map[string]string, deps Deps) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := mainWith(args, func(k string) string { return env[k] }, &stdout, &stderr, deps)
	return code, stdout.String(), stderr.String()
}

func TestSampleScenarioApplyPlanCoversAllFixtures(t *testing.T) {
	sc, err := loadScenario("testdata/round-a.json")
	if err != nil {
		t.Fatalf("loadScenario: %v", err)
	}
	plan, err := BuildPlan(sc, actionApply)
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	wantTables := []string{
		"market.trading_calendar", "market.stocks", "market.stock_sector_map",
		"market.ohlcv_daily_qfq", "market.index_daily",
		"quant.paper_equity", "quant.turnover_budget_days", "quant.decision_ledger",
		"run.walk_forward_reports", "run.parent_jobs",
		"run.backtest_jobs", "run.run_evidence",
		"run.strategy_promotions", "run.promotion_reviews",
	}
	counts := map[string]int{}
	for _, op := range plan.Ops {
		counts[op.Table]++
	}
	for _, table := range wantTables {
		if counts[table] == 0 {
			t.Errorf("apply plan 缺少表 %s 的语句", table)
		}
	}
	if counts["market.trading_calendar"] != 6 {
		t.Errorf("trading_calendar 行数=%d，期望 6（1 条显式 + 5 个工作日）", counts["market.trading_calendar"])
	}
	for _, key := range []string{"DECISION_ID", "CLIENT_ORDER_ID", "SYMBOL", "ABSENT_RUN_ID", "NOT_EVALUATED_RUN_ID", "UNAVAILABLE_RUN_ID", "DEFINITION_HASH", "WF_ID", "PARENT_JOB_ID"} {
		if plan.Exports[key] == "" {
			t.Errorf("exports 缺少 %s", key)
		}
	}
	if plan.Exports["DECISION_ID"] != "0123456789abcdef0123456789abcdef" {
		t.Errorf("DECISION_ID=%q", plan.Exports["DECISION_ID"])
	}
	if plan.Exports["SYMBOL"] != "600000.SH" {
		t.Errorf("SYMBOL=%q", plan.Exports["SYMBOL"])
	}

	// PIT 列必须真进 SQL 参数：显式 visible_at 保留，缺省值为当日 15:00+08:00。
	foundDefaultPIT := false
	for _, op := range plan.Ops {
		if op.Table != "market.ohlcv_daily_qfq" {
			continue
		}
		visibleAt, ok := op.Args[9].(time.Time)
		if !ok || visibleAt.IsZero() {
			t.Fatalf("daily bar 的 visible_at 参数不是时间：%#v", op.Args[9])
		}
		if op.Args[0] == "000001.SZ" {
			want := time.Date(2026, 12, 17, 15, 0, 0, 0, time.FixedZone("CST", 8*3600)).UTC()
			if !visibleAt.Equal(want) {
				t.Errorf("缺省 visible_at=%s，期望 %s", visibleAt, want)
			}
			foundDefaultPIT = true
		}
	}
	if !foundDefaultPIT {
		t.Error("未找到第二条 daily bar 的 PIT 断言")
	}
}

func TestCleanupPlanIsFKSafeAndDeletesScenarioKeys(t *testing.T) {
	sc, err := loadScenario("testdata/round-a.json")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := BuildPlan(sc, actionCleanup)
	if err != nil {
		t.Fatalf("BuildPlan cleanup: %v", err)
	}
	lastEvidence := -1
	firstJob := -1
	for i, op := range plan.Ops {
		if op.Kind != opDelete {
			t.Fatalf("cleanup 含非 delete 语句：%s %s", op.Kind, op.Table)
		}
		if op.Table == "run.run_evidence" {
			lastEvidence = i
		}
		if op.Table == "run.backtest_jobs" && firstJob < 0 {
			firstJob = i
		}
	}
	if lastEvidence < 0 || firstJob < 0 || lastEvidence >= firstJob {
		t.Fatalf("FK 顺序错误：run.run_evidence 最后位置=%d，run.backtest_jobs 首个位置=%d", lastEvidence, firstJob)
	}
}

func TestDryRunDoesNotConnectAndPrintsPerTableRows(t *testing.T) {
	gw := &fakeGateway{tx: &fakeTx{}}
	code, stdout, stderr := runMain(t, []string{
		"apply", "--file", "testdata/round-a.json", "--dsn", isolatedDSN, "--dry-run", "--json",
	}, nil, Deps{Connect: func(context.Context, string) (Gateway, error) {
		t.Error("dry-run 不应建立数据库连接")
		return gw, nil
	}})
	if code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, stderr)
	}
	var res Result
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("decode result: %v\n%s", err, stdout)
	}
	if !res.OK || !res.DryRun || res.Action != actionApply {
		t.Fatalf("result=%+v", res)
	}
	if strings.Contains(stdout, "secret") {
		t.Fatalf("输出泄露了 DSN 密码：%s", stdout)
	}
	if !strings.Contains(res.Target, "env_rounda") {
		t.Fatalf("target=%q", res.Target)
	}
	if len(res.Tables) == 0 {
		t.Fatal("dry-run 未输出每表行数")
	}
	total := int64(0)
	for _, row := range res.Tables {
		total += row.Inserted + row.Deleted
	}
	if total == 0 {
		t.Fatal("dry-run 计划行数为 0")
	}
}

func TestApplyExecutesInTransactionAndReportsActualRows(t *testing.T) {
	tx := &fakeTx{}
	gw := &fakeGateway{tx: tx}
	code, stdout, stderr := runMain(t, []string{
		"apply", "--file", "testdata/round-a.json", "--dsn", isolatedDSN, "--json",
	}, nil, Deps{Connect: func(context.Context, string) (Gateway, error) { return gw, nil }})
	if code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, stderr)
	}
	if !tx.committed || tx.rolledBack {
		t.Fatalf("事务状态 committed=%v rolledBack=%v", tx.committed, tx.rolledBack)
	}
	if !gw.closed {
		t.Fatal("未关闭连接")
	}
	sc, _ := loadScenario("testdata/round-a.json")
	plan, _ := BuildPlan(sc, actionApply)
	if len(tx.ops) != len(plan.Ops) {
		t.Fatalf("执行语句数=%d，计划=%d", len(tx.ops), len(plan.Ops))
	}
	var res Result
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatal(err)
	}
	var inserted, deleted int64
	for _, row := range res.Tables {
		inserted += row.Inserted
		deleted += row.Deleted
	}
	wantInsert, wantDelete := 0, 0
	for _, op := range plan.Ops {
		if op.Kind == opInsert {
			wantInsert++
		} else {
			wantDelete++
		}
	}
	if inserted != int64(wantInsert) || deleted != int64(wantDelete) {
		t.Fatalf("实际行数 inserted=%d/%d deleted=%d/%d", inserted, wantInsert, deleted, wantDelete)
	}
}

func TestApplyFailureRollsBackAndExitsNonzero(t *testing.T) {
	tx := &fakeTx{failAt: 2, failErr: errors.New("boom")}
	gw := &fakeGateway{tx: tx}
	code, stdout, stderr := runMain(t, []string{
		"apply", "--file", "testdata/round-a.json", "--dsn", isolatedDSN, "--json",
	}, nil, Deps{Connect: func(context.Context, string) (Gateway, error) { return gw, nil }})
	if code == exitOK {
		t.Fatal("写库失败时 exit 必须非零")
	}
	if !tx.rolledBack || tx.committed {
		t.Fatalf("失败未回滚：committed=%v rolledBack=%v", tx.committed, tx.rolledBack)
	}
	if stdout != "" {
		t.Fatalf("失败时不应输出成功 JSON：%s", stdout)
	}
	if !strings.Contains(stderr, "boom") {
		t.Fatalf("stderr 未包含根因：%s", stderr)
	}
}

func TestRejectsNonIsolatedTargetBeforeConnect(t *testing.T) {
	badDSNs := []string{
		"postgres://postgres:secret@127.0.0.1:15432/tellurion",
		"postgres://postgres:secret@127.0.0.1:15432/tellurion-next",
		"postgres://postgres:secret@tellurion-next-pg-1:5432/env_rounda",
		"postgres://postgres:secret@127.0.0.1:15432/mydb",
	}
	for _, dsn := range badDSNs {
		t.Run(dsn, func(t *testing.T) {
			for _, action := range []string{"apply", "cleanup"} {
				connectCalled := false
				code, stdout, stderr := runMain(t, []string{
					action, "--file", "testdata/round-a.json", "--dsn", dsn,
				}, nil, Deps{Connect: func(context.Context, string) (Gateway, error) {
					connectCalled = true
					return &fakeGateway{tx: &fakeTx{}}, nil
				}})
				if code == exitOK {
					t.Fatalf("负控失败：%s 对非隔离 DSN %q 仍返回 0", action, dsn)
				}
				if connectCalled {
					t.Fatalf("负控失败：%s 在拒绝前就建立了数据库连接", action)
				}
				if stdout != "" {
					t.Fatalf("被拒绝时 stdout 应为空：%s", stdout)
				}
				if !strings.Contains(stderr, "隔离库") && !strings.Contains(stderr, "tellurion-next") {
					t.Fatalf("stderr 未说明隔离拒绝：%s", stderr)
				}
			}
		})
	}
}

func TestScenarioValidationRejectsBadInput(t *testing.T) {
	valid := func() Scenario {
		return Scenario{
			SchemaVersion: 1,
			Scenario:      "unit",
			Scope:         "v3e2e_unit",
			Anchor:        "2026-12-17",
			Market: MarketFixture{
				Stocks:    []StockRow{{Symbol: "600000.SH", Name: "x", Exchange: "SSE", ListDate: "1999-11-10"}},
				SectorMap: []SectorMapRow{{Symbol: "600000.SH", SectorCode: "BK", SectorName: "bank", VisibleAt: "2026-01-01T00:00:00Z"}},
				DailyBars: []DailyBarRow{{Symbol: "600000.SH", TradeDate: "2026-12-17", Open: 1, High: 2, Low: 0.5, Close: 1.5}},
			},
		}
	}
	cases := []struct {
		name   string
		mutate func(*Scenario)
		want   string
	}{
		{"schema_version", func(s *Scenario) { s.SchemaVersion = 2 }, "schema_version"},
		{"scope", func(s *Scenario) { s.Scope = "BAD SCOPE" }, "scope"},
		{"sector visible_at required", func(s *Scenario) { s.Market.SectorMap[0].VisibleAt = "" }, "visible_at"},
		{"ohlc high<low", func(s *Scenario) { s.Market.DailyBars[0].High = 0.1 }, "high < low"},
		{"decision id", func(s *Scenario) {
			s.RebalanceDecisions = []RebalanceDecisionFixture{{
				DecisionID: "xyz", RunID: "r", PolicyHash: strings.Repeat("1", 64),
				DatasetSnapshotHash: strings.Repeat("2", 64), InfoSetHash: strings.Repeat("3", 64),
				FromPortfolioHash: strings.Repeat("5", 64), TargetPortfolioHash: strings.Repeat("6", 64),
				DefinitionHash: strings.Repeat("0", 64), AsOf: "2026-12-17T07:00:00Z",
				Orders: []OrderLegFixture{{Symbol: "600000.SH", Side: "buy", ToWeight: 0.1}},
			}}
		}, "decision_id"},
		{"decision failure with orders", func(s *Scenario) {
			s.RebalanceDecisions = []RebalanceDecisionFixture{{
				DecisionID: strings.Repeat("a", 32), RunID: "r", PolicyHash: strings.Repeat("1", 64),
				DatasetSnapshotHash: strings.Repeat("2", 64), InfoSetHash: strings.Repeat("3", 64),
				FromPortfolioHash: strings.Repeat("5", 64), TargetPortfolioHash: strings.Repeat("6", 64),
				DefinitionHash: strings.Repeat("0", 64), AsOf: "2026-12-17T07:00:00Z",
				FailureReason: "no_price", Orders: []OrderLegFixture{{Symbol: "600000.SH", Side: "buy", ToWeight: 0.1}},
			}}
		}, "orders 必须为空"},
		{"wfa locked without lock", func(s *Scenario) {
			s.WFAParents = []WFAParentFixture{{
				ParentJobID: "p", PlanCanonical: "{}", Status: "completed", OOSStatus: "locked",
			}}
		}, "test_window_lock"},
		{"wfa report missing request", func(s *Scenario) {
			s.WFAReports = []WFAReportFixture{{WFID: "w", Status: "completed", WindowConfig: map[string]any{}}}
		}, "request_json"},
		{"promotion stage", func(s *Scenario) {
			s.PromotionTransitions = []PromotionTransitionFixture{{
				DefinitionHash: strings.Repeat("9", 64), FromStage: "draft", ToStage: "unknown",
				Actor: "a", Reason: "r", DecidedAt: "2026-12-17T07:00:00Z",
			}}
		}, "to_stage"},
		{"promotion review role", func(s *Scenario) {
			s.PromotionReviews = []PromotionReviewFixture{{
				Chain: "investment", DefinitionHash: strings.Repeat("9", 64), Reviewer: "r",
				Role: "boss", Decision: "approved", DecidedAt: "2026-12-17T07:00:00Z",
			}}
		}, "role"},
		{"tri_state duplicate", func(s *Scenario) {
			s.TriState = TriStateFixture{
				Absent:       []TriStateAbsent{{RunID: "dup"}},
				NotEvaluated: []TriStateNotEvaluated{{RunID: "dup"}},
			}
		}, "同时出现"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sc := valid()
			tc.mutate(&sc)
			_, err := BuildPlan(&sc, actionApply)
			if err == nil {
				t.Fatalf("负控失败：期望校验报错 %q，却通过", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("错误 %q 未包含 %q", err.Error(), tc.want)
			}
		})
	}
}

func TestLoadScenarioRejectsUnknownField(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(path, []byte(`{"schema_version":1,"scenario":"x","scope":"v3e2e_x","typo_field":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadScenario(path); err == nil || !strings.Contains(err.Error(), "typo_field") {
		t.Fatalf("未知字段未被拒绝：%v", err)
	}
}
