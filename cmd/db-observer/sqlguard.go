package main

import (
	"fmt"
	"strings"
)

// 禁止出现在只读 SQL 里的词（小写、按完整词边界匹配）。
//
// 双重防线：这里是语句级拒绝，执行侧还会开 READ ONLY 事务兜底。
var forbiddenSQLWords = map[string]struct{}{
	// 写 / DDL / 权限
	"insert": {}, "update": {}, "delete": {}, "merge": {}, "upsert": {},
	"drop": {}, "alter": {}, "create": {}, "truncate": {}, "rename": {},
	"grant": {}, "revoke": {}, "comment": {}, "security": {},
	"copy": {}, "call": {}, "do": {}, "execute": {}, "prepare": {}, "deallocate": {},
	"vacuum": {}, "analyze": {}, "cluster": {}, "reindex": {}, "refresh": {},
	"lock": {}, "unlock": {},
	// 事务 / 会话状态
	"begin": {}, "commit": {}, "rollback": {}, "savepoint": {}, "release": {},
	"set": {}, "reset": {}, "listen": {}, "notify": {}, "unlisten": {},
	// 写文件 / 外部连接 / 序列
	"load": {}, "into": {}, "outfile": {}, "dumpfile": {}, "import": {},
	"share": {}, "writable": {},
	"dblink": {}, "lo_import": {}, "lo_export": {}, "lo_unlink": {},
	"pg_terminate_backend": {}, "pg_cancel_backend": {}, "pg_read_file": {},
	"pg_read_binary_file": {}, "pg_write_file": {}, "pg_ls_dir": {},
	"set_config": {}, "nextval": {}, "setval": {},
}

// ValidateReadOnlySQL 校验一条 SQL 只能是单条只读 SELECT / WITH ... SELECT。
//
// 返回去掉尾分号的 SQL。任何写语句、多语句、SELECT INTO / FOR UPDATE 等都被拒绝。
func ValidateReadOnlySQL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("SQL 为空：只允许单条 SELECT")
	}
	masked, err := maskSQL(trimmed)
	if err != nil {
		return "", err
	}
	parts := strings.Split(masked, ";")
	stmts := make([]string, 0, 2)
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			stmts = append(stmts, p)
		}
	}
	if len(stmts) == 0 {
		return "", fmt.Errorf("SQL 为空：只允许单条 SELECT")
	}
	if len(stmts) > 1 {
		return "", fmt.Errorf("拒绝多语句 SQL：只允许单条 SELECT（发现 %d 条语句）", len(stmts))
	}
	words := sqlWords(stmts[0])
	if len(words) == 0 {
		return "", fmt.Errorf("SQL 没有可识别语句：只允许单条 SELECT")
	}
	if words[0] != "select" && words[0] != "with" {
		return "", fmt.Errorf("只允许 SELECT / WITH ... SELECT（首词是 %q）", words[0])
	}
	for _, w := range words {
		if _, banned := forbiddenSQLWords[w]; banned {
			return "", fmt.Errorf("拒绝写语句 / 危险关键字 %q：db-observer 只允许只读 SELECT", w)
		}
	}
	out := strings.TrimSpace(raw)
	out = strings.TrimSuffix(out, ";")
	return strings.TrimSpace(out), nil
}

// maskSQL 把注释、字符串字面量、引号标识符与 dollar-quoted 块替换为空格，
// 只保留语句结构（分号、关键字与标点），供语句切分与关键字扫描使用。
func maskSQL(sql string) (string, error) {
	var b strings.Builder
	b.Grow(len(sql))
	for i := 0; i < len(sql); {
		c := sql[i]
		switch {
		case c == '-' && i+1 < len(sql) && sql[i+1] == '-':
			b.WriteByte(' ')
			i += 2
			for i < len(sql) && sql[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(sql) && sql[i+1] == '*':
			depth := 1
			i += 2
			for i < len(sql) && depth > 0 {
				if i+1 < len(sql) && sql[i] == '/' && sql[i+1] == '*' {
					depth++
					i += 2
					continue
				}
				if i+1 < len(sql) && sql[i] == '*' && sql[i+1] == '/' {
					depth--
					i += 2
					continue
				}
				i++
			}
			if depth != 0 {
				return "", fmt.Errorf("SQL 含未闭合的块注释")
			}
			b.WriteByte(' ')
		case c == '\'':
			i++
			closed := false
			for i < len(sql) {
				if sql[i] == '\'' {
					if i+1 < len(sql) && sql[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				i++
			}
			if !closed {
				return "", fmt.Errorf("SQL 含未闭合的单引号字符串")
			}
			b.WriteString(" '' ")
		case c == '"':
			i++
			closed := false
			for i < len(sql) {
				if sql[i] == '"' {
					if i+1 < len(sql) && sql[i+1] == '"' {
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				i++
			}
			if !closed {
				return "", fmt.Errorf("SQL 含未闭合的双引号标识符")
			}
			b.WriteString(" ident ")
		case c == '$':
			tag, ok := dollarQuoteTag(sql[i:])
			if !ok {
				b.WriteByte(c)
				i++
				continue
			}
			start := i + len(tag)
			endRel := strings.Index(sql[start:], tag)
			if endRel < 0 {
				return "", fmt.Errorf("SQL 含未闭合的 dollar-quoted 字符串 %s", tag)
			}
			i = start + endRel + len(tag)
			b.WriteString(" '' ")
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String(), nil
}

func dollarQuoteTag(s string) (string, bool) {
	if len(s) == 0 || s[0] != '$' {
		return "", false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c == '$' {
			return s[:i+1], true
		}
		if !(c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return "", false
		}
	}
	return "", false
}

func sqlWords(s string) []string {
	var out []string
	start := -1
	for i := 0; i <= len(s); i++ {
		isWordChar := false
		if i < len(s) {
			c := s[i]
			isWordChar = c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		}
		if isWordChar {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			out = append(out, strings.ToLower(s[start:i]))
			start = -1
		}
	}
	return out
}
