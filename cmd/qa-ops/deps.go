package main

import (
	"context"
	"fmt"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// CommandRunner 是所有 kubectl / git / gh / terraform 调用的唯一出口。
// 动词不直接 import os/exec，测试才能逐个 verb 断言「跑的是哪条命令」。
type CommandRunner interface {
	Run(ctx context.Context, dir, name string, args ...string) (string, error)
}

type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// DBAdmin 收拢 ops.audit / ops.env_lease 与临时库的增删。
type DBAdmin interface {
	EnsureSchema(ctx context.Context) error
	AppendAudit(ctx context.Context, rec Record) error
	CreateDatabase(ctx context.Context, name string) error
	DropDatabase(ctx context.Context, name string) error
	RecordLease(ctx context.Context, lease Lease) error
	ClearLease(ctx context.Context, env string) error
	ExpiredLeases(ctx context.Context, now time.Time) ([]Lease, error)
}

type Lease struct {
	Env       string
	Database  string
	ExpiresAt time.Time
}

type OSRunner struct{}

func (OSRunner) Run(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text == "" {
			return "", fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
		}
		return text, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, tail(text, 800))
	}
	return text, nil
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

var dbNamePattern = regexp.MustCompile(`^env_[a-z0-9_]{2,40}$`)

// PgAdmin 直连 QA PG：临时环境一库一 database（ADR-054 §6 第 4 条）。
type PgAdmin struct {
	Pool *pgxpool.Pool
}

func NewPgAdmin(ctx context.Context, dsn string) (*PgAdmin, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &PgAdmin{Pool: pool}, nil
}

const (
	auditDDL = `CREATE SCHEMA IF NOT EXISTS ops;
CREATE TABLE IF NOT EXISTS ops.audit (
  audit_id    text PRIMARY KEY,
  at          timestamptz NOT NULL,
  verb        text NOT NULL,
  actor       text NOT NULL,
  reason      text NOT NULL,
  target      text NOT NULL,
  status      text NOT NULL,
  commit_sha  text,
  detail      text,
  duration_ms bigint
);
CREATE TABLE IF NOT EXISTS ops.env_lease (
  env        text PRIMARY KEY,
  database   text NOT NULL,
  expires_at timestamptz NOT NULL
);`
)

func (p *PgAdmin) EnsureSchema(ctx context.Context) error {
	_, err := p.Pool.Exec(ctx, auditDDL)
	return err
}

func (p *PgAdmin) AppendAudit(ctx context.Context, rec Record) error {
	// started 与 finished 复用同一 audit_id（见 verbs.go Perform）：started 先 INSERT
	// 落库（fail-closed 依据），finished 必须 UPSERT 同一行，否则 audit_id 主键冲突。
	// `at` 保留开始时间（EXCLUDED.at 与首插相同，DO UPDATE 不覆盖它）。
	_, err := p.Pool.Exec(ctx,
		`INSERT INTO ops.audit (audit_id, at, verb, actor, reason, target, status, commit_sha, detail, duration_ms)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		 ON CONFLICT (audit_id) DO UPDATE SET
		   verb = EXCLUDED.verb,
		   actor = EXCLUDED.actor,
		   reason = EXCLUDED.reason,
		   target = EXCLUDED.target,
		   status = EXCLUDED.status,
		   commit_sha = EXCLUDED.commit_sha,
		   detail = EXCLUDED.detail,
		   duration_ms = EXCLUDED.duration_ms`,
		rec.AuditID, rec.At, string(rec.Verb), rec.Actor, rec.Reason, rec.Target,
		rec.Status, nullIfEmpty(rec.CommitSHA), nullIfEmpty(rec.Detail), rec.DurationMS)
	return err
}

func (p *PgAdmin) CreateDatabase(ctx context.Context, name string) error {
	if !dbNamePattern.MatchString(name) {
		return fmt.Errorf("database 名非法：%q", name)
	}
	_, err := p.Pool.Exec(ctx, `CREATE DATABASE `+quoteIdent(name))
	return err
}

func (p *PgAdmin) DropDatabase(ctx context.Context, name string) error {
	if !dbNamePattern.MatchString(name) {
		return fmt.Errorf("database 名非法：%q", name)
	}
	ident := quoteIdent(name)
	if _, err := p.Pool.Exec(ctx,
		`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`, name); err != nil {
		return err
	}
	_, err := p.Pool.Exec(ctx, `DROP DATABASE IF EXISTS `+ident)
	return err
}

func (p *PgAdmin) RecordLease(ctx context.Context, lease Lease) error {
	_, err := p.Pool.Exec(ctx,
		`INSERT INTO ops.env_lease (env, database, expires_at) VALUES ($1, $2, $3)
		 ON CONFLICT (env) DO UPDATE SET database = EXCLUDED.database, expires_at = EXCLUDED.expires_at`,
		lease.Env, lease.Database, lease.ExpiresAt)
	return err
}

func (p *PgAdmin) ClearLease(ctx context.Context, env string) error {
	_, err := p.Pool.Exec(ctx, `DELETE FROM ops.env_lease WHERE env = $1`, env)
	return err
}

func (p *PgAdmin) ExpiredLeases(ctx context.Context, now time.Time) ([]Lease, error) {
	rows, err := p.Pool.Query(ctx,
		`SELECT env, database, expires_at FROM ops.env_lease WHERE expires_at <= $1 ORDER BY expires_at`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Lease
	for rows.Next() {
		var l Lease
		if err := rows.Scan(&l.Env, &l.Database, &l.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func quoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
