package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	exitOK    = 0
	exitFail  = 1
	exitUsage = 2

	maxTTL = 24 * time.Hour
)

var (
	coreRoles = map[string]struct{}{
		"viewer": {}, "trader": {}, "admin": {}, "service": {},
	}
	orchRoles = map[string]struct{}{
		"reviewer": {}, "approver": {}, "human_reviewer": {},
	}
	agentForbiddenRoles = map[string]struct{}{
		"admin": {}, "reviewer": {}, "approver": {}, "human_reviewer": {},
	}
)

type Config struct {
	Realm     string
	Role      string
	Subject   string
	SubjectID int64
	Persona   string
	TTL       time.Duration
	OutDir    string
	Issuer    string
}

type Claims struct {
	Username  string `json:"username"`
	Role      string `json:"role"`
	Kind      string `json:"kind"`
	Subject   string `json:"sub"`
	Issuer    string `json:"iss"`
	IssuedAt  int64  `json:"iat"`
	ExpiresAt int64  `json:"exp"`
}

type Summary struct {
	OK            bool   `json:"ok"`
	Realm         string `json:"realm"`
	Persona       string `json:"persona"`
	Claims        Claims `json:"claims"`
	IssuedAt      string `json:"issued_at"`
	ExpiresAt     string `json:"expires_at"`
	TokenFile     string `json:"token_file"`
	TokenSHA256   string `json:"token_sha256"`
	TokenRedacted string `json:"token_redacted"`
}

type Deps struct {
	Now func() time.Time
}

func main() {
	os.Exit(mainWith(os.Args[1:], os.Getenv, os.Stdout, os.Stderr, Deps{Now: time.Now}))
}

func mainWith(args []string, getenv func(string) string, stdout, stderr io.Writer, deps Deps) int {
	cfg, err := parseConfig(args, getenv)
	if err != nil {
		fmt.Fprintf(stderr, "persona-token: FAIL — %v\n", err)
		return exitUsage
	}
	if err := validateRealmRole(cfg.Realm, cfg.Role); err != nil {
		fmt.Fprintf(stderr, "persona-token: FAIL — %v\n", err)
		return exitFail
	}
	if isAgentPersona(cfg.Persona, cfg.Subject) {
		if _, denied := agentForbiddenRoles[strings.ToLower(cfg.Role)]; denied {
			fmt.Fprintf(stderr, "persona-token: FAIL — agent persona 不得获得 %q 角色（禁止 admin/reviewer/approver/human_reviewer）；拒绝签发，未写 token 文件\n", cfg.Role)
			return exitFail
		}
	}
	secret := strings.TrimSpace(getenv("JWT_SECRET"))
	if secret == "" {
		secret = strings.TrimSpace(getenv("AUTH_JWT_SECRET"))
	}
	if secret == "" {
		fmt.Fprintln(stderr, "persona-token: FAIL — JWT_SECRET（或 AUTH_JWT_SECRET）未设置；密钥只从环境读，不落盘")
		return exitFail
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	now := deps.Now().UTC().Truncate(time.Second)
	claims, err := buildClaims(cfg, now)
	if err != nil {
		fmt.Fprintf(stderr, "persona-token: FAIL — %v\n", err)
		return exitFail
	}
	token, err := mintHS256([]byte(secret), claims)
	if err != nil {
		fmt.Fprintf(stderr, "persona-token: FAIL — 签发失败：%v\n", err)
		return exitFail
	}
	path, err := writeTokenFile(cfg.OutDir, cfg, token)
	if err != nil {
		fmt.Fprintf(stderr, "persona-token: FAIL — %v\n", err)
		return exitFail
	}
	sum := sha256.Sum256([]byte(token))
	summary := Summary{
		OK:            true,
		Realm:         cfg.Realm,
		Persona:       cfg.Persona,
		Claims:        claims,
		IssuedAt:      time.Unix(claims.IssuedAt, 0).UTC().Format(time.RFC3339),
		ExpiresAt:     time.Unix(claims.ExpiresAt, 0).UTC().Format(time.RFC3339),
		TokenFile:     path,
		TokenSHA256:   hex.EncodeToString(sum[:]),
		TokenRedacted: "<redacted>",
	}
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
	return exitOK
}

func parseConfig(args []string, getenv func(string) string) (Config, error) {
	cfg := Config{
		Persona: strings.TrimSpace(getenv("PERSONA_TOKEN_PERSONA")),
		OutDir:  strings.TrimSpace(getenv("PERSONA_TOKEN_OUT_DIR")),
		Issuer:  strings.TrimSpace(getenv("PERSONA_TOKEN_ISSUER")),
	}
	ttlRaw := strings.TrimSpace(getenv("PERSONA_TOKEN_TTL"))
	fs := flag.NewFlagSet("persona-token", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&cfg.Realm, "realm", "", "core | orchestration（缺省按角色推断）")
	fs.StringVar(&cfg.Role, "role", "", "core: viewer/trader/admin/service；orchestration: reviewer/approver/human_reviewer")
	fs.StringVar(&cfg.Subject, "subject", "", "用户名 / 服务主体（缺省 e2e_<role> 或 service:devkit）")
	fs.Int64Var(&cfg.SubjectID, "subject-id", 0, "非 service 角色的数字 sub（缺省由 subject 确定性派生）")
	fs.StringVar(&cfg.Persona, "persona", cfg.Persona, "persona 标签（如 human / agent；缺省取 PERSONA_TOKEN_PERSONA 或 human）")
	fs.StringVar(&ttlRaw, "ttl", ttlRaw, "有效期（Go duration，缺省 1h，最大 24h）")
	fs.StringVar(&cfg.OutDir, "out-dir", cfg.OutDir, "token 文件输出目录（缺省取 PERSONA_TOKEN_OUT_DIR）")
	if err := fs.Parse(args); err != nil {
		return cfg, err
	}
	if fs.NArg() > 0 {
		return cfg, fmt.Errorf("多余参数：%v", fs.Args())
	}
	cfg.Realm = strings.ToLower(strings.TrimSpace(cfg.Realm))
	cfg.Role = strings.ToLower(strings.TrimSpace(cfg.Role))
	if cfg.Role == "" {
		return cfg, fmt.Errorf("缺少 --role")
	}
	if cfg.Realm == "" {
		switch {
		case hasRole(coreRoles, cfg.Role):
			cfg.Realm = "core"
		case hasRole(orchRoles, cfg.Role):
			cfg.Realm = "orchestration"
		default:
			return cfg, fmt.Errorf("角色 %q 不属于任何 realm（core: viewer/trader/admin/service；orchestration: reviewer/approver/human_reviewer）", cfg.Role)
		}
	}
	if cfg.Subject == "" {
		if cfg.Role == "service" {
			cfg.Subject = "service:devkit"
		} else {
			cfg.Subject = "e2e_" + cfg.Role
		}
	}
	if cfg.Persona == "" {
		cfg.Persona = "human"
	}
	if ttlRaw == "" {
		ttlRaw = "1h"
	}
	ttl, err := time.ParseDuration(ttlRaw)
	if err != nil {
		return cfg, fmt.Errorf("--ttl=%q 不是合法 duration：%w", ttlRaw, err)
	}
	if ttl <= 0 || ttl > maxTTL {
		return cfg, fmt.Errorf("--ttl=%s 必须在 (0, %s]", ttl, maxTTL)
	}
	cfg.TTL = ttl
	if strings.TrimSpace(cfg.OutDir) == "" {
		return cfg, fmt.Errorf("缺少 --out-dir（或 PERSONA_TOKEN_OUT_DIR）：token 只写入文件，不打印到 stdout")
	}
	if cfg.Issuer == "" {
		cfg.Issuer = "tellurion"
	}
	if cfg.SubjectID < 0 {
		return cfg, fmt.Errorf("--subject-id 不能为负")
	}
	return cfg, nil
}

func validateRealmRole(realm, role string) error {
	switch realm {
	case "core":
		if !hasRole(coreRoles, role) {
			return fmt.Errorf("core realm 不支持角色 %q（只允许 viewer/trader/admin/service）", role)
		}
	case "orchestration":
		if !hasRole(orchRoles, role) {
			return fmt.Errorf("orchestration realm 不支持角色 %q（只允许 reviewer/approver/human_reviewer）", role)
		}
	default:
		return fmt.Errorf("未知 realm %q（core / orchestration）", realm)
	}
	return nil
}

func hasRole(set map[string]struct{}, role string) bool {
	_, ok := set[role]
	return ok
}

func isAgentPersona(persona, subject string) bool {
	p := strings.ToLower(strings.TrimSpace(persona))
	if p == "agent" || strings.HasPrefix(p, "agent_") || strings.HasPrefix(p, "agent:") {
		return true
	}
	s := strings.ToLower(strings.TrimSpace(subject))
	return strings.HasPrefix(s, "agent:") || strings.HasPrefix(s, "agent_")
}

func buildClaims(cfg Config, now time.Time) (Claims, error) {
	sub := cfg.Subject
	username := cfg.Subject
	if cfg.Role == "service" {
		if strings.TrimSpace(sub) == "" {
			return Claims{}, fmt.Errorf("service 角色需要非空 subject")
		}
	} else {
		id := cfg.SubjectID
		if id == 0 {
			id = deriveSubjectID(cfg.Subject)
		}
		sub = strconv.FormatInt(id, 10)
	}
	return Claims{
		Username:  username,
		Role:      cfg.Role,
		Kind:      "access",
		Subject:   sub,
		Issuer:    cfg.Issuer,
		IssuedAt:  now.Unix(),
		ExpiresAt: now.Add(cfg.TTL).Unix(),
	}, nil
}

func deriveSubjectID(subject string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(subject))
	return int64(h.Sum64()%1_000_000_000) + 1000
}

func mintHS256(secret []byte, claims Claims) (string, error) {
	header := map[string]string{"alg": "HS256", "typ": "JWT"}
	hb, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	cb, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	signingInput := enc.EncodeToString(hb) + "." + enc.EncodeToString(cb)
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(signingInput))
	sig := enc.EncodeToString(mac.Sum(nil))
	return signingInput + "." + sig, nil
}

func writeTokenFile(outDir string, cfg Config, token string) (string, error) {
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return "", fmt.Errorf("创建输出目录 %q 失败：%w", outDir, err)
	}
	if err := os.Chmod(outDir, 0o700); err != nil {
		return "", fmt.Errorf("设置输出目录权限失败：%w", err)
	}
	name := fmt.Sprintf("%s_%s_%s.token", cfg.Realm, cfg.Role, sanitizeFilename(cfg.Subject))
	path := filepath.Join(outDir, name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", fmt.Errorf("打开 token 文件 %q 失败：%w", path, err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return "", fmt.Errorf("设置 token 文件权限失败：%w", err)
	}
	if _, err := io.WriteString(f, token); err != nil {
		_ = f.Close()
		return "", fmt.Errorf("写入 token 文件失败：%w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("关闭 token 文件失败：%w", err)
	}
	return path, nil
}

func sanitizeFilename(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		out = "token"
	}
	if len(out) > 48 {
		out = out[:48]
	}
	return out
}
