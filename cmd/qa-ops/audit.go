package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Record 是三本账（PG ops.audit / Loki / commit SHA）共用的唯一形状。
type Record struct {
	AuditID    string `json:"audit_id"`
	At         string `json:"at"`
	Verb       Verb   `json:"verb"`
	Actor      string `json:"actor"`
	Reason     string `json:"reason"`
	Target     string `json:"target"`
	Status     string `json:"status"`
	CommitSHA  string `json:"commit_sha,omitempty"`
	Detail     string `json:"detail,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
}

type Auditor interface {
	Append(ctx context.Context, rec Record) error
}

// MemoryAuditor 只用于测试：断言「先写 started 再执行」「失败也留痕」。
type MemoryAuditor struct {
	Records []Record
	Err     error
}

func (m *MemoryAuditor) Append(_ context.Context, rec Record) error {
	if m.Err != nil {
		return m.Err
	}
	m.Records = append(m.Records, rec)
	return nil
}

// PgAuditor 是持久账本（fail-closed 的依据）：写不进去就不许执行。
type PgAuditor struct{ DB DBAdmin }

func (a PgAuditor) Append(ctx context.Context, rec Record) error {
	return a.DB.AppendAudit(ctx, rec)
}

// LokiAuditor 是镜像账本（便于 Grafana 里按 verb/status 直接检索）。
type LokiAuditor struct {
	URL  string
	Doer HTTPDoer
}

func (l LokiAuditor) Append(ctx context.Context, rec Record) error {
	if l.URL == "" {
		return nil
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	payload := map[string]any{
		"streams": []any{map[string]any{
			"stream": map[string]string{"job": "qa-ops", "verb": string(rec.Verb), "status": rec.Status},
			"values": [][]string{{fmt.Sprintf("%d", time.Now().UnixNano()), string(line)}},
		}},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(l.URL, "/")+"/loki/api/v1/push", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := l.Doer.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("loki push 返回 %d", resp.StatusCode)
	}
	return nil
}

// MultiAuditor：required 失败即拒；optional 失败只记日志。
// 这样「Loki 挂了」不会让网关拒绝执行（那正是最需要动手的时候），
// 但「PG 账本写不进去」必须拒绝——审计没有落库 = 这次写动作不可追溯。
type MultiAuditor struct {
	Required Auditor
	Optional Auditor
	Logf     func(format string, args ...any)
}

func (m MultiAuditor) Append(ctx context.Context, rec Record) error {
	if err := m.Required.Append(ctx, rec); err != nil {
		return err
	}
	if m.Optional != nil {
		if err := m.Optional.Append(ctx, rec); err != nil && m.Logf != nil {
			m.Logf("optional auditor failed (verb=%s status=%s): %v", rec.Verb, rec.Status, err)
		}
	}
	return nil
}
