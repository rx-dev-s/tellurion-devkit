package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

type fakeFetcher struct {
	columns []string
	rows    [][]any
	err     error
	gotSQL  string
	gotArgs []any
	calls   int
	closed  bool
}

func (f *fakeFetcher) QueryReadOnly(_ context.Context, sql string, args []any) ([]string, [][]any, error) {
	f.calls++
	f.gotSQL = sql
	f.gotArgs = args
	return f.columns, f.rows, f.err
}
func (f *fakeFetcher) Close() { f.closed = true }

func runObserver(t *testing.T, args []string, env map[string]string, deps Deps) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := mainWith(args, func(k string) string { return env[k] }, &stdout, &stderr, deps)
	return code, stdout.String(), stderr.String()
}

func TestTemplatesCoverRequiredTablesAndAreReadOnly(t *testing.T) {
	required := map[string]string{
		"reference_runs":    "quant.reference_runs",
		"run_provenance":    "quant.run_provenance",
		"explore_runs":      "ai.explore_runs",
		"research_attempts": "run.research_trials",
	}
	for _, def := range templates {
		if _, err := ValidateReadOnlySQL(def.SQL); err != nil {
			t.Errorf("模板 %s 未通过只读校验：%v", def.Name, err)
		}
		if def.Args == nil {
			t.Errorf("模板 %s 缺少参数构造函数", def.Name)
		}
	}
	for name, table := range required {
		def, ok := findTemplate(name)
		if !ok {
			t.Fatalf("缺少必需模板 %s", name)
		}
		if !strings.Contains(def.SQL, table) {
			t.Errorf("模板 %s 的 SQL 未覆盖表 %s", name, table)
		}
	}
}

func TestSQLGuardRejectsWriteAndDangerousStatements(t *testing.T) {
	bad := []string{
		"",
		"   ",
		"INSERT INTO quant.reference_runs (run_id) VALUES ('x')",
		"UPDATE quant.reference_runs SET engine='x'",
		"DELETE FROM quant.reference_runs",
		"DROP TABLE quant.reference_runs",
		"ALTER TABLE quant.reference_runs ADD COLUMN x int",
		"TRUNCATE run.run_evidence",
		"COPY quant.reference_runs TO '/tmp/x'",
		"CALL do_something()",
		"DO $$ BEGIN DELETE FROM quant.reference_runs; END $$",
		"SET default_transaction_read_only = off",
		"VACUUM quant.reference_runs",
		"SELECT 1; DELETE FROM quant.reference_runs",
		"SELECT 1; SELECT 2",
		"WITH x AS (DELETE FROM quant.reference_runs RETURNING *) SELECT * FROM x",
		"SELECT * INTO new_table FROM quant.reference_runs",
		"SELECT * FROM quant.reference_runs FOR UPDATE",
		"SELECT * FROM quant.reference_runs FOR SHARE",
		"SELECT nextval('seq')",
		"SELECT pg_terminate_backend(123)",
		"SELECT dblink('x', 'DELETE FROM t')",
		"SELECT 'unclosed",
		"SELECT /* unclosed",
	}
	for _, sql := range bad {
		if _, err := ValidateReadOnlySQL(sql); err == nil {
			t.Errorf("负控失败：应拒绝 SQL %q，却通过", sql)
		}
	}
	good := []string{
		"SELECT 1",
		"select run_id, created_at from quant.reference_runs",
		"WITH x AS (SELECT 1 AS n) SELECT n FROM x",
		"SELECT 1;",
		"SELECT '; DELETE FROM x' AS s",
		"SELECT $$DELETE$$ AS s",
		"SELECT \"delete\" FROM t",
		"SELECT 1 -- ; DELETE FROM x",
		"SELECT 1 /* ; DROP TABLE x */",
		"SELECT updated_at, deleted_at FROM t",
	}
	for _, sql := range good {
		if _, err := ValidateReadOnlySQL(sql); err != nil {
			t.Errorf("合法 SELECT 被误拒 %q：%v", sql, err)
		}
	}
}

func TestMainRejectsNonIsolatedTargetBeforeConnect(t *testing.T) {
	badDSNs := []string{
		"postgres://postgres:secret@127.0.0.1:15432/tellurion",
		"postgres://postgres:secret@127.0.0.1:15432/tellurion-next",
		"postgres://postgres:secret@tellurion-next-pg-1:5432/env_rounda",
		"postgres://postgres:secret@127.0.0.1:15432/mydb",
	}
	for _, dsn := range badDSNs {
		t.Run(dsn, func(t *testing.T) {
			connected := false
			code, stdout, stderr := runObserver(t, []string{
				"--template", "reference_runs", "--dsn", dsn,
			}, nil, Deps{Connect: func(context.Context, string) (Fetcher, error) {
				connected = true
				return &fakeFetcher{}, nil
			}})
			if code == exitOK {
				t.Fatalf("负控失败：非隔离 DSN %q 仍返回 0", dsn)
			}
			if connected {
				t.Fatal("负控失败：拒绝前就建立了数据库连接")
			}
			if stdout != "" {
				t.Fatalf("被拒绝时 stdout 应为空：%s", stdout)
			}
			if !strings.Contains(stderr, "隔离库") && !strings.Contains(stderr, "tellurion-next") {
				t.Fatalf("stderr 未说明隔离拒绝：%s", stderr)
			}
		})
	}
}

func TestMainRejectsWriteSQLBeforeConnect(t *testing.T) {
	connected := false
	code, _, stderr := runObserver(t, []string{
		"--sql", "DELETE FROM quant.reference_runs",
		"--dsn", "postgres://postgres:secret@127.0.0.1:15432/env_rounda",
	}, nil, Deps{Connect: func(context.Context, string) (Fetcher, error) {
		connected = true
		return &fakeFetcher{}, nil
	}})
	if code == exitOK {
		t.Fatal("负控失败：写 SQL 仍返回 0")
	}
	if connected {
		t.Fatal("负控失败：拒绝写 SQL 前就建立了连接")
	}
	if !strings.Contains(stderr, "只允许") && !strings.Contains(stderr, "写语句") {
		t.Fatalf("stderr 未说明只读拒绝：%s", stderr)
	}
}

func TestTemplateQueryOutputsJSONAndRowCount(t *testing.T) {
	now := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	ff := &fakeFetcher{
		columns: []string{"run_id", "engine", "metrics_json", "created_at"},
		rows: [][]any{
			{"run-1", "backtest", []byte(`{"total_trades":3}`), now},
		},
	}
	code, stdout, stderr := runObserver(t, []string{
		"--template", "reference_runs", "--run-id", "run-1", "--limit", "5",
		"--dsn", "postgres://postgres:secret@127.0.0.1:15432/env_rounda",
	}, nil, Deps{Connect: func(context.Context, string) (Fetcher, error) { return ff, nil }})
	if code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, stderr)
	}
	if !ff.closed || ff.calls != 1 {
		t.Fatalf("calls=%d closed=%v", ff.calls, ff.closed)
	}
	if len(ff.gotArgs) != 2 || ff.gotArgs[0] != "run-1" || ff.gotArgs[1] != 5 {
		t.Fatalf("args=%#v", ff.gotArgs)
	}
	if !strings.Contains(ff.gotSQL, "quant.reference_runs") {
		t.Fatalf("sql=%s", ff.gotSQL)
	}
	var out Output
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("decode output: %v\n%s", err, stdout)
	}
	if !out.OK || out.Template != "reference_runs" || out.RowCount != 1 || len(out.Rows) != 1 {
		t.Fatalf("output=%+v", out)
	}
	if out.Rows[0]["run_id"] != "run-1" {
		t.Fatalf("rows=%v", out.Rows)
	}
	if out.Rows[0]["metrics_json"] != `{"total_trades":3}` {
		t.Fatalf("jsonb 未转成字符串：%#v", out.Rows[0]["metrics_json"])
	}
	if out.Rows[0]["created_at"] != "2026-12-17T08:00:00Z" {
		t.Fatalf("time 未规范化：%#v", out.Rows[0]["created_at"])
	}
	if strings.Contains(stdout, "secret") {
		t.Fatalf("输出泄露 DSN 密码：%s", stdout)
	}
}

func TestResearchAttemptsTemplateFiltersAndEmptyRows(t *testing.T) {
	ff := &fakeFetcher{columns: []string{"protocol_hash", "trial_id", "attempt"}, rows: [][]any{}}
	code, stdout, stderr := runObserver(t, []string{
		"--template", "research_attempts", "--protocol-hash", "abc", "--trial-id", "t1",
		"--dsn", "postgres://postgres:secret@127.0.0.1:15432/tellurion_test_obs",
	}, nil, Deps{Connect: func(context.Context, string) (Fetcher, error) { return ff, nil }})
	if code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, stderr)
	}
	if len(ff.gotArgs) != 3 || ff.gotArgs[0] != "abc" || ff.gotArgs[1] != "t1" || ff.gotArgs[2] != defaultLimit {
		t.Fatalf("args=%#v", ff.gotArgs)
	}
	var out Output
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatal(err)
	}
	if out.RowCount != 0 || out.Rows == nil || len(out.Rows) != 0 {
		t.Fatalf("空结果应输出 rows=[] 且 row_count=0：%+v", out)
	}
}

func TestCustomReadOnlySQLAndListTemplates(t *testing.T) {
	ff := &fakeFetcher{columns: []string{"n"}, rows: [][]any{{1}}}
	code, stdout, stderr := runObserver(t, []string{
		"--sql", "SELECT 1 AS n;",
		"--dsn", "postgres://postgres:secret@127.0.0.1:15432/env_rounda",
	}, nil, Deps{Connect: func(context.Context, string) (Fetcher, error) { return ff, nil }})
	if code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, stderr)
	}
	if ff.gotSQL != "SELECT 1 AS n" {
		t.Fatalf("尾分号未剥掉：%q", ff.gotSQL)
	}
	var out Output
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatal(err)
	}
	if !out.CustomSQL || out.Template != "" || out.RowCount != 1 {
		t.Fatalf("output=%+v", out)
	}

	// --list-templates 不需要 DSN，也不应连接。
	connectCalled := false
	code, stdout, stderr = runObserver(t, []string{"--list-templates"}, nil, Deps{Connect: func(context.Context, string) (Fetcher, error) {
		connectCalled = true
		return &fakeFetcher{}, nil
	}})
	if code != exitOK {
		t.Fatalf("list exit=%d stderr=%s", code, stderr)
	}
	if connectCalled {
		t.Fatal("--list-templates 不应连接数据库")
	}
	var listOut TemplatesOutput
	if err := json.Unmarshal([]byte(stdout), &listOut); err != nil {
		t.Fatal(err)
	}
	if !listOut.OK || len(listOut.Templates) < 4 {
		t.Fatalf("templates=%+v", listOut)
	}
}

func TestConfigAndQueryErrorsExitNonzero(t *testing.T) {
	cases := []struct {
		name string
		args []string
		env  map[string]string
	}{
		{"missing dsn", []string{"--template", "reference_runs"}, nil},
		{"missing template and sql", []string{"--dsn", "postgres://u:p@127.0.0.1:15432/env_x"}, nil},
		{"both template and sql", []string{"--template", "reference_runs", "--sql", "SELECT 1", "--dsn", "postgres://u:p@127.0.0.1:15432/env_x"}, nil},
		{"unknown template", []string{"--template", "nope", "--dsn", "postgres://u:p@127.0.0.1:15432/env_x"}, nil},
		{"limit too big", []string{"--template", "reference_runs", "--limit", "1001", "--dsn", "postgres://u:p@127.0.0.1:15432/env_x"}, nil},
		{"limit zero", []string{"--template", "reference_runs", "--limit", "0", "--dsn", "postgres://u:p@127.0.0.1:15432/env_x"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, _, stderr := runObserver(t, tc.args, tc.env, Deps{Connect: func(context.Context, string) (Fetcher, error) {
				t.Fatal("配置错误时不应连接数据库")
				return nil, errors.New("unreachable")
			}})
			if code == exitOK || stderr == "" {
				t.Fatalf("期望非零退出且有错误信息：code=%d stderr=%q", code, stderr)
			}
		})
	}

	ff := &fakeFetcher{err: errors.New("query boom")}
	code, stdout, stderr := runObserver(t, []string{
		"--template", "explore_runs", "--dsn", "postgres://u:p@127.0.0.1:15432/env_rounda",
	}, nil, Deps{Connect: func(context.Context, string) (Fetcher, error) { return ff, nil }})
	if code == exitOK {
		t.Fatal("查询失败应非零退出")
	}
	if stdout != "" || !strings.Contains(stderr, "query boom") {
		t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
	}
}
