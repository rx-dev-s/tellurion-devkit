package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

func main() {
	os.Exit(mainWith(os.Args[1:], os.Getenv, os.Stdout, os.Stderr, Deps{Client: &http.Client{Timeout: 5 * time.Second}}))
}

func mainWith(args []string, getenv func(string) string, stdout, stderr io.Writer, deps Deps) int {
	cfg, jsonOut, err := parseConfig(args, getenv)
	if err != nil {
		fmt.Fprintf(stderr, "e2e-runner: FAIL — 参数解析失败：%v\n", err)
		return ExitFail
	}
	res := Run(context.Background(), cfg, deps)
	if jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
	} else {
		printResult(stdout, stderr, res)
	}
	return res.ExitCode
}

func parseConfig(args []string, getenv func(string) string) (Config, bool, error) {
	cfg := ConfigFromEnv(getenv)
	fs := flag.NewFlagSet("e2e-runner", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var jsonOut bool
	fs.StringVar(&cfg.BaseURL, "base-url", cfg.BaseURL, "活栈入口，缺省取 E2E_BASE_URL")
	fs.BoolVar(&cfg.RequireStack, "require-stack", cfg.RequireStack, "要求活栈可用（缺省取 E2E_REQUIRE_STACK=1）")
	fs.BoolVar(&cfg.ForceSkip, "force-skip", cfg.ForceSkip, "强制跳过（缺省取 E2E_FORCE_SKIP=1；不得与 require-stack 同用）")
	fs.StringVar(&cfg.ExpectCommit, "expect-commit", cfg.ExpectCommit, "期望的服务端 build commit（base_sha）")
	fs.StringVar(&cfg.ExpectImageDigest, "expect-image-digest", cfg.ExpectImageDigest, "期望的服务端镜像 digest")
	fs.StringVar(&cfg.ExpectImageRevision, "expect-image-revision", cfg.ExpectImageRevision, "期望的服务端镜像 revision")
	fs.StringVar(&cfg.ServiceToken, "token", cfg.ServiceToken, "服务端 Bearer token")
	fs.StringVar(&cfg.HealthPath, "health-path", cfg.HealthPath, "健康探针路径")
	fs.StringVar(&cfg.AuthProbePath, "auth-probe-path", cfg.AuthProbePath, "鉴权形态探针路径")
	fs.StringVar(&cfg.TestCmd, "test-cmd", cfg.TestCmd, "测试命令（必须输出 go test -json 事件）")
	fs.StringVar(&cfg.Workdir, "workdir", cfg.Workdir, "测试命令工作目录")
	fs.BoolVar(&jsonOut, "json", false, "以 JSON 输出 Result")
	if err := fs.Parse(args); err != nil {
		return cfg, false, err
	}
	return cfg, jsonOut, nil
}

func printResult(stdout, stderr io.Writer, res Result) {
	target := stdout
	if res.Outcome != OutcomePass {
		target = stderr
	}
	fmt.Fprintf(target, "e2e-runner: %s — %s\n", upperOutcome(res.Outcome), res.Reason)
	for _, c := range res.Checks {
		fmt.Fprintf(target, "  [%s] %s", c.Status, c.Name)
		if c.Detail != "" {
			fmt.Fprintf(target, ": %s", c.Detail)
		}
		fmt.Fprintln(target)
	}
	if res.TestsExecuted > 0 || res.TestsSkipped > 0 || res.TestsFailed > 0 {
		fmt.Fprintf(target, "  tests: executed=%d passed=%d failed=%d skipped=%d\n",
			res.TestsExecuted, res.TestsPassed, res.TestsFailed, res.TestsSkipped)
	}
}

func upperOutcome(o Outcome) string {
	switch o {
	case OutcomePass:
		return "PASS"
	case OutcomeFail:
		return "FAIL"
	case OutcomeInconclusive:
		return "INCONCLUSIVE"
	default:
		return string(o)
	}
}
