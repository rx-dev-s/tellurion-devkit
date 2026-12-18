# V3 E2E §10 测试接口一期

本文件是 `cmd/fixture-loader`、`cmd/persona-token`、`cmd/db-observer` 的用法与边界说明。
一期只交付**前三个工具**；`UI route inventory` 与 `cmd/e2e-runner` 的 `--case/--expect-commit`
接线留二期，跨仓计划 `tellurion:docs/test-plans/v3-e2e.yaml` 不改（由后续接入任务改）。

> **沙箱实跑声明（必须如实看）**：本仓沙箱内**没有隔离栈 / 隔离 PostgreSQL**。一期工具已通过
> 单测（含拒绝非隔离目标的负控、事务回滚、行数统计、JWT 权限/签名/0600、只读 SQL 守卫），
> **未对真实隔离库实跑 apply / cleanup / db-observer 查询**。下面的命令串是给持有隔离栈的
> 环境直接复制执行的；在没有隔离栈的环境里不得把单测通过写成「已实跑」。

## 0. 共同硬边界

- 三个工具都**只接受一次性隔离库** DSN，校验发生在建立任何连接之前；失败一律非零退出。
- 允许的库名白名单（小写字母/数字/下划线，2..40 字符）：
  - `env_<name>`：qa-ops 创建的临时 QA 环境库；
  - `tellurion_test_<name>`：本地/CI 一次性测试库；
  - `tellurion_e2e_<name>`：专用 E2E 隔离库。
- 拒绝：共享 `tellurion-next`（库名 `tellurion` / `tellurion-next` / `tellurion_next`，
  host 含 `tellurion-next` / `tellurion_next`，或 DSN 带 `project=tellurion-next`），
  以及 `postgres` / `template0` / `template1` 和任何不在白名单里的库名。
- 退出码统一：`0=成功`，`1=校验/执行/连接失败`（含隔离库拒绝、只读拒绝、写库失败），
  `2=用法/参数错误`（缺 flag、未知模板、`--template` 与 `--sql` 互斥等）。
- 所有工具都不打印 DSN 密码、JWT secret 或原始 token；输出里的目标连接串一律脱敏。
- **写 `market.*` 仅作测试装填，不构成数据归属证据。** 数据面 `market` schema 的唯一 writer
  是 `tellurion-data`；fixture-loader 写它只是为了给隔离栈造可复现的测试输入，不能用来
  论证某条数据由谁生产/拥有，也不能把这种写入带进任何业务仓或共享库。

## 1. fixture-loader

### 1.1 用法

```bash
go run ./cmd/fixture-loader apply   --file <scenario.json> --dsn "$FIXTURE_DATABASE_DSN" [--dry-run] [--json]
go run ./cmd/fixture-loader cleanup --file <scenario.json> --dsn "$FIXTURE_DATABASE_DSN" [--dry-run] [--json]
```

- 也支持 `--action apply|cleanup` 与子命令写法二选一；子命令在前。
- `--dry-run`：只构建并输出语句计划与每表**计划行数**，不连接数据库（但 DSN 仍会做隔离校验）。
- 真正执行时：所有语句在**单个事务**里执行；任一语句失败即回滚并非零退出。
- 输出（文本或 `--json`）：每表 `inserted` / `deleted` 实际行数（由 PostgreSQL `RowsAffected`
  累加；dry-run 下是计划行数），以及 `exports`（`DECISION_ID` / `CLIENT_ORDER_ID` / `SYMBOL` /
  `RUN_ID` / `ABSENT_RUN_ID` / `NOT_EVALUATED_RUN_ID` / `UNAVAILABLE_RUN_ID` 等，供后续请求与断言复用）。
- 环境变量：`FIXTURE_DATABASE_DSN`（`--dsn` 缺省值；也可显式传 `--dsn`）。
- 幂等策略：参考/装填类行用 `ON CONFLICT DO NOTHING`，可更新的行情/持仓行（日线、指数日线、
  板块映射、`paper_equity`）用 `ON CONFLICT DO UPDATE`；`cleanup` 按场景文件声明的键精确删除，
  不删无关行。

### 1.2 场景文件 schema（JSON，`schema_version: 1`）

根对象**拒绝未知字段**（拼写错会直接报错）。完整可运行样例见
`cmd/fixture-loader/testdata/round-a.json`。

```jsonc
{
  "schema_version": 1,
  "scenario": "round-a-j2",          // 必填：场景名
  "scope": "v3e2e_rounda",           // 可省：3..40 位小写字母/数字/下划线；缺省 v3e2e_<scenario>
  "anchor": "2026-12-17",            // 可省：缺省时间戳/缺省 PIT 的参考日
  "market": {
    "calendar": [                    // 显式交易日
      {"trade_date": "2026-12-21", "exchange": "SSE", "is_trading_day": true}
    ],
    "calendar_range": {              // 或按区间生成（默认跳过周末）
      "from": "2026-12-14", "to": "2026-12-18",
      "exchange": "SSE", "include_weekends": false
    },
    "stocks": [{
      "symbol": "600000.SH", "name": "浦发银行", "exchange": "SSE",
      "industry": "银行", "market_cap": 290000000000,
      "list_date": "1999-11-10", "delist_date": "", "status": "active"
    }],
    "sector_map": [{
      "symbol": "600000.SH", "sector_code": "BK0475", "sector_name": "银行",
      "visible_at": "2026-07-20T00:00:00+08:00"   // PIT 必填
    }],
    "daily_bars": [{
      "symbol": "600000.SH", "trade_date": "2026-12-17",
      "open": 10.0, "high": 10.5, "low": 9.8, "close": 10.2,
      "volume": 65743697, "turnover": 670465709.4, "trade_days": 110,
      "visible_at": "2026-12-17T15:00:00+08:00"   // 可省：缺省 trade_date 15:00+08:00
    }],
    "index_daily": [{
      "code": "000300.SH", "trade_date": "2026-12-17",
      "open": 4000, "high": 4050, "low": 3980, "close": 4020,
      "pre_close": 3990, "change": 30, "pct_chg": 0.75,
      "volume": 123456, "turnover": 123456789,
      "source": "v3e2e-fixture",
      "as_of": "2026-12-17T15:00:00+08:00"        // PIT 必填
    }]
  },
  "accounts": [{                     // 账户与持仓（quant.paper_equity + positions 信封）
    "paper_id": "v3e2e_rounda_paper", "account_id": "v3e2e_rounda_acct",
    "equity": 100000000, "positions": {"600000.SH": 350000},
    "peak_equity": 100000000, "initial_equity": 100000000, "last_gap_days": 0,
    "last_day": "2026-12-17", "updated_at": "2026-12-17T15:00:00+08:00"
  }],
  "turnover_budget_days": [{
    "account_id": "v3e2e_rounda_acct", "trade_date": "2026-12-17",
    "equity": 100000000, "daily_fraction": 0.2, "opened_by": "fixture-loader"
  }],
  "rebalance_decisions": [{          // 真实 RebalanceDecision 形状 → quant.decision_ledger
    "decision_id": "0123456789abcdef0123456789abcdef", // 可省：按 scope 确定性派生
    "run_id": "v3e2e_rounda_run_decision",
    "definition_hash": "<64 hex>", "policy_hash": "<64 hex>",
    "dataset_snapshot_hash": "<64 hex>", "info_set_hash": "<64 hex>",
    "factor_set_hash": "<64 hex 可选>", "content_hash": "<64 hex 可选>",
    "as_of": "2026-12-17T07:00:00Z",                 // 必须 RFC3339 UTC（Z）
    "from_portfolio_hash": "<64 hex>", "target_portfolio_hash": "<64 hex>",
    "orders": [{"symbol": "600000.SH", "side": "buy", "delta_weight": 0.1, "to_weight": 0.1}],
    "reasons": [{"symbol": "600000.SH", "reason": "open"}],
    "rejected": [],
    "est_cost": 0.001, "est_turnover": 0.1,
    "failure_reason": "",           // 非空时 orders 必须为空
    "hypothesis": "fixture rebalance decision",
    "state": "proposed",            // proposed/approved/executed/rejected/abandoned
    "client_order_id": "v3e2e_rounda_order_001"      // 仅导出，不落库
  }],
  "wfa_reports": [{                  // run.walk_forward_reports
    "wf_id": "v3e2e_rounda_wf",
    "request_json": {"strategy": "momentum"},
    "window_config": {"train_days": 60, "test_days": 20},
    "status": "completed", "total": 2, "completed": 2, "invalid": 0, "failed_windows": 0,
    "summary_json": {"leakage_control": {"oos_status": "locked", "oos_valid": true}}
  }],
  "wfa_parents": [{                  // run.parent_jobs（含 test_window_lock / oos_status / oos_valid）
    "parent_job_id": "v3e2e_rounda_wfa_parent", "kind": "walkforward",
    "plan_canonical": "{\"kind\":\"walkforward\"}", // plan_hash 可省：自动 sha256
    "status": "completed", "total": 2, "completed": 2,
    "test_window_lock": {"locked": true},
    "oos_status": "locked",          // locked 时必须给 test_window_lock
    "oos_valid": true,               // 要求 oos_status=locked
    "report_ref": "fixture://wfa/v3e2e_rounda_wf", "report_hash": "<64 hex>"
  }],
  "promotion_transitions": [{        // run.strategy_promotions（只追加账本）
    "definition_hash": "<64 hex>", "from_stage": "draft", "to_stage": "research_ready",
    "actor": "e2e_reviewer", "reason": "fixture promotion",
    "decided_at": "2026-12-17T07:00:00Z"
  }],
  "promotion_reviews": [{            // run.promotion_reviews
    "chain": "investment", "definition_hash": "<64 hex>",
    "reviewer": "e2e_reviewer", "role": "reviewer", "decision": "approved",
    "report_ref": "fixture://review/1", "report_hash": "<64 hex>",
    "decided_at": "2026-12-17T07:00:00Z"
  }],
  "tri_state": {
    "absent": [{"run_id": "v3e2e_rounda_absent_run"}],
    "not_evaluated": [{"run_id": "v3e2e_rounda_not_evaluated_run"}],
    "unavailable": [{
      "run_id": "v3e2e_rounda_unavailable_run",
      "kind": "shadow_comparison",
      "payload_json": {"fixture_state": "unavailable"}
    }]
  }
}
```

表映射与三态口径：

| 场景段 | 实际表 | 说明 |
|---|---|---|
| `market.calendar` / `calendar_range` | `market.trading_calendar` | 日历区间默认按工作日生成；`cleanup` 按生成日期逐条删 |
| `market.stocks` | `market.stocks` | 含 `status`（active/suspended/st/delisted）与 `delist_date` |
| `market.sector_map` | `market.stock_sector_map` | 必填 PIT `visible_at` |
| `market.daily_bars` | `market.ohlcv_daily_qfq` | 含 PIT `visible_at`；缺省当日 15:00+08:00 |
| `market.index_daily` | `market.index_daily` | 含 PIT `as_of`（B 集锚点） |
| `accounts` | `quant.paper_equity` | core 没有独立 accounts 表；`positions` JSONB 信封承载持仓与 `peak_equity`/`last_gap_days`/`initial_equity` |
| `turnover_budget_days` | `quant.turnover_budget_days` | 账户层换手预算 |
| `rebalance_decisions` | `quant.decision_ledger` | 按 `portfolio/rebalance` 口径映射；`effective_params` 只放标量 |
| `wfa_reports` | `run.walk_forward_reports` | WFA 报告/摘要 |
| `wfa_parents` | `run.parent_jobs` | WFA 父任务；`oos_status=locked`/`oos_valid`/`test_window_lock` |
| `promotion_transitions` / `promotion_reviews` | `run.strategy_promotions` / `run.promotion_reviews` | 晋级账本夹具 |
| `tri_state.absent` | `run.run_evidence` / `run.backtest_jobs` | **删除**该 `run_id` 的证据与 job，确保读面为 absent（写 0 行，删行计入统计） |
| `tri_state.not_evaluated` | `run.backtest_jobs` | 写一条 completed job、**不写证据**（清掉该 run 旧证据），让监控/读面返回未评估/缺证据 |
| `tri_state.unavailable` | `run.run_evidence` + `run.backtest_jobs` | 写一条坐标无法满足 present 的证据行（缺省 payload 只带 `fixture_state`），读面必须报 unavailable 而不是 absent |

## 2. persona-token

### 2.1 用法

```bash
export JWT_SECRET='***'    # 只从环境读；也接受 AUTH_JWT_SECRET 作为回退
go run ./cmd/persona-token --realm core --role viewer --subject e2e_viewer --out-dir /tmp/v3tokens
go run ./cmd/persona-token --realm orchestration --role reviewer --subject e2e_reviewer --out-dir /tmp/v3tokens
go run ./cmd/persona-token --realm core --role service --subject service:devkit --out-dir /tmp/v3tokens
```

- 角色闭集：
  - `core`：`viewer` / `trader` / `admin` / `service`；
  - `orchestration`：`reviewer` / `approver` / `human_reviewer`。
  - `--realm` 可省：按角色自动推断（`service` 归 core）；显式指定时角色必须在对应闭集内。
- 密钥只从环境读（`JWT_SECRET`，回退 `AUTH_JWT_SECRET`），没有 `--secret` flag，不落盘、不打印。
- 输出：stdout 为 claims 摘要 JSON（`realm` / `persona` / `claims` / `issued_at` / `expires_at` /
  `token_file` / `token_sha256` / `token_redacted:"<redacted>"`）；原始 token **只**写入
  `<out-dir>/<realm>_<role>_<subject>.token`，文件权限强制 `0600`（已存在也会收紧），目录 `0700`。
- claims 形状对齐 core/kit JWT：`username`、`role`、`kind:"access"`、`sub`、`iss`（缺省
  `tellurion`，可由 `PERSONA_TOKEN_ISSUER` 覆盖）、`iat`、`exp`。
  - 非 `service` 角色的 `sub` 必须是数字（core/kit 中间件要求 int64）；可用 `--subject-id` 指定，
    否则由 subject 确定性派生。
  - `service` 角色的 `sub` 是非数字主体（缺省 `service:devkit`）。
- **内置断言**：当 persona 为 agent（`--persona agent` / `PERSONA_TOKEN_PERSONA=agent`，或
  subject 以 `agent:` / `agent_` 开头）时，不得获得 `admin` / `reviewer` / `approver`
  （以及审批向的 `human_reviewer`）；命中即在读密钥/写文件之前非零退出，不产生 token 文件。
  agent 仍可签 `viewer` / `trader`。

### 2.2 环境变量与退出码

| 环境变量 | 说明 |
|---|---|
| `JWT_SECRET` | 签发密钥；优先读取。未设置时回退 `AUTH_JWT_SECRET` |
| `AUTH_JWT_SECRET` | 回退密钥 |
| `PERSONA_TOKEN_OUT_DIR` | `--out-dir` 缺省值 |
| `PERSONA_TOKEN_PERSONA` | `--persona` 缺省值（缺省 `human`） |
| `PERSONA_TOKEN_TTL` | `--ttl` 缺省值（缺省 `1h`，上限 `24h`） |
| `PERSONA_TOKEN_ISSUER` | `iss` 缺省值（缺省 `tellurion`） |

退出码：`0=已签发`；`1=角色被拒 / agent 断言命中 / 缺密钥 / 签发或落盘失败`；
`2=参数错误（缺 --role、缺 --out-dir、非法 --ttl 等）`。

## 3. db-observer

### 3.1 用法

```bash
go run ./cmd/db-observer --list-templates              # 不需要 DSN
go run ./cmd/db-observer --template reference_runs --run-id <run_id>
go run ./cmd/db-observer --template run_provenance --run-id <run_id>
go run ./cmd/db-observer --template explore_runs --run-id <run_id>
go run ./cmd/db-observer --template research_attempts --protocol-hash <64hex> --trial-id <trial>
go run ./cmd/db-observer --template decision_ledger --run-id <run_id>
go run ./cmd/db-observer --template run_evidence --run-id <run_id>
go run ./cmd/db-observer --template promotion_transitions --definition-hash <64hex>
go run ./cmd/db-observer --template promotion_reviews --definition-hash <64hex>
go run ./cmd/db-observer --sql 'SELECT count(*) FROM run.research_trials'
```

- 白名单 SQL 模板（至少覆盖需求四张）：`reference_runs`（`quant.reference_runs`）、
  `run_provenance`（`quant.run_provenance`）、`explore_runs`（`ai.explore_runs`）、
  `research_attempts`（`run.research_trials` 明细）；另附 `decision_ledger`、
  `run_evidence`、`promotion_transitions`、`promotion_reviews` 方便断言夹具落库。
- `--sql` 只接受**单条** `SELECT` / `WITH ... SELECT`；拒绝任何写语句/DDL/事务控制/`SELECT INTO`/
  `FOR UPDATE`/`FOR SHARE`/`COPY`/`CALL`/`DO`/`SET`/序列写入/文件与后端终止函数等（字符串/注释里的
  词不误伤；多语句直接拒绝）。执行侧另做两道兜底：连接后 `SET default_transaction_read_only = on`，
  并在 `READ ONLY` 事务中查询且最终回滚。
- 输出 JSON：`{"ok":true,"template":"...","custom_sql":false,"target":"postgres://u@h:p/db",
  "sql":"...","columns":[...],"rows":[...],"row_count":N}`，空结果输出 `rows: []` 与 `row_count: 0`。
- 目标 DSN 同样走隔离库硬校验（同 §0）；拒绝时不连接数据库。
- 环境变量：`DB_OBSERVER_DSN`，缺省回退 `FIXTURE_DATABASE_DSN`；`--dsn` 覆盖两者。
- 退出码：`0=查询成功或列表成功`；`1=隔离库拒绝 / SQL 只读拒绝 / 连接或查询失败`；
  `2=参数错误（未知模板、--template 与 --sql 同用、--limit 超出 1..1000、缺 DSN）`。

## 4. 一串可复制命令：fixture apply → 发请求 → db-observer 断言

以下命令在**有隔离栈**的环境里执行；把 `CORE_BASE_URL` 指到隔离栈入口，DSN 指向白名单内的
一次性隔离库（不要用共享 `tellurion` / `tellurion-next`）。真实用例里把第 2 步换成该用例的请求，
把第 3 步的过滤键换成该请求的 `run_id` / `protocol_hash` / `definition_hash`。

```bash
set -euo pipefail
export FIXTURE_DATABASE_DSN='postgres://postgres:<pw>@127.0.0.1:15432/tellurion_test_rounda'
export CORE_BASE_URL='http://127.0.0.1:8085'
export JWT_SECRET='<与隔离栈一致的 JWT_SECRET>'
export DB_OBSERVER_DSN="$FIXTURE_DATABASE_DSN"

# 1) 装填夹具（先 dry-run 看计划，再真写；输出每表实际写入行数与 exports）
go run ./cmd/fixture-loader apply --file cmd/fixture-loader/testdata/round-a.json --dry-run --json
go run ./cmd/fixture-loader apply --file cmd/fixture-loader/testdata/round-a.json --json | tee /tmp/v3fixture.json

# 2) 签发 persona token 并发出带鉴权的请求
go run ./cmd/persona-token --realm core --role viewer --subject e2e_viewer --out-dir /tmp/v3tokens >/tmp/v3token.json
TOKEN="$(cat /tmp/v3tokens/core_viewer_e2e_viewer.token)"
curl -fsS -H "Authorization: Bearer $TOKEN" "$CORE_BASE_URL/api/strategies" >/tmp/v3strategies.json

# 3) 只读断言：夹具确实落库，并可按真实 run/protocol 查询
go run ./cmd/db-observer --template decision_ledger --run-id v3e2e_rounda_run_decision
go run ./cmd/db-observer --template run_evidence --run-id v3e2e_rounda_unavailable_run
go run ./cmd/db-observer --template promotion_transitions \
  --definition-hash 9999999999999999999999999999999999999999999999999999999999999999
# 后续真实请求产出的 run 用这些模板取数/断言：
#   go run ./cmd/db-observer --template reference_runs --run-id "$RUN_ID"
#   go run ./cmd/db-observer --template run_provenance --run-id "$RUN_ID"
#   go run ./cmd/db-observer --template explore_runs --run-id "$RUN_ID"
#   go run ./cmd/db-observer --template research_attempts --protocol-hash "$PROTOCOL_HASH"

# 4) 清理夹具（按场景键精确删除；同样支持 --dry-run）
go run ./cmd/fixture-loader cleanup --file cmd/fixture-loader/testdata/round-a.json --dry-run --json
go run ./cmd/fixture-loader cleanup --file cmd/fixture-loader/testdata/round-a.json --json
```

本仓自测命令（不依赖隔离栈）：

```bash
gofmt -l internal/isolateddb cmd/fixture-loader cmd/persona-token cmd/db-observer
go vet ./internal/... ./cmd/...
go test ./internal/isolateddb/... ./cmd/fixture-loader/... ./cmd/persona-token/... ./cmd/db-observer/... -count=1
```

## 5. 一期未做 / 二期

- 未做：UI route inventory；`cmd/e2e-runner` 的 `--case` / `--expect-commit` 入口与真栈接线。
- 未改：`tellurion:docs/test-plans/v3-e2e.yaml`（跨仓，由后续接线任务处理）；任何业务仓代码。
- 未实跑：真实隔离栈上的 `fixture apply → curl → db-observer`（沙箱无隔离栈，见开头声明）。
- 注意：`fixture-loader` 的场景 schema 与真实表列名按当前 `tellurion` / `tellurion-orchestration` /
  `tellurion-data` / `tellurion-agent` 迁移后的列编写；若业务仓后续迁移改列，需同步改本仓
  场景字段与 SQL（本仓只读业务仓，不复制其实现）。
