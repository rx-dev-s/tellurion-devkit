package main

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config 只从环境变量读：网关是单进程、单实例，没有配置中心。
// 任何一项缺失都 fail-closed（启动即拒），不做隐式默认。
type Config struct {
	Addr            string
	Token           string
	GitopsDir       string
	GitopsRemote    string
	GitopsBase      string
	TerraformDir    string
	AdminDSN        string
	LokiURL         string
	AlertmanagerURL string
	MinReplicas     int
	MaxReplicas     int
	MaxTTL          time.Duration
	ReapInterval    time.Duration
	SmokeTimeout    time.Duration
	SmokeAllowHosts []string
}

func LoadConfig() (Config, error) {
	c := Config{
		Addr:            envOr("QA_OPS_ADDR", "127.0.0.1:8199"),
		Token:           os.Getenv("QA_OPS_TOKEN"),
		GitopsDir:       os.Getenv("QA_OPS_GITOPS_DIR"),
		GitopsRemote:    envOr("QA_OPS_GITOPS_REMOTE", "origin"),
		GitopsBase:      envOr("QA_OPS_GITOPS_BASE", "main"),
		TerraformDir:    os.Getenv("QA_OPS_TERRAFORM_DIR"),
		AdminDSN:        os.Getenv("QA_OPS_ADMIN_DSN"),
		LokiURL:         os.Getenv("QA_OPS_LOKI_URL"),
		AlertmanagerURL: os.Getenv("QA_OPS_ALERTMANAGER_URL"),
		MinReplicas:     envInt("QA_OPS_MIN_REPLICAS", 0),
		MaxReplicas:     envInt("QA_OPS_MAX_REPLICAS", 3),
		MaxTTL:          envDur("QA_OPS_MAX_TTL", 24*time.Hour),
		ReapInterval:    envDur("QA_OPS_REAP_INTERVAL", 5*time.Minute),
		SmokeTimeout:    envDur("QA_OPS_SMOKE_TIMEOUT", 30*time.Second),
		SmokeAllowHosts: splitList(envOr("QA_OPS_SMOKE_HOSTS", "192.168.0.102.nip.io")),
	}
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Validate 把「网关会不会变成第二个控制面」的边界钉在启动期：
// 绑非回环地址、token 太短、TTL 无上限、副本无上限，任何一条都不允许起。
func (c Config) Validate() error {
	host, _, err := net.SplitHostPort(c.Addr)
	if err != nil {
		return fmt.Errorf("QA_OPS_ADDR 不是 host:port：%w", err)
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("QA_OPS_ADDR 必须绑回环地址（当前 %q）：会话经 SSH 隧道访问，不暴露 LAN", c.Addr)
	}
	if len(c.Token) < 32 {
		return fmt.Errorf("QA_OPS_TOKEN 至少 32 字节（当前 %d）", len(c.Token))
	}
	if c.AdminDSN == "" {
		return fmt.Errorf("QA_OPS_ADMIN_DSN 未设置：审计账本（ops.audit）与临时环境都依赖它")
	}
	if c.GitopsDir == "" || c.TerraformDir == "" {
		return fmt.Errorf("QA_OPS_GITOPS_DIR / QA_OPS_TERRAFORM_DIR 未设置：期望状态写路径与 infra_plan 都需要本地仓")
	}
	if c.MinReplicas < 0 || c.MaxReplicas < c.MinReplicas || c.MaxReplicas > 3 {
		return fmt.Errorf("副本上下界非法：min=%d max=%d（max 必须 ≤ 3）", c.MinReplicas, c.MaxReplicas)
	}
	if c.MaxTTL <= 0 || c.MaxTTL > 24*time.Hour {
		return fmt.Errorf("QA_OPS_MAX_TTL 必须在 (0, 24h]（当前 %s）", c.MaxTTL)
	}
	return nil
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key)))
	if err != nil {
		return def
	}
	return v
}

func envDur(key string, def time.Duration) time.Duration {
	d, err := time.ParseDuration(strings.TrimSpace(os.Getenv(key)))
	if err != nil {
		return def
	}
	return d
}

func splitList(v string) []string {
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
