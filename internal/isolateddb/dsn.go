// Package isolateddb 是 V3 E2E 测试接口共用的隔离库入口守卫。
//
// fixture-loader 与 db-observer 都只允许把连接指向「一次性隔离库」：
//   - 拒绝共享 tellurion-next（库名 tellurion / tellurion-next / tellurion_next，
//     以及 host 指向 tellurion-next compose 服务）；
//   - 库名必须在白名单内（env_* / tellurion_test_* / tellurion_e2e_*）。
//
// 校验发生在建立任何连接之前；失败必须让调用方非零退出。
package isolateddb

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
)

// allowedDatabase 是隔离库名白名单：
//   - env_*：qa-ops 创建的临时 QA 环境库；
//   - tellurion_test_*：本地/CI 一次性的测试库；
//   - tellurion_e2e_*：专用 E2E 隔离库。
var allowedDatabase = regexp.MustCompile(`^(env_[a-z0-9_]{2,40}|tellurion_test_[a-z0-9_]{2,40}|tellurion_e2e_[a-z0-9_]{2,40})$`)

// Target 是从 DSN 解析出来的、已通过隔离校验的目标。
type Target struct {
	Host     string
	Port     uint16
	Database string
	User     string
}

// ValidateDSN 解析并校验 DSN。任何非隔离目标都返回错误（调用方必须非零退出）。
func ValidateDSN(dsn string) (Target, error) {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return Target{}, fmt.Errorf("DSN 为空：需要一次性隔离库连接串（库名须匹配 env_* / tellurion_test_* / tellurion_e2e_*）")
	}

	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return Target{}, fmt.Errorf("DSN 无法解析：%w", err)
	}

	host := strings.ToLower(strings.TrimSpace(cfg.Host))
	db := strings.ToLower(strings.TrimSpace(cfg.Database))
	raw := strings.ToLower(dsn)

	if db == "" {
		return Target{}, fmt.Errorf("DSN 缺少数据库名：拒绝连接到未声明的默认库")
	}
	if isSharedTellurionNextDatabase(db) || isSharedTellurionNextHost(host) || strings.Contains(raw, "project=tellurion-next") || strings.Contains(raw, "project=tellurion_next") {
		return Target{}, fmt.Errorf("拒绝共享 tellurion-next 目标（host=%q database=%q）：请使用一次性隔离库，库名必须匹配 env_* / tellurion_test_* / tellurion_e2e_*", cfg.Host, cfg.Database)
	}
	switch db {
	case "postgres", "template0", "template1":
		return Target{}, fmt.Errorf("拒绝系统库 %q：请使用一次性隔离库（env_* / tellurion_test_* / tellurion_e2e_*）", cfg.Database)
	}
	if !allowedDatabase.MatchString(db) {
		return Target{}, fmt.Errorf("库名 %q 不在隔离白名单内：只允许 env_* / tellurion_test_* / tellurion_e2e_*（小写字母/数字/下划线，2..40 字符）", cfg.Database)
	}

	return Target{
		Host:     cfg.Host,
		Port:     cfg.Port,
		Database: cfg.Database,
		User:     cfg.User,
	}, nil
}

func isSharedTellurionNextDatabase(db string) bool {
	if db == "tellurion" {
		return true
	}
	return strings.Contains(db, "tellurion-next") || strings.Contains(db, "tellurion_next")
}

func isSharedTellurionNextHost(host string) bool {
	if host == "tellurion-next" || strings.HasPrefix(host, "tellurion-next-") {
		return true
	}
	return strings.Contains(host, "tellurion-next") || strings.Contains(host, "tellurion_next")
}

// MaskDSN 返回不含密码 / 不带 query 的脱敏目标描述，用于日志与输出。
func MaskDSN(t Target) string {
	user := t.User
	if user == "" {
		user = "<user>"
	}
	host := t.Host
	if host == "" {
		host = "<host>"
	}
	return fmt.Sprintf("postgres://%s@%s:%d/%s", user, host, t.Port, t.Database)
}
