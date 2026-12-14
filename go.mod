module tellurion-devkit

go 1.26.11

// probes 只依赖纯形状包（「负结论可表达」探针要真的 marshal 一次）；
// cmd/qa-ops 另需 pgx（审计账本 ops.audit 与临时环境一库一 database 都直连 QA PG）。
// contracts 版本与 core 的 pin 保持一致：契约漂移要先在 core 立项，不在本仓私自升。
require (
	github.com/jackc/pgx/v5 v5.11.0
	github.com/ruoxizhnya/tellurion-contracts v0.32.0
)

require github.com/jackc/pgx/v5 v5.11.0

require (
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.2 // indirect
	golang.org/x/sync v0.17.0 // indirect
	golang.org/x/text v0.29.0 // indirect
)
