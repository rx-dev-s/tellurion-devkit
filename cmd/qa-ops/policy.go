package main

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

type Verb string

const (
	VerbGitopsPatch  Verb = "gitops_patch"
	VerbGitopsRevert Verb = "gitops_revert"
	VerbRestartPods  Verb = "restart_pods"
	VerbRunSmoke     Verb = "run_smoke"
	VerbSilenceAlert Verb = "silence_alert"
	VerbCreateEnv    Verb = "create_env"
	VerbDestroyEnv   Verb = "destroy_env"
	VerbInfraPlan    Verb = "infra_plan"
)

var allVerbs = []Verb{
	VerbGitopsPatch, VerbGitopsRevert, VerbRestartPods, VerbRunSmoke,
	VerbSilenceAlert, VerbCreateEnv, VerbDestroyEnv, VerbInfraPlan,
}

// Request 是唯一的写入口形状。白名单之外没有字段，也没有「原始命令」这种逃生阀。
type Request struct {
	Verb       Verb   `json:"verb"`
	Reason     string `json:"reason"`
	Namespace  string `json:"namespace,omitempty"`
	Service    string `json:"service,omitempty"`
	Image      string `json:"image,omitempty"`
	Commit     string `json:"commit,omitempty"`
	URL        string `json:"url,omitempty"`
	Alert      string `json:"alert,omitempty"`
	Env        string `json:"env,omitempty"`
	TTLSeconds int    `json:"ttl_seconds,omitempty"`
	Replicas   *int   `json:"replicas,omitempty"`
}

// ActionError 的 Code 直接进 HTTP 响应与审计，便于「拒绝原因」可机械统计。
type ActionError struct {
	Code    string
	Message string
}

func (e *ActionError) Error() string { return e.Code + ": " + e.Message }

func actionErr(code, format string, args ...any) *ActionError {
	return &ActionError{Code: code, Message: fmt.Sprintf(format, args...)}
}

func errorCode(err error) string {
	if ae, ok := err.(*ActionError); ok {
		return ae.Code
	}
	return "internal_error"
}

var (
	namespacePattern = regexp.MustCompile(`^qa(-[a-z0-9]([a-z0-9-]*[a-z0-9])?)?$`)
	envPattern       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,30}$`)
	commitPattern    = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	imagePattern     = regexp.MustCompile(`^127\.0\.0\.1:5000/qa/[a-z0-9][a-z0-9._-]*:[A-Za-z0-9._-]{1,64}$`)
	servicePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)
)

var forbiddenWords = []string{"prod", "production", "kube-system", "kube-public", "argocd"}

// Policy 是「能做什么」的唯一实现。测试里逐条破坏它，红了才算这条护栏存在。
type Policy struct {
	MinReplicas int
	MaxReplicas int
	MaxTTL      time.Duration
}

func (p Policy) Check(r *Request) error {
	if err := p.checkCommon(r); err != nil {
		return err
	}
	return checkVerbFields(r)
}

// checkCommon 校验与动词无关的请求字段；Namespace 缺省在这里归一为 "qa"。
func (p Policy) checkCommon(r *Request) error {
	if strings.TrimSpace(r.Reason) == "" {
		return actionErr("invalid_request", "reason 必填：审计要能回答「为什么做」")
	}
	if len([]rune(r.Reason)) > 500 {
		return actionErr("invalid_request", "reason 超长（>500 字符）")
	}
	if !knownVerb(r.Verb) {
		return actionErr("invalid_request", "未知动词 %q", r.Verb)
	}
	if r.Namespace == "" {
		r.Namespace = "qa"
	}
	if err := p.checkNamespace(r.Namespace); err != nil {
		return err
	}
	if r.Replicas != nil {
		if *r.Replicas < p.MinReplicas || *r.Replicas > p.MaxReplicas {
			return actionErr("replicas_out_of_range", "副本 %d 超出 [%d,%d]", *r.Replicas, p.MinReplicas, p.MaxReplicas)
		}
	}
	if r.Env != "" {
		if !envPattern.MatchString(r.Env) {
			return actionErr("invalid_request", "env 只允许小写字母/数字/连字符（2–31 位）：%q", r.Env)
		}
		if containsForbidden(r.Env) {
			return actionErr("forbidden_target", "env %q 命中禁词（prod / kube-* / argocd）", r.Env)
		}
	}
	if r.TTLSeconds < 0 {
		return actionErr("ttl_out_of_range", "ttl_seconds 不能为负")
	}
	if r.TTLSeconds > 0 && time.Duration(r.TTLSeconds)*time.Second > p.MaxTTL {
		return actionErr("ttl_out_of_range", "ttl %ds 超过上限 %s", r.TTLSeconds, p.MaxTTL)
	}
	if r.Service != "" && !servicePattern.MatchString(r.Service) {
		return actionErr("invalid_request", "service 形状非法：%q", r.Service)
	}
	return nil
}

// checkVerbFields 校验各动词自己的必填字段，顺序与原先的内联 switch 一致。
func checkVerbFields(r *Request) error {
	switch r.Verb {
	case VerbGitopsPatch:
		if r.Service == "" {
			return actionErr("invalid_request", "gitops_patch 需要 service")
		}
		if !imagePattern.MatchString(r.Image) {
			return actionErr("forbidden_target", "image 必须以 127.0.0.1:5000/qa/<name>:<tag> 给出：%q", r.Image)
		}
	case VerbGitopsRevert:
		if !commitPattern.MatchString(strings.ToLower(r.Commit)) {
			return actionErr("invalid_request", "commit 必须是 7–40 位十六进制：%q", r.Commit)
		}
	case VerbRestartPods:
		if r.Service == "" {
			return actionErr("invalid_request", "restart_pods 需要 service")
		}
	case VerbRunSmoke:
		if r.URL == "" {
			return actionErr("invalid_request", "run_smoke 需要 url")
		}
	case VerbSilenceAlert:
		if r.Alert == "" {
			return actionErr("invalid_request", "silence_alert 需要 alert")
		}
		if r.TTLSeconds == 0 {
			return actionErr("invalid_request", "silence_alert 需要 ttl_seconds（沉默必须有期限）")
		}
	case VerbCreateEnv:
		if r.Env == "" {
			return actionErr("invalid_request", "create_env 需要 env")
		}
		if r.TTLSeconds == 0 {
			return actionErr("invalid_request", "create_env 需要 ttl_seconds（临时环境必须有回收时间）")
		}
	case VerbDestroyEnv:
		if r.Env == "" {
			return actionErr("invalid_request", "destroy_env 需要 env")
		}
	}
	return nil
}

func (p Policy) checkNamespace(ns string) error {
	if !namespacePattern.MatchString(ns) {
		return actionErr("forbidden_namespace", "命名空间 %q 不在 qa / qa-* 白名单内", ns)
	}
	if containsForbidden(ns) {
		return actionErr("forbidden_namespace", "命名空间 %q 命中禁词", ns)
	}
	return nil
}

func containsForbidden(s string) bool {
	lower := strings.ToLower(s)
	for _, w := range forbiddenWords {
		if strings.Contains(lower, w) {
			return true
		}
	}
	return false
}

func knownVerb(v Verb) bool {
	for _, candidate := range allVerbs {
		if candidate == v {
			return true
		}
	}
	return false
}
