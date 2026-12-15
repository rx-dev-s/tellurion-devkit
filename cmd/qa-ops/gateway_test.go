package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeRunner struct {
	calls   []string
	respond func(name string, args []string) (string, error)
}

func (f *fakeRunner) Run(_ context.Context, _ string, name string, args ...string) (string, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	if f.respond != nil {
		return f.respond(name, args)
	}
	return "", nil
}

func (f *fakeRunner) contains(prefix string) bool {
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

type fakeDoer struct {
	calls []string
	fn    func(req *http.Request) (*http.Response, error)
}

func (f *fakeDoer) Do(req *http.Request) (*http.Response, error) {
	f.calls = append(f.calls, req.Method+" "+req.URL.String())
	if f.fn != nil {
		return f.fn(req)
	}
	return jsonResponse(200, `{}`), nil
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
	}
}

type memoryDB struct {
	created     []string
	dropped     []string
	leases      []Lease
	cleared     []string
	createErr   error
	leaseErr    error
	auditErr    error
	expiredFunc func() ([]Lease, error)
}

func (m *memoryDB) EnsureSchema(context.Context) error { return nil }
func (m *memoryDB) AppendAudit(context.Context, Record) error {
	return m.auditErr
}
func (m *memoryDB) CreateDatabase(_ context.Context, name string) error {
	if m.createErr != nil {
		return m.createErr
	}
	m.created = append(m.created, name)
	return nil
}
func (m *memoryDB) DropDatabase(_ context.Context, name string) error {
	m.dropped = append(m.dropped, name)
	return nil
}
func (m *memoryDB) RecordLease(_ context.Context, l Lease) error {
	if m.leaseErr != nil {
		return m.leaseErr
	}
	m.leases = append(m.leases, l)
	return nil
}
func (m *memoryDB) ClearLease(_ context.Context, env string) error {
	m.cleared = append(m.cleared, env)
	return nil
}
func (m *memoryDB) ExpiredLeases(context.Context, time.Time) ([]Lease, error) {
	if m.expiredFunc != nil {
		return m.expiredFunc()
	}
	return nil, nil
}

func newTestGateway(t *testing.T) (*Gateway, *fakeRunner, *fakeDoer, *memoryDB, *MemoryAuditor) {
	t.Helper()
	dir := t.TempDir()
	runner := &fakeRunner{respond: func(name string, args []string) (string, error) {
		if name == "git" && len(args) > 0 && args[0] == "rev-parse" {
			return "deadbeefcafe1234\n", nil
		}
		if name == "gh" {
			return "https://github.com/rx-dev-s/k8s-gitops/pull/7\n", nil
		}
		return "", nil
	}}
	doer := &fakeDoer{}
	db := &memoryDB{}
	audit := &MemoryAuditor{}
	gw := &Gateway{
		Cfg:    Config{GitopsDir: dir, GitopsRemote: "origin", GitopsBase: "main", AlertmanagerURL: "http://127.0.0.1:9093", SmokeTimeout: time.Second, SmokeAllowHosts: []string{"192.168.0.102.nip.io"}},
		Policy: Policy{MinReplicas: 0, MaxReplicas: 3, MaxTTL: 24 * time.Hour},
		Audit:  audit,
		Cmd:    runner,
		Doer:   doer,
		DB:     db,
		Now:    func() time.Time { return time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC) },
		NewID:  func() string { return "audit1234" },
	}
	return gw, runner, doer, db, audit
}

func TestPerformAuditAppendFailureRefusesToExecute(t *testing.T) {
	gw, runner, _, _, _ := newTestGateway(t)
	gw.Audit = &MemoryAuditor{Err: errors.New("pg down")}

	_, err := gw.Perform(context.Background(), Request{Verb: VerbRestartPods, Reason: "重启验证", Service: "analysis-service"}, "tester")
	if err == nil || errorCode(err) != "audit_unavailable" {
		t.Fatalf("审计不可写时必须拒绝执行，got err=%v", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("审计失败后不得执行任何命令，实际：%v", runner.calls)
	}
}

func TestPerformRecordsStartedAndFinished(t *testing.T) {
	gw, _, _, _, audit := newTestGateway(t)
	res, err := gw.Perform(context.Background(), Request{Verb: VerbRestartPods, Reason: "重启验证", Service: "analysis-service"}, "tester")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Status != "ok" || res.AuditID != "audit1234" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if len(audit.Records) != 2 || audit.Records[0].Status != "started" || audit.Records[1].Status != "ok" {
		t.Fatalf("审计必须是 started→ok 两条，got %+v", audit.Records)
	}
	if audit.Records[1].CommitSHA != "" && res.Status != "ok" {
		t.Fatalf("unexpected commit sha on restart: %+v", audit.Records[1])
	}
}

func TestPolicyRejections(t *testing.T) {
	p := Policy{MinReplicas: 0, MaxReplicas: 3, MaxTTL: 24 * time.Hour}
	three, five := 3, 5
	cases := []struct {
		name string
		req  Request
		code string
	}{
		{"prod 命名空间", Request{Verb: VerbRestartPods, Reason: "x", Namespace: "prod", Service: "a"}, "forbidden_namespace"},
		{"kube-system", Request{Verb: VerbRestartPods, Reason: "x", Namespace: "kube-system", Service: "a"}, "forbidden_namespace"},
		{"副本超上限", Request{Verb: VerbGitopsPatch, Reason: "x", Service: "a", Image: "127.0.0.1:5000/qa/a:v1", Replicas: &five}, "replicas_out_of_range"},
		{"TTL 超上限", Request{Verb: VerbCreateEnv, Reason: "x", Env: "e2e-a", TTLSeconds: 48 * 3600}, "ttl_out_of_range"},
		{"缺 reason", Request{Verb: VerbRestartPods, Service: "a"}, "invalid_request"},
		{"未知动词", Request{Verb: "kubectl_exec", Reason: "x"}, "invalid_request"},
		{"外部镜像", Request{Verb: VerbGitopsPatch, Reason: "x", Service: "a", Image: "docker.io/library/nginx:1"}, "forbidden_target"},
		{"create_env 缺 TTL", Request{Verb: VerbCreateEnv, Reason: "x", Env: "e2e-a"}, "invalid_request"},
		{"silence 缺 TTL", Request{Verb: VerbSilenceAlert, Reason: "x", Alert: "A"}, "invalid_request"},
		{"env 含 prod", Request{Verb: VerbDestroyEnv, Reason: "x", Env: "prod-copy"}, "forbidden_target"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := p.Check(&tc.req)
			if err == nil || errorCode(err) != tc.code {
				t.Fatalf("期望 %s，got %v", tc.code, err)
			}
		})
	}
	if err := p.Check(&Request{Verb: VerbGitopsPatch, Reason: "x", Service: "a", Image: "127.0.0.1:5000/qa/a:v1", Replicas: &three}); err != nil {
		t.Fatalf("边界内的副本数必须放行：%v", err)
	}
}

func TestReplaceImageTag(t *testing.T) {
	one := "spec:\n  template:\n    spec:\n      containers:\n        - name: a\n          image: 127.0.0.1:5000/qa/a:old\n"
	got, err := replaceImageTag(one, "127.0.0.1:5000/qa/a:new")
	if err != nil || !strings.Contains(got, "image: 127.0.0.1:5000/qa/a:new") {
		t.Fatalf("单行 image 必须被替换，got=%q err=%v", got, err)
	}
	if _, err := replaceImageTag("no image here\n", "x:y"); err == nil {
		t.Fatal("0 行 image 必须报错")
	}
	two := "image: a:1\nimage: b:2\n"
	if _, err := replaceImageTag(two, "a:3"); err == nil {
		t.Fatal("多容器必须拒绝，不做猜改")
	}
}

func TestGitopsPatchCommitsAndOpensPR(t *testing.T) {
	gw, runner, _, _, audit := newTestGateway(t)
	svcDir := filepath.Join(gw.Cfg.GitopsDir, "apps", "analysis-service")
	if err := os.MkdirAll(svcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(svcDir, "workload.yaml")
	if err := os.WriteFile(file, []byte("image: 127.0.0.1:5000/qa/tellurion-analysis-service:old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := gw.Perform(context.Background(), Request{
		Verb: VerbGitopsPatch, Reason: "升级镜像验证", Service: "analysis-service",
		Image: "127.0.0.1:5000/qa/tellurion-analysis-service:new1",
	}, "tester")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.CommitSHA != "deadbeefcafe1234" || !strings.Contains(res.PRURL, "pull/7") {
		t.Fatalf("必须回报 commit 与 PR：%+v", res)
	}
	for _, want := range []string{"git checkout -B qa-ops/patch", "git add -- apps", "git commit -m", "git push", "gh pr create"} {
		if !runner.contains(want) {
			t.Fatalf("缺少命令 %q，实际：%v", want, runner.calls)
		}
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), ":new1") {
		t.Fatalf("workload.yaml 未被改写：%s", raw)
	}
	if audit.Records[1].CommitSHA != "deadbeefcafe1234" {
		t.Fatalf("审计必须带 commit SHA：%+v", audit.Records[1])
	}
}

func TestRestartPodsDeletesPodsAndWaitsForRollout(t *testing.T) {
	// P2 验收的「重启」口径：删 Pod（不改 Pod 模板注解，避免 selfHeal 回滚 +
	// 二次滚动），然后必须等 rollout status —— 只删不等的「成功」是假的：
	// 调用方会以为服务已经回来了。
	gw, runner, _, _, _ := newTestGateway(t)
	res, err := gw.Perform(context.Background(), Request{
		Verb: VerbRestartPods, Reason: "重启验证", Namespace: "qa", Service: "analysis-service",
	}, "tester")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Status != "ok" || !strings.Contains(res.Detail, "删 Pod 重启") {
		t.Fatalf("unexpected result: %+v", res)
	}
	for _, want := range []string{
		"kubectl -n qa delete pod -l app=analysis-service --wait=false",
		"kubectl -n qa rollout status deployment/analysis-service --timeout=120s",
	} {
		if !runner.contains(want) {
			t.Fatalf("缺少命令 %q，实际：%v", want, runner.calls)
		}
	}
}

func TestRestartPodsFailsWhenRolloutTimesOut(t *testing.T) {
	gw, runner, _, _, audit := newTestGateway(t)
	runner.respond = func(name string, args []string) (string, error) {
		for _, a := range args {
			if name == "kubectl" && a == "rollout" {
				return "", errors.New("timed out waiting for the condition")
			}
		}
		return "", nil
	}
	res, err := gw.Perform(context.Background(), Request{
		Verb: VerbRestartPods, Reason: "重启验证", Service: "analysis-service",
	}, "tester")
	if err == nil || errorCode(err) != "execution_failed" {
		t.Fatalf("rollout 超时必须报 execution_failed，got %v", err)
	}
	if res.Status != "failed" || !strings.Contains(res.Detail, "未在期限内就绪") {
		t.Fatalf("失败详情必须点名等待超时：%+v", res)
	}
	if len(audit.Records) != 2 || audit.Records[1].Status != "failed" {
		t.Fatalf("失败也必须落审计（started→failed），got %+v", audit.Records)
	}
	if strings.Contains(res.Detail, "已回退") {
		t.Fatal("重启没有可回退的期望状态改动，不得谎报回退")
	}
}

func TestGitopsRevertRevertsOnBranchAndOpensPR(t *testing.T) {
	// 回滚走 `git revert` 而不是 reset --hard：历史保留、PR 可审、合入后
	// selfHeal 把集群拉回期望状态。这里钉住命令形状与回报字段。
	gw, runner, _, _, audit := newTestGateway(t)
	res, err := gw.Perform(context.Background(), Request{
		Verb: VerbGitopsRevert, Reason: "回滚坏镜像", Commit: "DEADBEEFCAFE1234",
	}, "tester")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.CommitSHA != "deadbeefcafe1234" || !strings.Contains(res.PRURL, "pull/7") {
		t.Fatalf("必须回报 commit 与 PR：%+v", res)
	}
	for _, want := range []string{
		"git checkout -B qa-ops/revert-deadbeef main",
		"git revert --no-commit deadbeefcafe1234",
		"git push",
		"gh pr create",
	} {
		if !runner.contains(want) {
			t.Fatalf("缺少命令 %q，实际：%v", want, runner.calls)
		}
	}
	if audit.Records[1].CommitSHA != "deadbeefcafe1234" {
		t.Fatalf("审计必须带 revert 后的 commit SHA：%+v", audit.Records[1])
	}
}

func TestGitopsPatchRefusesDirtyWorktree(t *testing.T) {
	gw, runner, _, _, _ := newTestGateway(t)
	runner.respond = func(name string, args []string) (string, error) {
		if name == "git" && len(args) > 1 && args[0] == "status" {
			return " M apps/a/workload.yaml\n", nil
		}
		return "", nil
	}
	svcDir := filepath.Join(gw.Cfg.GitopsDir, "apps", "analysis-service")
	if err := os.MkdirAll(svcDir, 0o755); err != nil {
		t.Fatalf("准备 workload 目录失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(svcDir, "workload.yaml"), []byte("image: a:1\n"), 0o644); err != nil {
		t.Fatalf("准备 workload.yaml 失败：%v", err)
	}
	_, err := gw.Perform(context.Background(), Request{
		Verb: VerbGitopsPatch, Reason: "升级镜像验证", Service: "analysis-service",
		Image: "127.0.0.1:5000/qa/x:new1",
	}, "tester")
	if err == nil || !strings.Contains(err.Error(), "不干净") {
		t.Fatalf("脏工作树必须拒绝，got %v", err)
	}
	if runner.contains("git push") {
		t.Fatal("脏工作树不得推送")
	}
}

func TestCreateEnvRollsBackWhenLeaseFails(t *testing.T) {
	gw, _, _, db, audit := newTestGateway(t)
	db.leaseErr = errors.New("lease table gone")
	res, err := gw.Perform(context.Background(), Request{
		Verb: VerbCreateEnv, Reason: "临时环境验证", Env: "e2e-a", TTLSeconds: 3600,
	}, "tester")
	if err == nil {
		t.Fatal("登记 TTL 失败必须报错")
	}
	if res.Status != "failed" || !strings.Contains(res.Detail, "已回退") {
		t.Fatalf("必须报告回退：%+v", res)
	}
	if len(db.dropped) != 1 || db.dropped[0] != "env_e2e_a" {
		t.Fatalf("回退必须删库，got %v", db.dropped)
	}
	if len(db.cleared) != 1 {
		t.Fatalf("回退必须清 lease，got %v", db.cleared)
	}
	if audit.Records[len(audit.Records)-1].Status != "failed" {
		t.Fatalf("审计必须记录 failed：%+v", audit.Records)
	}
}

func TestDestroyEnvDropsDatabaseAndClearsLease(t *testing.T) {
	gw, runner, _, db, _ := newTestGateway(t)
	_, err := gw.Perform(context.Background(), Request{
		Verb: VerbDestroyEnv, Reason: "回收临时环境", Env: "e2e-a",
	}, "tester")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(db.dropped) != 1 || len(db.cleared) != 1 {
		t.Fatalf("必须删库并清 lease：dropped=%v cleared=%v", db.dropped, db.cleared)
	}
	if !runner.contains("kubectl -n qa delete deployment,service,configmap -l tellurion.dev/env=e2e-a") {
		t.Fatalf("必须清理该环境的工作负载，实际：%v", runner.calls)
	}
}

func TestRunSmokeRejectsForeignHost(t *testing.T) {
	gw, _, doer, _, _ := newTestGateway(t)
	_, err := gw.Perform(context.Background(), Request{
		Verb: VerbRunSmoke, Reason: "冒烟验证", URL: "https://example.com/healthz",
	}, "tester")
	if err == nil || errorCode(err) != "forbidden_target" {
		t.Fatalf("外部域名必须拒绝，got %v", err)
	}
	if len(doer.calls) != 0 {
		t.Fatalf("被拒的 smoke 不得发出请求：%v", doer.calls)
	}
}

func TestRunSmokeNon200Fails(t *testing.T) {
	gw, _, doer, _, audit := newTestGateway(t)
	doer.fn = func(*http.Request) (*http.Response, error) { return jsonResponse(503, "down"), nil }
	_, err := gw.Perform(context.Background(), Request{
		Verb: VerbRunSmoke, Reason: "冒烟验证", URL: "http://analysis-service.192.168.0.102.nip.io/healthz",
	}, "tester")
	if err == nil || errorCode(err) != "execution_failed" {
		t.Fatalf("非 200 必须失败，got %v", err)
	}
	if audit.Records[len(audit.Records)-1].Status != "failed" {
		t.Fatalf("审计必须记录失败：%+v", audit.Records)
	}
}

func TestSilenceAlertCreatesAndCanRollback(t *testing.T) {
	gw, _, doer, _, _ := newTestGateway(t)
	doer.fn = func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPost {
			return jsonResponse(200, `{"silenceID":"s-1"}`), nil
		}
		return jsonResponse(200, `{}`), nil
	}
	res, err := gw.Perform(context.Background(), Request{
		Verb: VerbSilenceAlert, Reason: "维护窗口", Alert: "QaDown", TTLSeconds: 1800,
	}, "tester")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(res.Detail, "s-1") || !strings.Contains(res.Detail, "1800") {
		t.Fatalf("必须回报 silence id 与期限：%+v", res)
	}
	if len(doer.calls) != 1 || !strings.HasPrefix(doer.calls[0], "POST http://127.0.0.1:9093/api/v2/silences") {
		t.Fatalf("必须调 Alertmanager silence 接口：%v", doer.calls)
	}
}

func TestInfraPlanSummarizesWithoutValues(t *testing.T) {
	gw, runner, _, _, _ := newTestGateway(t)
	runner.respond = func(name string, args []string) (string, error) {
		if name == "terraform" && args[0] == "show" {
			return `{"resource_changes":[
			  {"address":"kubernetes_namespace.observability","change":{"actions":["create"],"after":{"secret":"S3CRET"}}},
			  {"address":"kubernetes_resource_quota.observability_quota","change":{"actions":["create"]}},
			  {"address":"kubernetes_secret.app_secrets","change":{"actions":["no-op"]}}]}`, nil
		}
		return "", nil
	}
	res, err := gw.Perform(context.Background(), Request{Verb: VerbInfraPlan, Reason: "看观测面计划"}, "tester")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(res.Detail, "create=2") || !strings.Contains(res.Detail, "kubernetes_namespace.observability") {
		t.Fatalf("必须回报计数与地址：%s", res.Detail)
	}
	if strings.Contains(res.Detail, "S3CRET") {
		t.Fatalf("计划里的值绝不能出网关：%s", res.Detail)
	}
	if runner.contains("terraform apply") {
		t.Fatal("infra_plan 不得 apply")
	}
}

func TestHandlerRequiresTokenAndMapsPolicyErrors(t *testing.T) {
	gw, _, _, _, audit := newTestGateway(t)
	srv := httptest.NewServer(NewHandler(gw, "0123456789abcdef0123456789abcdef"))
	defer srv.Close()

	noAuth, err := http.Post(srv.URL+"/v1/actions", "application/json", strings.NewReader(`{"verb":"restart_pods","reason":"x","service":"a"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer noAuth.Body.Close()
	if noAuth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无 token 必须 401，got %d", noAuth.StatusCode)
	}

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/actions",
		strings.NewReader(`{"verb":"restart_pods","reason":"x","namespace":"prod","service":"a"}`))
	req.Header.Set("Authorization", "Bearer 0123456789abcdef0123456789abcdef")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("prod 命名空间必须 403，got %d", resp.StatusCode)
	}
	if len(audit.Records) != 0 {
		t.Fatalf("被策略拒绝的请求不得留下执行审计：%+v", audit.Records)
	}
}

func TestHandlerAuditFailureReturns503(t *testing.T) {
	gw, runner, _, _, _ := newTestGateway(t)
	gw.Audit = &MemoryAuditor{Err: errors.New("pg down")}
	srv := httptest.NewServer(NewHandler(gw, "0123456789abcdef0123456789abcdef"))
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/actions",
		strings.NewReader(`{"verb":"restart_pods","reason":"重启验证","service":"a"}`))
	req.Header.Set("Authorization", "Bearer 0123456789abcdef0123456789abcdef")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("审计不可写必须 503，got %d", resp.StatusCode)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("503 时不得执行：%v", runner.calls)
	}
}

func TestConfigValidateRejectsNonLoopbackAndWeakToken(t *testing.T) {
	base := Config{
		Addr: "127.0.0.1:8199", Token: strings.Repeat("a", 32), AdminDSN: "postgres://x",
		GitopsDir: "g", TerraformDir: "t", MinReplicas: 0, MaxReplicas: 3, MaxTTL: time.Hour,
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("基线配置必须通过：%v", err)
	}
	bad := base
	bad.Addr = "0.0.0.0:8199"
	if err := bad.Validate(); err == nil {
		t.Fatal("非回环绑定必须拒起")
	}
	weak := base
	weak.Token = "short"
	if err := weak.Validate(); err == nil {
		t.Fatal("弱 token 必须拒起")
	}
	loose := base
	loose.MaxReplicas = 9
	if err := loose.Validate(); err == nil {
		t.Fatal("副本上限超过 3 必须拒起")
	}
	long := base
	long.MaxTTL = 48 * time.Hour
	if err := long.Validate(); err == nil {
		t.Fatal("TTL 上限超过 24h 必须拒起")
	}
}
