package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func runPersona(t *testing.T, args []string, env map[string]string, now time.Time) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	deps := Deps{Now: func() time.Time { return now }}
	code := mainWith(args, func(k string) string { return env[k] }, &stdout, &stderr, deps)
	return code, stdout.String(), stderr.String()
}

func verifyHS256(t *testing.T, token, secret string) Claims {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token 不是三段 JWT：%q", token)
	}
	signingInput := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(signingInput))
	wantSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if parts[2] != wantSig {
		t.Fatalf("HS256 签名不匹配")
	}
	headerRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatal(err)
	}
	var header map[string]string
	if err := json.Unmarshal(headerRaw, &header); err != nil {
		t.Fatal(err)
	}
	if header["alg"] != "HS256" || header["typ"] != "JWT" {
		t.Fatalf("header=%v", header)
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var claims Claims
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatal(err)
	}
	return claims
}

func TestIssuesTokensForCoreAndOrchestrationRoles(t *testing.T) {
	now := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	cases := []struct {
		realm string
		role  string
		num   bool
	}{
		{"core", "viewer", true},
		{"core", "trader", true},
		{"core", "admin", true},
		{"core", "service", false},
		{"orchestration", "reviewer", true},
		{"orchestration", "approver", true},
		{"orchestration", "human_reviewer", true},
	}
	secret := "unit-test-secret"
	for _, tc := range cases {
		t.Run(tc.realm+"_"+tc.role, func(t *testing.T) {
			outDir := t.TempDir()
			code, stdout, stderr := runPersona(t, []string{
				"--realm", tc.realm, "--role", tc.role,
				"--subject", "e2e_" + tc.role, "--out-dir", outDir,
			}, map[string]string{"JWT_SECRET": secret}, now)
			if code != exitOK {
				t.Fatalf("exit=%d stderr=%s", code, stderr)
			}
			var sum Summary
			if err := json.Unmarshal([]byte(stdout), &sum); err != nil {
				t.Fatalf("decode summary: %v\n%s", err, stdout)
			}
			if !sum.OK || sum.Realm != tc.realm || sum.Claims.Role != tc.role {
				t.Fatalf("summary=%+v", sum)
			}
			if sum.Claims.Kind != "access" || sum.Claims.Issuer != "tellurion" {
				t.Fatalf("claims=%+v", sum.Claims)
			}
			if sum.Claims.IssuedAt != now.Unix() || sum.Claims.ExpiresAt != now.Add(time.Hour).Unix() {
				t.Fatalf("iat/exp 不符合预期：%+v", sum.Claims)
			}
			if tc.num {
				if sum.Claims.Subject == "" || sum.Claims.Subject == sum.Claims.Username {
					t.Fatalf("非 service 角色 sub 应为数字：%q", sum.Claims.Subject)
				}
				for _, r := range sum.Claims.Subject {
					if r < '0' || r > '9' {
						t.Fatalf("sub=%q 不是数字", sum.Claims.Subject)
					}
				}
			}
			info, err := os.Stat(sum.TokenFile)
			if err != nil {
				t.Fatalf("stat token file: %v", err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Fatalf("token 文件权限=%#o，期望 0600", info.Mode().Perm())
			}
			tokenBytes, err := os.ReadFile(sum.TokenFile)
			if err != nil {
				t.Fatal(err)
			}
			token := string(tokenBytes)
			claims := verifyHS256(t, token, secret)
			if claims != sum.Claims {
				t.Fatalf("文件里的 claims=%+v，摘要=%+v", claims, sum.Claims)
			}
			digest := sha256.Sum256([]byte(token))
			if sum.TokenSHA256 != hex.EncodeToString(digest[:]) {
				t.Fatal("token_sha256 不匹配")
			}
			if sum.TokenRedacted != "<redacted>" {
				t.Fatalf("token_redacted=%q", sum.TokenRedacted)
			}
			if strings.Contains(stdout, token) || strings.Contains(stdout, secret) || strings.Contains(stderr, token) {
				t.Fatal("stdout/stderr 泄露了原始 token 或 secret")
			}
		})
	}
}

func TestAgentPersonaDeniedAdminReviewerApprover(t *testing.T) {
	now := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	cases := []struct {
		name    string
		args    []string
		persona string
	}{
		{"agent admin", []string{"--realm", "core", "--role", "admin"}, "agent"},
		{"agent reviewer", []string{"--realm", "orchestration", "--role", "reviewer"}, "agent"},
		{"agent approver", []string{"--realm", "orchestration", "--role", "approver"}, "agent"},
		{"agent human_reviewer", []string{"--realm", "orchestration", "--role", "human_reviewer"}, "agent"},
		{"agent subject admin", []string{"--realm", "core", "--role", "admin", "--subject", "agent:copilot"}, "human"},
		{"agent_ prefix reviewer", []string{"--realm", "orchestration", "--role", "reviewer", "--subject", "agent_researcher"}, "human"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outDir := t.TempDir()
			args := append(append([]string{}, tc.args...), "--out-dir", outDir, "--persona", tc.persona)
			code, stdout, stderr := runPersona(t, args, map[string]string{"JWT_SECRET": "unit-test-secret"}, now)
			if code == exitOK {
				t.Fatalf("负控失败：agent persona 被授予了 %v", tc.args)
			}
			if stdout != "" {
				t.Fatalf("被拒绝时 stdout 应为空：%s", stdout)
			}
			if !strings.Contains(stderr, "agent") {
				t.Fatalf("stderr 未说明 agent 断言：%s", stderr)
			}
			entries, err := os.ReadDir(outDir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("被拒绝时不应写 token 文件：%v", entries)
			}
		})
	}
}

func TestAgentPersonaAllowedNonPrivilegedRole(t *testing.T) {
	now := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	code, _, stderr := runPersona(t, []string{
		"--realm", "core", "--role", "viewer", "--persona", "agent", "--out-dir", t.TempDir(),
	}, map[string]string{"JWT_SECRET": "unit-test-secret"}, now)
	if code != exitOK {
		t.Fatalf("agent viewer 应允许签发：exit=%d stderr=%s", code, stderr)
	}
}

func TestRejectsWrongRealmRoleAndMissingSecret(t *testing.T) {
	now := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		args []string
		env  map[string]string
	}{
		{"orch with admin", []string{"--realm", "orchestration", "--role", "admin", "--out-dir", t.TempDir()}, map[string]string{"JWT_SECRET": "s"}},
		{"core with reviewer", []string{"--realm", "core", "--role", "reviewer", "--out-dir", t.TempDir()}, map[string]string{"JWT_SECRET": "s"}},
		{"unknown role", []string{"--role", "superuser", "--out-dir", t.TempDir()}, map[string]string{"JWT_SECRET": "s"}},
		{"missing secret", []string{"--realm", "core", "--role", "viewer", "--out-dir", t.TempDir()}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, _, stderr := runPersona(t, tc.args, tc.env, now)
			if code == exitOK {
				t.Fatalf("负控失败：%s 返回 0", tc.name)
			}
			if stderr == "" {
				t.Fatal("缺少错误说明")
			}
		})
	}
}

func TestSubjectIDTTLAndPermissionHardening(t *testing.T) {
	now := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	outDir := t.TempDir()
	// 预置一个 0644 文件，验证签发会把它收紧回 0600。
	pre := outDir + "/core_viewer_precreated.token"
	if err := os.WriteFile(pre, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runPersona(t, []string{
		"--realm", "core", "--role", "viewer", "--subject", "precreated",
		"--subject-id", "42", "--ttl", "30m", "--out-dir", outDir,
	}, map[string]string{"JWT_SECRET": "unit-test-secret"}, now)
	if code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, stderr)
	}
	var sum Summary
	if err := json.Unmarshal([]byte(stdout), &sum); err != nil {
		t.Fatal(err)
	}
	if sum.Claims.Subject != "42" {
		t.Fatalf("sub=%q", sum.Claims.Subject)
	}
	if sum.Claims.ExpiresAt-sum.Claims.IssuedAt != 1800 {
		t.Fatalf("ttl=%d", sum.Claims.ExpiresAt-sum.Claims.IssuedAt)
	}
	if sum.TokenFile != pre {
		t.Fatalf("token file=%q，期望覆盖既有路径 %q", sum.TokenFile, pre)
	}
	info, err := os.Stat(pre)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("既有文件权限未被收紧：%#o", info.Mode().Perm())
	}
}

func TestDefaultServiceSubjectAndSecretFallback(t *testing.T) {
	now := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	code, stdout, stderr := runPersona(t, []string{
		"--role", "service", "--out-dir", t.TempDir(),
	}, map[string]string{"AUTH_JWT_SECRET": "fallback-secret"}, now)
	if code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, stderr)
	}
	var sum Summary
	if err := json.Unmarshal([]byte(stdout), &sum); err != nil {
		t.Fatal(err)
	}
	if sum.Realm != "core" || sum.Claims.Subject != "service:devkit" || sum.Claims.Role != "service" {
		t.Fatalf("summary=%+v", sum)
	}
}
