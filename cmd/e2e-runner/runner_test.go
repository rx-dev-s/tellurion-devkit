package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	testCommit   = "abc123def456"
	testDigest   = "sha256:deadbeef"
	testRevision = "img-rev-1"
	testToken    = "good-token"
)

type fakeStackOptions struct {
	healthStatus int
	authRequired bool
	token        string
	commit       string
	digest       string
	revision     string
	omitCommit   bool
	omitDigest   bool
	omitRevision bool
}

func newFakeStack(t *testing.T, opt fakeStackOptions) *httptest.Server {
	t.Helper()
	if opt.healthStatus == 0 {
		opt.healthStatus = http.StatusOK
	}
	if opt.commit == "" && !opt.omitCommit {
		opt.commit = testCommit
	}
	if opt.digest == "" && !opt.omitDigest {
		opt.digest = testDigest
	}
	if opt.revision == "" && !opt.omitRevision {
		opt.revision = testRevision
	}
	if opt.authRequired && opt.token == "" {
		opt.token = testToken
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if opt.healthStatus != http.StatusOK {
			w.WriteHeader(opt.healthStatus)
			return
		}
		body := map[string]any{"status": "ok"}
		if !opt.omitCommit {
			body["commit"] = opt.commit
		}
		if !opt.omitDigest {
			body["image_digest"] = opt.digest
		}
		if !opt.omitRevision {
			body["image_revision"] = opt.revision
		}
		_ = json.NewEncoder(w).Encode(body)
	})
	mux.HandleFunc("/api/strategies", func(w http.ResponseWriter, r *http.Request) {
		if opt.authRequired {
			if r.Header.Get("Authorization") != "Bearer "+opt.token {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
				return
			}
		}
		_, _ = w.Write([]byte(`{"strategies":[]}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func baseConfig(t *testing.T, srv *httptest.Server) Config {
	t.Helper()
	base := "http://127.0.0.1:1"
	if srv != nil {
		base = srv.URL
	}
	return Config{
		BaseURL:             base,
		RequireStack:        true,
		ExpectCommit:        testCommit,
		ExpectImageDigest:   testDigest,
		ExpectImageRevision: testRevision,
		ServiceToken:        testToken,
		HealthPath:          "/healthz",
		AuthProbePath:       "/api/strategies",
		TestCmd:             "fake-tests",
	}
}

func eventLine(action, test string) string {
	ev := map[string]any{
		"Time":    "2026-12-18T00:00:00Z",
		"Action":  action,
		"Package": "example/e2e",
	}
	if test != "" {
		ev["Test"] = test
	}
	raw, _ := json.Marshal(ev)
	return string(raw) + "\n"
}

func passOutput(tests ...string) string {
	var b strings.Builder
	for _, name := range tests {
		b.WriteString(eventLine("run", name))
		b.WriteString(eventLine("pass", name))
	}
	return b.String()
}

func fakeCommand(out string, exitCode int, called *bool) CommandRunner {
	return func(ctx context.Context, workdir string, env []string, command string) (CommandResult, error) {
		if called != nil {
			*called = true
		}
		return CommandResult{Stdout: out, ExitCode: exitCode}, nil
	}
}

func runWith(cfg Config, out string, exitCode int, called *bool) Result {
	return Run(context.Background(), cfg, Deps{
		RunCommand: fakeCommand(out, exitCode, called),
		Environ:    []string{"PATH=" + os.Getenv("PATH")},
	})
}

func assertRed(t *testing.T, res Result, want Outcome) {
	t.Helper()
	if res.Outcome != want {
		t.Fatalf("outcome = %s, want %s（reason=%s）", res.Outcome, want, res.Reason)
	}
	if res.ExitCode == ExitPass {
		t.Fatalf("red 分支不得退出 0（outcome=%s）", res.Outcome)
	}
}

func TestSabotage_ForceSkipWithRequireStack(t *testing.T) {
	cfg := baseConfig(t, nil)
	cfg.ForceSkip = true
	cfg.RequireStack = true
	called := false
	res := runWith(cfg, passOutput("TestA"), 0, &called)
	assertRed(t, res, OutcomeFail)
	if called {
		t.Fatal("force-skip 冲突时不得执行测试命令")
	}
	if !strings.Contains(res.Reason, "FORCE_SKIP") {
		t.Fatalf("reason 应点明 FORCE_SKIP 冲突：%s", res.Reason)
	}
}

func TestSabotage_ForceSkipAloneIsNotPass(t *testing.T) {
	cfg := baseConfig(t, nil)
	cfg.ForceSkip = true
	cfg.RequireStack = false
	called := false
	res := runWith(cfg, passOutput("TestA"), 0, &called)
	assertRed(t, res, OutcomeInconclusive)
	if called {
		t.Fatal("force-skip 时不得执行测试命令")
	}
}

func TestSabotage_MissingStack_RequireStack(t *testing.T) {
	srv := newFakeStack(t, fakeStackOptions{})
	closed := srv.URL
	srv.Close()

	cfg := baseConfig(t, nil)
	cfg.BaseURL = closed
	called := false
	res := runWith(cfg, passOutput("TestA"), 0, &called)
	assertRed(t, res, OutcomeFail)
	if called {
		t.Fatal("缺栈时不得执行测试命令")
	}
}

func TestSabotage_MissingStack_NotRequiredIsInconclusiveNonZero(t *testing.T) {
	srv := newFakeStack(t, fakeStackOptions{})
	closed := srv.URL
	srv.Close()

	cfg := baseConfig(t, nil)
	cfg.BaseURL = closed
	cfg.RequireStack = false
	cfg.ExpectCommit = ""
	cfg.ExpectImageDigest = ""
	cfg.ExpectImageRevision = ""
	res := runWith(cfg, passOutput("TestA"), 0, nil)
	assertRed(t, res, OutcomeInconclusive)
}

func TestSabotage_MissingToken_RequireStack(t *testing.T) {
	srv := newFakeStack(t, fakeStackOptions{authRequired: true})
	cfg := baseConfig(t, srv)
	cfg.ServiceToken = ""
	called := false
	res := runWith(cfg, passOutput("TestA"), 0, &called)
	assertRed(t, res, OutcomeFail)
	if called {
		t.Fatal("缺 token 时不得执行测试命令")
	}
	if !strings.Contains(res.Reason, "E2E_SERVICE_TOKEN") {
		t.Fatalf("reason 应点明缺 token：%s", res.Reason)
	}
}

func TestSabotage_InvalidToken(t *testing.T) {
	srv := newFakeStack(t, fakeStackOptions{authRequired: true})
	cfg := baseConfig(t, srv)
	cfg.ServiceToken = "wrong-token"
	res := runWith(cfg, passOutput("TestA"), 0, nil)
	assertRed(t, res, OutcomeFail)
}

func TestSabotage_ZeroCases(t *testing.T) {
	srv := newFakeStack(t, fakeStackOptions{})
	cfg := baseConfig(t, srv)
	// 只有 package 级 pass，没有任何测试事件（等价于 0 条用例执行）。
	res := runWith(cfg, eventLine("pass", ""), 0, nil)
	assertRed(t, res, OutcomeFail)
	if res.TestsExecuted != 0 {
		t.Fatalf("tests_executed = %d, want 0", res.TestsExecuted)
	}
	if !strings.Contains(res.Reason, "零用例") {
		t.Fatalf("reason 应点明零用例：%s", res.Reason)
	}
}

func TestSabotage_AllSkipped(t *testing.T) {
	srv := newFakeStack(t, fakeStackOptions{})
	cfg := baseConfig(t, srv)
	out := eventLine("run", "TestA") + eventLine("skip", "TestA")
	res := runWith(cfg, out, 0, nil)
	assertRed(t, res, OutcomeFail)
	if res.TestsExecuted != 0 || res.TestsSkipped != 1 {
		t.Fatalf("executed=%d skipped=%d, want 0/1", res.TestsExecuted, res.TestsSkipped)
	}
}

func TestSabotage_PartialSkipUnderRequireStack(t *testing.T) {
	srv := newFakeStack(t, fakeStackOptions{})
	cfg := baseConfig(t, srv)
	out := passOutput("TestA") + eventLine("run", "TestB") + eventLine("skip", "TestB")
	res := runWith(cfg, out, 0, nil)
	assertRed(t, res, OutcomeFail)
	if res.TestsExecuted != 1 || res.TestsSkipped != 1 {
		t.Fatalf("executed=%d skipped=%d, want 1/1", res.TestsExecuted, res.TestsSkipped)
	}
}

func TestSabotage_PartialSkipWithoutRequireStackIsInconclusive(t *testing.T) {
	srv := newFakeStack(t, fakeStackOptions{})
	cfg := baseConfig(t, srv)
	cfg.RequireStack = false
	out := passOutput("TestA") + eventLine("run", "TestB") + eventLine("skip", "TestB")
	res := runWith(cfg, out, 0, nil)
	assertRed(t, res, OutcomeInconclusive)
}

func TestSabotage_CommitMismatch(t *testing.T) {
	srv := newFakeStack(t, fakeStackOptions{commit: "old-sha"})
	cfg := baseConfig(t, srv)
	res := runWith(cfg, passOutput("TestA"), 0, nil)
	assertRed(t, res, OutcomeFail)
	if !strings.Contains(res.Reason, "base_sha") {
		t.Fatalf("reason 应点明 commit 与 base_sha 不一致：%s", res.Reason)
	}
}

func TestSabotage_CommitUnknownOrMissing(t *testing.T) {
	for name, opt := range map[string]fakeStackOptions{
		"unknown": {commit: "unknown"},
		"missing": {omitCommit: true},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newFakeStack(t, opt)
			cfg := baseConfig(t, srv)
			res := runWith(cfg, passOutput("TestA"), 0, nil)
			assertRed(t, res, OutcomeFail)
		})
	}
}

func TestSabotage_NoExpectedCommitUnderRequireStack(t *testing.T) {
	srv := newFakeStack(t, fakeStackOptions{})
	cfg := baseConfig(t, srv)
	cfg.ExpectCommit = ""
	res := runWith(cfg, passOutput("TestA"), 0, nil)
	assertRed(t, res, OutcomeFail)
}

func TestSabotage_ImageDigestMismatch(t *testing.T) {
	srv := newFakeStack(t, fakeStackOptions{digest: "sha256:other"})
	cfg := baseConfig(t, srv)
	res := runWith(cfg, passOutput("TestA"), 0, nil)
	assertRed(t, res, OutcomeFail)
}

func TestSabotage_ImageRevisionMismatch(t *testing.T) {
	srv := newFakeStack(t, fakeStackOptions{revision: "other-rev"})
	cfg := baseConfig(t, srv)
	res := runWith(cfg, passOutput("TestA"), 0, nil)
	assertRed(t, res, OutcomeFail)
}

func TestSabotage_ImageDigestMissingUnderExpectation(t *testing.T) {
	srv := newFakeStack(t, fakeStackOptions{omitDigest: true})
	cfg := baseConfig(t, srv)
	res := runWith(cfg, passOutput("TestA"), 0, nil)
	assertRed(t, res, OutcomeFail)
}

func TestSabotage_FailedTest(t *testing.T) {
	srv := newFakeStack(t, fakeStackOptions{})
	cfg := baseConfig(t, srv)
	out := eventLine("run", "TestA") + eventLine("fail", "TestA")
	res := runWith(cfg, out, 1, nil)
	assertRed(t, res, OutcomeFail)
	if res.TestsFailed != 1 {
		t.Fatalf("tests_failed = %d, want 1", res.TestsFailed)
	}
}

func TestSabotage_CommandNonZeroWithNoEvents(t *testing.T) {
	srv := newFakeStack(t, fakeStackOptions{})
	cfg := baseConfig(t, srv)
	res := runWith(cfg, "", 2, nil)
	assertRed(t, res, OutcomeFail)
}

func TestPositive_HealthyStack(t *testing.T) {
	srv := newFakeStack(t, fakeStackOptions{authRequired: true})
	cfg := baseConfig(t, srv)
	res := runWith(cfg, passOutput("TestA", "TestB"), 0, nil)
	if res.Outcome != OutcomePass || res.ExitCode != ExitPass {
		t.Fatalf("healthy stack 应 PASS，得到 %s/%d：%s", res.Outcome, res.ExitCode, res.Reason)
	}
	if res.TestsExecuted != 2 || res.TestsPassed != 2 || res.TestsFailed != 0 || res.TestsSkipped != 0 {
		t.Fatalf("unexpected counts: %+v", res)
	}
}

func TestPositive_OpenAccessWithoutToken(t *testing.T) {
	srv := newFakeStack(t, fakeStackOptions{})
	cfg := baseConfig(t, srv)
	cfg.ServiceToken = ""
	res := runWith(cfg, passOutput("TestA"), 0, nil)
	if res.Outcome != OutcomePass || res.ExitCode != ExitPass {
		t.Fatalf("open-access 栈应 PASS，得到 %s/%d：%s", res.Outcome, res.ExitCode, res.Reason)
	}
}

// TestBinary_SabotageExitCodes 直接构建并运行 runner 可执行文件，确认进程退出码
// 在缺栈、缺 token、零用例、force-skip、commit 不一致时都非零；健康栈退出 0。
func TestBinary_SabotageExitCodes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("binary sabotage test uses POSIX sh")
	}
	bin := filepath.Join(t.TempDir(), "e2e-runner")
	build := exec.Command("go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build runner: %v\n%s", err, out)
	}

	healthy := newFakeStack(t, fakeStackOptions{authRequired: true})
	mismatch := newFakeStack(t, fakeStackOptions{authRequired: true, commit: "stale-sha"})

	scriptWrite := func(t *testing.T, out string) string {
		t.Helper()
		// 用 sh -c 可执行的单引号形式；测试内的 JSON 行不含单引号。
		return fmt.Sprintf("printf '%%s' '%s'", out)
	}
	closedSrv := newFakeStack(t, fakeStackOptions{})
	closedURL := closedSrv.URL
	closedSrv.Close()

	runBin := func(t *testing.T, env map[string]string) (int, string) {
		t.Helper()
		cmd := exec.Command(bin)
		cmd.Env = mergeEnv(os.Environ(), env)
		out, err := cmd.CombinedOutput()
		if err == nil {
			return 0, string(out)
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), string(out)
		}
		t.Fatalf("run binary: %v\n%s", err, out)
		return -1, ""
	}

	commonPass := map[string]string{
		"E2E_BASE_URL":              healthy.URL,
		"E2E_REQUIRE_STACK":         "1",
		"E2E_EXPECT_COMMIT":         testCommit,
		"E2E_EXPECT_IMAGE_DIGEST":   testDigest,
		"E2E_EXPECT_IMAGE_REVISION": testRevision,
		"E2E_SERVICE_TOKEN":         testToken,
		"E2E_TEST_CMD":              scriptWrite(t, passOutput("TestA")),
	}
	with := func(over map[string]string) map[string]string {
		m := map[string]string{}
		for k, v := range commonPass {
			m[k] = v
		}
		for k, v := range over {
			if v == "__DELETE__" {
				m[k] = ""
			} else {
				m[k] = v
			}
		}
		return m
	}

	cases := []struct {
		name     string
		env      map[string]string
		wantZero bool
	}{
		{
			name: "force-skip + require-stack",
			env:  with(map[string]string{"E2E_FORCE_SKIP": "1"}),
		},
		{
			name: "missing stack",
			env:  with(map[string]string{"E2E_BASE_URL": closedURL}),
		},
		{
			name: "missing token",
			env:  with(map[string]string{"E2E_SERVICE_TOKEN": "__DELETE__"}),
		},
		{
			name: "zero cases",
			env:  with(map[string]string{"E2E_TEST_CMD": "true"}),
		},
		{
			name: "all skipped",
			env:  with(map[string]string{"E2E_TEST_CMD": scriptWrite(t, eventLine("skip", "TestA"))}),
		},
		{
			name: "commit mismatch",
			env:  with(map[string]string{"E2E_BASE_URL": mismatch.URL}),
		},
		{
			name:     "healthy stack positive control",
			env:      with(nil),
			wantZero: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out := runBin(t, tc.env)
			if tc.wantZero {
				if code != 0 {
					t.Fatalf("exit=%d, want 0\n%s", code, out)
				}
				return
			}
			if code == 0 {
				t.Fatalf("red case exited 0（不诚实）\n%s", out)
			}
			if !strings.Contains(out, "e2e-runner: FAIL") && !strings.Contains(out, "e2e-runner: INCONCLUSIVE") {
				t.Fatalf("输出缺少结论标记\n%s", out)
			}
		})
	}
}

func mergeEnv(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		if _, replaced := overrides[key]; replaced {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}
