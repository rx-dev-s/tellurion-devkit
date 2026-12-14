package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type Result struct {
	Verb      Verb   `json:"verb"`
	Status    string `json:"status"`
	AuditID   string `json:"audit_id"`
	CommitSHA string `json:"commit_sha,omitempty"`
	PRURL     string `json:"pr_url,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

type Gateway struct {
	Cfg    Config
	Policy Policy
	Audit  Auditor
	Cmd    CommandRunner
	Doer   HTTPDoer
	DB     DBAdmin
	Now    func() time.Time
	NewID  func() string
}

// Perform 是唯一的执行入口：策略 → 审计(started) → 执行 → 失败回退 → 审计(finished)。
// 任何一步的审计写失败都拒绝执行/拒绝宣称成功（fail-closed）。
func (g *Gateway) Perform(ctx context.Context, req Request, actor string) (Result, error) {
	res := Result{Verb: req.Verb, AuditID: g.newID()}
	if err := g.Policy.Check(&req); err != nil {
		return res, err
	}
	start := g.now()
	started := Record{
		AuditID: res.AuditID,
		At:      start.UTC().Format(time.RFC3339Nano),
		Verb:    req.Verb,
		Actor:   actor,
		Reason:  req.Reason,
		Target:  targetOf(req),
		Status:  "started",
	}
	if err := g.Audit.Append(ctx, started); err != nil {
		return res, actionErr("audit_unavailable", "审计账本不可写，拒绝执行：%v", err)
	}

	rollback, err := g.dispatch(ctx, req, &res)
	if err != nil {
		res.Status = "failed"
		res.Detail = err.Error()
		if rollback != nil {
			if rbErr := rollback(ctx); rbErr != nil {
				res.Detail += "；回退失败：" + rbErr.Error()
			} else {
				res.Detail += "；已回退"
			}
		}
	} else {
		res.Status = "ok"
	}

	finished := started
	finished.Status = res.Status
	finished.CommitSHA = res.CommitSHA
	finished.Detail = res.Detail
	finished.DurationMS = g.now().Sub(start).Milliseconds()
	if aerr := g.Audit.Append(ctx, finished); aerr != nil {
		if err == nil {
			return res, actionErr("audit_unavailable", "收尾审计写入失败，本次动作不计为成功：%v", aerr)
		}
	}

	if err != nil {
		if _, ok := err.(*ActionError); ok {
			return res, err
		}
		return res, actionErr("execution_failed", "%v", err)
	}
	return res, nil
}

func (g *Gateway) dispatch(ctx context.Context, req Request, res *Result) (func(context.Context) error, error) {
	switch req.Verb {
	case VerbGitopsPatch:
		return g.gitopsPatch(ctx, req, res)
	case VerbGitopsRevert:
		return g.gitopsRevert(ctx, req, res)
	case VerbRestartPods:
		return g.restartPods(ctx, req, res)
	case VerbRunSmoke:
		return g.runSmoke(ctx, req, res)
	case VerbSilenceAlert:
		return g.silenceAlert(ctx, req, res)
	case VerbCreateEnv:
		return g.createEnv(ctx, req, res)
	case VerbDestroyEnv:
		return g.destroyEnv(ctx, req, res)
	case VerbInfraPlan:
		return g.infraPlan(ctx, req, res)
	default:
		return nil, actionErr("invalid_request", "未知动词 %q", req.Verb)
	}
}

var imageLine = regexp.MustCompile(`(?m)^(\s*image:\s*)(\S+)\s*$`)

// replaceImageTag 只改 image 行，其余字节保持不变；0 处或 >1 处都拒绝
// （多容器工作负载必须显式另立施工单，不做「猜改哪个」）。
func replaceImageTag(content, image string) (string, error) {
	matches := imageLine.FindAllStringIndex(content, -1)
	if len(matches) != 1 {
		return "", fmt.Errorf("workload.yaml 里 image 行数为 %d，必须恰好 1 行", len(matches))
	}
	return imageLine.ReplaceAllStringFunc(content, func(line string) string {
		sub := imageLine.FindStringSubmatch(line)
		return sub[1] + image
	}), nil
}

func (g *Gateway) gitopsPatch(ctx context.Context, req Request, res *Result) (func(context.Context) error, error) {
	rel := filepath.Join("apps", req.Service, "workload.yaml")
	file := filepath.Join(g.Cfg.GitopsDir, rel)
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("读取 %s 失败：%w", rel, err)
	}
	updated, err := replaceImageTag(string(raw), req.Image)
	if err != nil {
		return nil, err
	}
	if err := g.requireCleanWorktree(ctx); err != nil {
		return nil, err
	}
	branch := "qa-ops/patch-" + shortID(res.AuditID)
	if _, err := g.Cmd.Run(ctx, g.Cfg.GitopsDir, "git", "checkout", "-B", branch, g.Cfg.GitopsBase); err != nil {
		return nil, err
	}
	rollback := func(rbCtx context.Context) error {
		_, err := g.Cmd.Run(rbCtx, g.Cfg.GitopsDir, "git", "checkout", g.Cfg.GitopsBase)
		return err
	}
	if err := os.WriteFile(file, []byte(updated), 0o644); err != nil {
		return rollback, err
	}
	title := fmt.Sprintf("chore(qa): %s 镜像 → %s", req.Service, imageTag(req.Image))
	if err := g.commitAndPush(ctx, rel, branch, title, req); err != nil {
		return rollback, err
	}
	sha, err := g.revParse(ctx)
	if err != nil {
		return rollback, err
	}
	res.CommitSHA = sha
	prURL, err := g.openPR(ctx, branch, title, req, sha)
	if err != nil {
		return rollback, err
	}
	res.PRURL = prURL
	res.Detail = fmt.Sprintf("已推分支 %s 并开 PR；selfHeal 会在 PR 合并后接管", branch)
	return rollback, nil
}

func (g *Gateway) gitopsRevert(ctx context.Context, req Request, res *Result) (func(context.Context) error, error) {
	if err := g.requireCleanWorktree(ctx); err != nil {
		return nil, err
	}
	commit := strings.ToLower(req.Commit)
	branch := "qa-ops/revert-" + commit[:min(8, len(commit))]
	if _, err := g.Cmd.Run(ctx, g.Cfg.GitopsDir, "git", "checkout", "-B", branch, g.Cfg.GitopsBase); err != nil {
		return nil, err
	}
	rollback := func(rbCtx context.Context) error {
		_, err := g.Cmd.Run(rbCtx, g.Cfg.GitopsDir, "git", "checkout", g.Cfg.GitopsBase)
		return err
	}
	if _, err := g.Cmd.Run(ctx, g.Cfg.GitopsDir, "git", "revert", "--no-commit", commit); err != nil {
		return rollback, err
	}
	title := fmt.Sprintf("revert(qa): 回退 %s", commit[:min(8, len(commit))])
	if err := g.commitAndPush(ctx, "", branch, title, req); err != nil {
		return rollback, err
	}
	sha, err := g.revParse(ctx)
	if err != nil {
		return rollback, err
	}
	res.CommitSHA = sha
	prURL, err := g.openPR(ctx, branch, title, req, sha)
	if err != nil {
		return rollback, err
	}
	res.PRURL = prURL
	res.Detail = fmt.Sprintf("已推 revert 分支 %s 并开 PR；合并后 selfHeal 会把集群拉回期望状态", branch)
	return rollback, nil
}

func (g *Gateway) restartPods(ctx context.Context, req Request, res *Result) (func(context.Context) error, error) {
	if _, err := g.Cmd.Run(ctx, "", "kubectl", "-n", req.Namespace, "delete", "pod",
		"-l", "app="+req.Service, "--wait=false"); err != nil {
		return nil, err
	}
	out, err := g.Cmd.Run(ctx, "", "kubectl", "-n", req.Namespace, "rollout", "status",
		"deployment/"+req.Service, "--timeout=120s")
	if err != nil {
		return nil, fmt.Errorf("重启后未在期限内就绪：%w", err)
	}
	res.Detail = "删 Pod 重启（不改 Pod 模板注解，避免被 selfHeal 回滚并二次滚动）；" + tail(out, 200)
	return nil, nil
}

func (g *Gateway) runSmoke(ctx context.Context, req Request, res *Result) (func(context.Context) error, error) {
	target, err := url.Parse(req.URL)
	if err != nil {
		return nil, actionErr("invalid_request", "url 解析失败：%v", err)
	}
	if !g.smokeHostAllowed(target.Hostname()) {
		return nil, actionErr("forbidden_target", "smoke 目标 %q 不在白名单（qa 入口域名 / 回环）", target.Hostname())
	}
	timeout := g.Cfg.SmokeTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, req.URL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := g.Doer.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("smoke 请求失败：%w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("smoke 返回 %d（期望 200）：%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	res.Detail = fmt.Sprintf("GET %s → 200（%d 字节）", req.URL, len(body))
	return nil, nil
}

func (g *Gateway) silenceAlert(ctx context.Context, req Request, res *Result) (func(context.Context) error, error) {
	base := strings.TrimRight(g.Cfg.AlertmanagerURL, "/")
	if base == "" {
		return nil, actionErr("invalid_request", "QA_OPS_ALERTMANAGER_URL 未配置")
	}
	now := g.now().UTC()
	payload := map[string]any{
		"matchers":  []any{map[string]any{"name": "alertname", "value": req.Alert, "isRegex": false}},
		"startsAt":  now.Format(time.RFC3339),
		"endsAt":    now.Add(time.Duration(req.TTLSeconds) * time.Second).Format(time.RFC3339),
		"createdBy": "qa-ops",
		"comment":   req.Reason,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v2/silences", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := g.Doer.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("创建 silence 失败：%w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("创建 silence 返回 %d：%s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var created struct {
		SilenceID string `json:"silenceID"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.SilenceID == "" {
		return nil, fmt.Errorf("silence 响应缺少 silenceID：%s", strings.TrimSpace(string(raw)))
	}
	res.Detail = fmt.Sprintf("silence %s，%ds 后自动过期（不写死永久沉默）", created.SilenceID, req.TTLSeconds)
	rollback := func(rbCtx context.Context) error {
		delReq, err := http.NewRequestWithContext(rbCtx, http.MethodDelete, base+"/api/v2/silence/"+created.SilenceID, nil)
		if err != nil {
			return err
		}
		resp, err := g.Doer.Do(delReq)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 {
			return fmt.Errorf("删除 silence 返回 %d", resp.StatusCode)
		}
		return nil
	}
	return rollback, nil
}

func (g *Gateway) createEnv(ctx context.Context, req Request, res *Result) (func(context.Context) error, error) {
	lease := Lease{
		Env:       req.Env,
		Database:  "env_" + strings.ReplaceAll(req.Env, "-", "_"),
		ExpiresAt: g.now().Add(time.Duration(req.TTLSeconds) * time.Second).UTC(),
	}
	if err := g.DB.CreateDatabase(ctx, lease.Database); err != nil {
		return nil, fmt.Errorf("建库失败：%w", err)
	}
	rollback := func(rbCtx context.Context) error {
		if err := g.DB.DropDatabase(rbCtx, lease.Database); err != nil {
			return err
		}
		return g.DB.ClearLease(rbCtx, lease.Env)
	}
	if err := g.DB.RecordLease(ctx, lease); err != nil {
		return rollback, fmt.Errorf("登记 TTL 失败：%w", err)
	}
	res.Detail = fmt.Sprintf("database=%s，TTL 至 %s（回收由 TTL reaper 执行）", lease.Database, lease.ExpiresAt.Format(time.RFC3339))
	return rollback, nil
}

func (g *Gateway) destroyEnv(ctx context.Context, req Request, res *Result) (func(context.Context) error, error) {
	dbName := "env_" + strings.ReplaceAll(req.Env, "-", "_")
	if err := g.DB.DropDatabase(ctx, dbName); err != nil {
		return nil, fmt.Errorf("删库失败：%w", err)
	}
	if _, err := g.Cmd.Run(ctx, "", "kubectl", "-n", req.Namespace, "delete",
		"deployment,service,configmap", "-l", "tellurion.dev/env="+req.Env, "--ignore-not-found"); err != nil {
		return nil, fmt.Errorf("清理环境工作负载失败：%w", err)
	}
	if err := g.DB.ClearLease(ctx, req.Env); err != nil {
		return nil, fmt.Errorf("清除 TTL 记录失败：%w", err)
	}
	res.Detail = fmt.Sprintf("已删 database=%s 与 label tellurion.dev/env=%s 的工作负载", dbName, req.Env)
	return nil, nil
}

func (g *Gateway) infraPlan(ctx context.Context, req Request, res *Result) (func(context.Context) error, error) {
	if _, err := g.Cmd.Run(ctx, g.Cfg.TerraformDir, "terraform", "plan",
		"-no-color", "-input=false", "-lock=false", "-out=tfplan"); err != nil {
		return nil, fmt.Errorf("terraform plan 失败（本网关不 apply）：%w", err)
	}
	raw, err := g.Cmd.Run(ctx, g.Cfg.TerraformDir, "terraform", "show", "-json", "tfplan")
	if err != nil {
		return nil, err
	}
	summary, err := summarizePlan(raw)
	if err != nil {
		return nil, err
	}
	res.Detail = summary
	return nil, nil
}

func (g *Gateway) requireCleanWorktree(ctx context.Context) error {
	out, err := g.Cmd.Run(ctx, g.Cfg.GitopsDir, "git", "status", "--porcelain")
	if err != nil {
		return err
	}
	if strings.TrimSpace(out) != "" {
		return fmt.Errorf("k8s-gitops 工作树不干净（%d 行未提交改动），拒绝在其上叠加写动作", len(strings.Split(strings.TrimSpace(out), "\n")))
	}
	return nil
}

func (g *Gateway) commitAndPush(ctx context.Context, rel, branch, title string, req Request) error {
	if rel != "" {
		if _, err := g.Cmd.Run(ctx, g.Cfg.GitopsDir, "git", "add", "--", rel); err != nil {
			return err
		}
	} else {
		if _, err := g.Cmd.Run(ctx, g.Cfg.GitopsDir, "git", "add", "-u"); err != nil {
			return err
		}
	}
	if _, err := g.Cmd.Run(ctx, g.Cfg.GitopsDir, "git", "commit", "-m", title,
		"-m", "由 qa-ops 代提："+req.Reason); err != nil {
		return err
	}
	_, err := g.Cmd.Run(ctx, g.Cfg.GitopsDir, "git", "push", "--set-upstream", g.Cfg.GitopsRemote,
		branch, "--force-with-lease")
	return err
}

func (g *Gateway) revParse(ctx context.Context) (string, error) {
	out, err := g.Cmd.Run(ctx, g.Cfg.GitopsDir, "git", "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (g *Gateway) openPR(ctx context.Context, branch, title string, req Request, sha string) (string, error) {
	body := fmt.Sprintf("由 qa-ops 网关代提。\n\n原因：%s\n\ncommit：%s\n\n动作：%s\n", req.Reason, sha, req.Verb)
	out, err := g.Cmd.Run(ctx, g.Cfg.GitopsDir, "gh", "pr", "create",
		"--base", g.Cfg.GitopsBase, "--head", branch, "--title", title, "--body", body)
	if err != nil {
		return "", err
	}
	return lastLine(out), nil
}

func (g *Gateway) smokeHostAllowed(host string) bool {
	if host == "127.0.0.1" || host == "localhost" {
		return true
	}
	for _, suffix := range g.Cfg.SmokeAllowHosts {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

func (g *Gateway) newID() string {
	if g.NewID != nil {
		return g.NewID()
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func (g *Gateway) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func targetOf(req Request) string {
	switch req.Verb {
	case VerbGitopsPatch, VerbRestartPods:
		return req.Namespace + "/" + req.Service
	case VerbGitopsRevert:
		return req.Commit
	case VerbRunSmoke:
		return req.URL
	case VerbSilenceAlert:
		return req.Alert
	case VerbCreateEnv, VerbDestroyEnv:
		return req.Env
	default:
		return g_repoTarget
	}
}

const g_repoTarget = "k8s-gitops/tfplan"

func imageTag(image string) string {
	if i := strings.LastIndex(image, ":"); i >= 0 {
		return image[i+1:]
	}
	return image
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

type planSummary struct {
	Create  int
	Update  int
	Delete  int
	Replace int
	Noop    int
	Address []string
}

func summarizePlan(raw string) (string, error) {
	var doc struct {
		ResourceChanges []struct {
			Address string `json:"address"`
			Change  struct {
				Actions []string `json:"actions"`
			} `json:"change"`
		} `json:"resource_changes"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return "", fmt.Errorf("terraform show -json 解析失败：%w", err)
	}
	sum := planSummary{}
	for _, rc := range doc.ResourceChanges {
		switch strings.Join(rc.Change.Actions, ",") {
		case "create":
			sum.Create++
		case "update":
			sum.Update++
		case "delete":
			sum.Delete++
		case "delete,create", "create,delete":
			sum.Replace++
		case "no-op":
			sum.Noop++
			continue
		}
		if strings.Join(rc.Change.Actions, ",") != "no-op" {
			sum.Address = append(sum.Address, rc.Address)
		}
	}
	sort.Strings(sum.Address)
	// 只返回增删改计数与资源地址：计划里的值（可能含 secret）一律不出网关。
	return fmt.Sprintf("create=%d update=%d delete=%d replace=%d no-op=%d；变更资源：%s",
		sum.Create, sum.Update, sum.Delete, sum.Replace, sum.Noop, strings.Join(sum.Address, ", ")), nil
}
