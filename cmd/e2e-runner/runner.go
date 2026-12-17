// Package main 实现 V3 活栈 E2E 的诚实性闸门（e2e-runner）。
//
// 它把「活栈 e2e 退出码 0」从「没跑也算过」收紧成可复核的三态：
//
//	PASS         退出码 0：栈可达、鉴权形态匹配、服务端 build commit / 镜像身份
//	             与 base_sha 对齐，且测试命令真的执行了 ≥1 条用例、零失败、零跳过。
//	FAIL         退出码 1：任何明确的反证（缺栈、缺 token、commit/digest 不一致、
//	             零用例、全 skip、required stack 下的 skip、命令非零退出）。
//	INCONCLUSIVE 退出码 2：非 required 模式下无法取得证据（缺栈 / 未验证 / 缺版本字段）。
//
// 关键约束（2026-12-18 P0）：
//   - E2E_REQUIRE_STACK=1 时缺栈、缺 token、缺 expected commit 一律非零退出；
//   - E2E_FORCE_SKIP=1 不得把 required stack 变成 pass：与 REQUIRE_STACK 同时出现直接
//     FAIL；单独出现只允许 INCONCLUSIVE（仍非零退出）；
//   - 解析 `go test -json` 事件：零执行或全 skip 一律 FAIL；
//   - 核验服务端 /healthz 自报的 commit / image digest / image revision，不一致 FAIL。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Outcome 是三态结论。
type Outcome string

const (
	OutcomePass         Outcome = "pass"
	OutcomeFail         Outcome = "fail"
	OutcomeInconclusive Outcome = "inconclusive"
)

// 退出码与三态一一对应；只有 PASS 是 0。
const (
	ExitPass         = 0
	ExitFail         = 1
	ExitInconclusive = 2
)

// Check 是一项独立前置/判据的结论，输出给证据与报告。
type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"` // pass / fail / inconclusive / skip
	Detail string `json:"detail,omitempty"`
}

// Config 是 runner 的全部输入。环境变量与命令行参数共用同一组语义。
type Config struct {
	BaseURL             string
	RequireStack        bool
	ForceSkip           bool
	ExpectCommit        string
	ExpectImageDigest   string
	ExpectImageRevision string
	ServiceToken        string
	HealthPath          string
	AuthProbePath       string
	TestCmd             string
	Workdir             string
}

// Result 是 runner 的结构化输出，可直接落 evidence/report.json。
type Result struct {
	Outcome             Outcome  `json:"outcome"`
	ExitCode            int      `json:"exit_code"`
	Reason              string   `json:"reason"`
	Checks              []Check  `json:"checks"`
	ServerCommit        string   `json:"server_commit,omitempty"`
	ServerImageDigest   string   `json:"server_image_digest,omitempty"`
	ServerImageRevision string   `json:"server_image_revision,omitempty"`
	TestsExecuted       int      `json:"tests_executed"`
	TestsPassed         int      `json:"tests_passed"`
	TestsFailed         int      `json:"tests_failed"`
	TestsSkipped        int      `json:"tests_skipped"`
	SkippedTests        []string `json:"skipped_tests,omitempty"`
	FailedTests         []string `json:"failed_tests,omitempty"`
}

// CommandResult 是一次测试命令执行的捕获结果。
type CommandResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// CommandRunner 执行测试命令（可注入，供破坏验证自测）。
type CommandRunner func(ctx context.Context, workdir string, env []string, command string) (CommandResult, error)

// Deps 是外部依赖注入点；零值使用生产默认实现。
type Deps struct {
	Client     *http.Client
	RunCommand CommandRunner
	Environ    []string
}

// ConfigFromEnv 从环境变量读配置（与 core e2e 的变量名保持一致）。
func ConfigFromEnv(getenv func(string) string) Config {
	cfg := Config{
		BaseURL:             envOr(getenv, "E2E_BASE_URL", "http://localhost:8085"),
		RequireStack:        getenv("E2E_REQUIRE_STACK") == "1",
		ForceSkip:           getenv("E2E_FORCE_SKIP") == "1",
		ExpectCommit:        firstNonEmpty(getenv("E2E_EXPECT_COMMIT"), getenv("BASE_SHA"), getenv("E2E_BASE_SHA")),
		ExpectImageDigest:   getenv("E2E_EXPECT_IMAGE_DIGEST"),
		ExpectImageRevision: getenv("E2E_EXPECT_IMAGE_REVISION"),
		ServiceToken:        getenv("E2E_SERVICE_TOKEN"),
		HealthPath:          envOr(getenv, "E2E_HEALTH_PATH", "/healthz"),
		AuthProbePath:       envOr(getenv, "E2E_AUTH_PROBE_PATH", "/api/strategies"),
		TestCmd:             envOr(getenv, "E2E_TEST_CMD", "go test ./e2e/... -count=1 -json"),
		Workdir:             getenv("E2E_WORKDIR"),
	}
	return cfg
}

func envOr(getenv func(string) string, key, def string) string {
	if v := strings.TrimSpace(getenv(key)); v != "" {
		return v
	}
	return def
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// Run 执行完整闸门。任何不确定路径都不会返回 PASS。
func Run(ctx context.Context, cfg Config, deps Deps) Result {
	cfg = normalizeConfig(cfg)
	if deps.Client == nil {
		deps.Client = &http.Client{Timeout: 5 * time.Second}
	}
	if deps.RunCommand == nil {
		deps.RunCommand = runShell
	}
	if deps.Environ == nil {
		deps.Environ = os.Environ()
	}

	res := &Result{}

	// 1) FORCE_SKIP 语义：绝不能把 required stack 变成 pass。
	if cfg.ForceSkip {
		if cfg.RequireStack {
			return res.fail("config", "E2E_FORCE_SKIP=1 与 E2E_REQUIRE_STACK=1 同时设置：required stack 不得被 force-skip 变成 pass")
		}
		return res.inconclusive("force_skip", "E2E_FORCE_SKIP=1：0 条用例执行，不构成任何证据")
	}

	// 2) require-stack 必须有可核验的 base_sha / expected commit。
	if cfg.RequireStack && cfg.ExpectCommit == "" {
		return res.fail("version_input", "E2E_REQUIRE_STACK=1 但缺少 E2E_EXPECT_COMMIT（或 BASE_SHA）：无法核验栈由 base_sha 构建")
	}

	// 3) 栈可达性。
	healthURL := joinURL(cfg.BaseURL, cfg.HealthPath)
	code, body, err := httpGet(ctx, deps.Client, healthURL, "")
	if err != nil || code != http.StatusOK {
		detail := fmt.Sprintf("GET %s 失败", healthURL)
		if err != nil {
			detail += "：" + err.Error()
		} else {
			detail += fmt.Sprintf("：HTTP %d", code)
		}
		if cfg.RequireStack {
			return res.fail("stack", "E2E_REQUIRE_STACK=1，但栈不可达（"+detail+"）")
		}
		return res.inconclusive("stack", "栈不可达（"+detail+"），0 条用例执行")
	}
	res.addCheck("stack", "pass", healthURL)

	// 4) 版本核验：服务端 build commit / 镜像 digest / revision 对齐 base_sha。
	version, parseErr := parseHealthVersion(body)
	if parseErr != nil {
		if cfg.RequireStack || cfg.ExpectCommit != "" || cfg.ExpectImageDigest != "" || cfg.ExpectImageRevision != "" {
			return res.fail("version", "服务端 /healthz 响应不是 JSON，无法核验构建身份："+parseErr.Error())
		}
		res.addCheck("version", "inconclusive", "无法解析 /healthz 响应："+parseErr.Error())
	} else {
		res.ServerCommit = version.Commit
		res.ServerImageDigest = version.ImageDigest
		res.ServerImageRevision = version.ImageRevision

		if cfg.ExpectCommit != "" {
			if version.Commit == "" || version.Commit == "unknown" {
				msg := fmt.Sprintf("服务端 commit=%q：无法证明栈由 base_sha %s 构建", version.Commit, cfg.ExpectCommit)
				if cfg.RequireStack {
					return res.fail("version_commit", msg)
				}
				return res.inconclusive("version_commit", msg)
			}
			if version.Commit != cfg.ExpectCommit {
				return res.fail("version_commit",
					fmt.Sprintf("服务端 commit=%s 与期望的 base_sha=%s 不一致", version.Commit, cfg.ExpectCommit))
			}
			res.addCheck("version_commit", "pass", version.Commit)
		} else {
			res.addCheck("version_commit", "skip", "未提供 E2E_EXPECT_COMMIT / BASE_SHA")
		}

		if cfg.ExpectImageDigest != "" {
			if version.ImageDigest == "" {
				msg := "服务端未自报镜像 digest，无法核验期望 digest"
				if cfg.RequireStack {
					return res.fail("version_digest", msg)
				}
				return res.inconclusive("version_digest", msg)
			}
			if normalizeDigest(version.ImageDigest) != normalizeDigest(cfg.ExpectImageDigest) {
				return res.fail("version_digest",
					fmt.Sprintf("服务端镜像 digest=%s 与期望 %s 不一致", version.ImageDigest, cfg.ExpectImageDigest))
			}
			res.addCheck("version_digest", "pass", version.ImageDigest)
		} else {
			res.addCheck("version_digest", "skip", "未提供 E2E_EXPECT_IMAGE_DIGEST")
		}

		if cfg.ExpectImageRevision != "" {
			if version.ImageRevision == "" {
				msg := "服务端未自报镜像 revision，无法核验期望 revision"
				if cfg.RequireStack {
					return res.fail("version_revision", msg)
				}
				return res.inconclusive("version_revision", msg)
			}
			if version.ImageRevision != cfg.ExpectImageRevision {
				return res.fail("version_revision",
					fmt.Sprintf("服务端镜像 revision=%s 与期望 %s 不一致", version.ImageRevision, cfg.ExpectImageRevision))
			}
			res.addCheck("version_revision", "pass", version.ImageRevision)
		} else {
			res.addCheck("version_revision", "skip", "未提供 E2E_EXPECT_IMAGE_REVISION")
		}
	}

	// 5) 鉴权形态：栈要求鉴权但缺 token / token 无效都不得算通过。
	authURL := joinURL(cfg.BaseURL, cfg.AuthProbePath)
	authCode, _, authErr := httpGet(ctx, deps.Client, authURL, "")
	if authErr != nil {
		msg := fmt.Sprintf("鉴权探针 GET %s 失败：%v", authURL, authErr)
		if cfg.RequireStack {
			return res.fail("auth", msg)
		}
		return res.inconclusive("auth", msg)
	}
	authRequired := authCode == http.StatusUnauthorized || authCode == http.StatusForbidden
	if cfg.ServiceToken != "" {
		tokCode, _, tokErr := httpGet(ctx, deps.Client, authURL, cfg.ServiceToken)
		if tokErr != nil {
			msg := fmt.Sprintf("带 token 的鉴权探针失败：%v", tokErr)
			if cfg.RequireStack {
				return res.fail("auth", msg)
			}
			return res.inconclusive("auth", msg)
		}
		if tokCode == http.StatusUnauthorized || tokCode == http.StatusForbidden {
			return res.fail("auth", fmt.Sprintf("已提供 E2E_SERVICE_TOKEN，但鉴权探针仍返回 HTTP %d：token 无效或角色不足", tokCode))
		}
		res.addCheck("auth", "pass", fmt.Sprintf("token 有效（probe HTTP %d）", tokCode))
	} else if authRequired {
		msg := fmt.Sprintf("栈要求鉴权（probe HTTP %d），但未提供 E2E_SERVICE_TOKEN", authCode)
		if cfg.RequireStack {
			return res.fail("auth", msg)
		}
		return res.inconclusive("auth", msg)
	} else {
		res.addCheck("auth", "pass", fmt.Sprintf("open-access 形态（probe HTTP %d）", authCode))
	}

	// 6) 执行测试并解析 go test -json 事件。
	env := withEnv(deps.Environ, map[string]string{
		"E2E_REQUIRE_STACK": boolEnv(cfg.RequireStack),
		"E2E_EXPECT_COMMIT": cfg.ExpectCommit,
		"E2E_SERVICE_TOKEN": cfg.ServiceToken,
		"E2E_BASE_URL":      cfg.BaseURL,
	})
	if cfg.BaseURL != "" {
		env = withEnv(env, map[string]string{"E2E_ANALYSIS_BASE_URL": cfg.BaseURL})
	}
	cmdRes, cmdErr := deps.RunCommand(ctx, cfg.Workdir, env, cfg.TestCmd)
	if cmdErr != nil {
		return res.fail("tests", fmt.Sprintf("测试命令无法启动：%v", cmdErr))
	}
	summary := parseGoTestJSON(cmdRes.Stdout)
	res.TestsPassed = summary.passed
	res.TestsFailed = summary.failed
	res.TestsSkipped = summary.skipped
	res.TestsExecuted = summary.passed + summary.failed
	res.SkippedTests = summary.skippedNames
	res.FailedTests = summary.failedNames

	if cmdRes.ExitCode != 0 {
		return res.fail("tests", fmt.Sprintf("测试命令退出码 %d（failed=%d，skipped=%d）；stderr=%s",
			cmdRes.ExitCode, summary.failed, summary.skipped, truncate(cmdRes.Stderr, 300)))
	}
	if summary.failed > 0 || summary.pkgFailed > 0 {
		return res.fail("tests", fmt.Sprintf("有失败用例：%s", strings.Join(summary.failedNames, ", ")))
	}
	if res.TestsExecuted == 0 {
		return res.fail("tests", fmt.Sprintf("零用例执行（passed=0 failed=0 skipped=%d pkg_skipped=%d）：全 skip 或空跑不构成通过",
			summary.skipped, summary.pkgSkipped))
	}
	if summary.skipped > 0 {
		detail := fmt.Sprintf("存在跳过用例：%s", strings.Join(summary.skippedNames, ", "))
		if cfg.RequireStack {
			return res.fail("tests", "E2E_REQUIRE_STACK=1，但 "+detail)
		}
		return res.inconclusive("tests", detail+"；未完成完整验证")
	}
	reason := fmt.Sprintf("活栈断言全部通过（executed=%d，commit=%s）", res.TestsExecuted, res.ServerCommit)
	res.addCheck("tests", "pass", reason)
	return res.pass(reason)
}

func normalizeConfig(cfg Config) Config {
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if cfg.BaseURL == "" {
		cfg.BaseURL = "http://localhost:8085"
	}
	if strings.TrimSpace(cfg.HealthPath) == "" {
		cfg.HealthPath = "/healthz"
	}
	if strings.TrimSpace(cfg.AuthProbePath) == "" {
		cfg.AuthProbePath = "/api/strategies"
	}
	cfg.HealthPath = ensureLeadingSlash(strings.TrimSpace(cfg.HealthPath))
	cfg.AuthProbePath = ensureLeadingSlash(strings.TrimSpace(cfg.AuthProbePath))
	cfg.TestCmd = strings.TrimSpace(cfg.TestCmd)
	cfg.ExpectCommit = strings.TrimSpace(cfg.ExpectCommit)
	cfg.ExpectImageDigest = strings.TrimSpace(cfg.ExpectImageDigest)
	cfg.ExpectImageRevision = strings.TrimSpace(cfg.ExpectImageRevision)
	cfg.ServiceToken = strings.TrimSpace(cfg.ServiceToken)
	return cfg
}

func ensureLeadingSlash(p string) string {
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		return "/" + p
	}
	return p
}

func joinURL(base, path string) string {
	return strings.TrimRight(base, "/") + ensureLeadingSlash(path)
}

func normalizeDigest(s string) string {
	s = strings.TrimSpace(s)
	return strings.TrimPrefix(s, "sha256:")
}

func boolEnv(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

func withEnv(base []string, overrides map[string]string) []string {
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
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+overrides[k])
	}
	return out
}

func httpGet(ctx context.Context, client *http.Client, url, token string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, body, nil
}

type healthVersion struct {
	Commit        string
	ImageDigest   string
	ImageRevision string
}

// parseHealthVersion 接受 core /healthz 的 commit 字段，并兼容镜像身份字段
// （image_digest / digest、image_revision / revision）。也支持 build / version / image 子对象。
func parseHealthVersion(body []byte) (healthVersion, error) {
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return healthVersion{}, err
	}
	flat := map[string]any{}
	for _, key := range []string{"build", "version", "image"} {
		if sub, ok := raw[key].(map[string]any); ok {
			for k, v := range sub {
				if _, exists := flat[k]; !exists {
					flat[k] = v
				}
			}
		}
	}
	for k, v := range raw {
		flat[k] = v
	}
	v := healthVersion{
		Commit:        lookupString(flat, "commit", "build_commit", "buildCommit", "git_commit"),
		ImageDigest:   lookupString(flat, "image_digest", "imageDigest", "digest"),
		ImageRevision: lookupString(flat, "image_revision", "imageRevision", "revision"),
	}
	return v, nil
}

func lookupString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok {
			if s = strings.TrimSpace(s); s != "" {
				return s
			}
		}
	}
	return ""
}

type testSummary struct {
	passed       int
	failed       int
	skipped      int
	pkgFailed    int
	pkgSkipped   int
	skippedNames []string
	failedNames  []string
}

type testEvent struct {
	Action  string `json:"Action"`
	Package string `json:"Package"`
	Test    string `json:"Test"`
}

// parseGoTestJSON 解析 `go test -json` 输出。只统计顶层测试（名字不含 "/"），
// 避免父子用例重复计数；没有测试事件时 executed=0，由调用方判 FAIL。
func parseGoTestJSON(stdout string) testSummary {
	tests := map[string]string{}
	var summary testSummary
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var ev testEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil || ev.Action == "" {
			continue
		}
		if ev.Test == "" {
			switch ev.Action {
			case "fail":
				summary.pkgFailed++
			case "skip":
				summary.pkgSkipped++
			}
			continue
		}
		if strings.Contains(ev.Test, "/") {
			continue
		}
		switch ev.Action {
		case "pass", "fail", "skip":
			tests[ev.Package+"\x00"+ev.Test] = ev.Action
		}
	}
	for key, action := range tests {
		name := key
		if i := strings.IndexByte(key, 0); i >= 0 {
			name = key[i+1:]
		}
		switch action {
		case "pass":
			summary.passed++
		case "fail":
			summary.failed++
			summary.failedNames = append(summary.failedNames, name)
		case "skip":
			summary.skipped++
			summary.skippedNames = append(summary.skippedNames, name)
		}
	}
	sort.Strings(summary.failedNames)
	sort.Strings(summary.skippedNames)
	return summary
}

func runShell(ctx context.Context, workdir string, env []string, command string) (CommandResult, error) {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
	}
	if workdir != "" {
		cmd.Dir = workdir
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	res := CommandResult{Stdout: stdout.String(), Stderr: stderr.String()}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			res.ExitCode = ee.ExitCode()
			return res, nil
		}
		return res, err
	}
	return res, nil
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func (r *Result) addCheck(name, status, detail string) {
	r.Checks = append(r.Checks, Check{Name: name, Status: status, Detail: detail})
}

func (r *Result) finish(outcome Outcome, code int, reason string) Result {
	r.Outcome = outcome
	r.ExitCode = code
	r.Reason = reason
	return *r
}

func (r *Result) pass(reason string) Result {
	return r.finish(OutcomePass, ExitPass, reason)
}

func (r *Result) fail(check, reason string) Result {
	r.addCheck(check, "fail", reason)
	return r.finish(OutcomeFail, ExitFail, reason)
}

func (r *Result) inconclusive(check, reason string) Result {
	r.addCheck(check, "inconclusive", reason)
	return r.finish(OutcomeInconclusive, ExitInconclusive, reason)
}
