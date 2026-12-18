package isolateddb

import (
	"strings"
	"testing"
)

func TestValidateDSNAllowsWhitelistedIsolatedDatabases(t *testing.T) {
	cases := []string{
		"postgres://postgres:secret@127.0.0.1:15432/env_rounda",
		"postgres://postgres:secret@127.0.0.1:15432/tellurion_test_ci_123",
		"postgres://postgres:secret@127.0.0.1:15432/tellurion_e2e_rounda?sslmode=disable",
	}
	for _, dsn := range cases {
		target, err := ValidateDSN(dsn)
		if err != nil {
			t.Fatalf("ValidateDSN(%q) 期望通过，得到错误：%v", dsn, err)
		}
		if target.Database == "" {
			t.Fatalf("ValidateDSN(%q) 未解析出数据库名", dsn)
		}
	}
}

func TestValidateDSNRejectsSharedTellurionNextAndNonWhitelist(t *testing.T) {
	cases := []struct {
		name string
		dsn  string
		want string
	}{
		{name: "shared tellurion default db", dsn: "postgres://postgres:secret@127.0.0.1:15432/tellurion", want: "tellurion-next"},
		{name: "shared tellurion-next db", dsn: "postgres://postgres:secret@127.0.0.1:15432/tellurion-next", want: "tellurion-next"},
		{name: "shared tellurion_next db", dsn: "postgres://postgres:secret@127.0.0.1:15432/tellurion_next", want: "tellurion-next"},
		{name: "shared compose host", dsn: "postgres://postgres:secret@tellurion-next-pg-1:5432/env_rounda", want: "tellurion-next"},
		{name: "non whitelisted db", dsn: "postgres://postgres:secret@127.0.0.1:15432/mydb", want: "白名单"},
		{name: "system db postgres", dsn: "postgres://postgres:secret@127.0.0.1:15432/postgres", want: "系统库"},
		{name: "env prefix too short", dsn: "postgres://postgres:secret@127.0.0.1:15432/env_a", want: "白名单"},
		{name: "project query marker", dsn: "postgres://postgres:secret@127.0.0.1:15432/env_rounda?project=tellurion-next", want: "tellurion-next"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ValidateDSN(tc.dsn)
			if err == nil {
				t.Fatalf("负控失败：ValidateDSN(%q) 期望拒绝，却通过了", tc.dsn)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("错误信息 %q 未包含 %q", err.Error(), tc.want)
			}
		})
	}
}
