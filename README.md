# tellurion-devkit

> 5 分钟了解本服务：[SERVICE.md](SERVICE.md)

开发侧 AI 资产仓：**skills**（给 session 用的可执行作业指导）与 **plans**（机器可读的任务/测试计划）。

它不是第 13 个运行时服务，也不参与任何 `go build`。唯一消费者是「被派去干活的 agent session」。

## 为什么单独开一个仓

1. 技能与计划要跨 12 个代码仓复用，放进任何一个业务仓都会变成「那个仓的私产」；
2. 技能要求「判据所有权」：写实现的人不得同时宣布测试有效。技能和判据放在实现仓之外，
   换仓、换人时不会被顺手改松；
3. 它天然是**只读使用、集中演进**的资产，与业务仓的「热路径不出进程」互不干扰。

## 目录

```text
tellurion-devkit/
├── START-HERE.md                 # 一句话入口：说「按照这个计划执行测试」从这里开始
├── AGENTS.md                     # 本仓边界与纪律（agent 先读这个）
├── go.mod                        # 只依赖 tellurion-contracts（纯形状包）
├── probes/                       # 可执行的缺口探针（ci=diagnostic）
├── skills/
│   ├── v3-test-orchestrator/     # 顶层编排：按阶段派工、验收、汇总
│   │   └── SKILL.md
│   ├── v3-test-plan-runner/      # 单阶段执行技能（代码/计划驱动）
│   │   ├── SKILL.md              # 判据、循环、禁区、失败分类
│   │   └── references/           # 按需展开的细则
│   │       ├── plan-schema.md
│   │       ├── evidence-spec.md
│   │       ├── mutation-playbook.md
│   │       ├── report-template.md
│   │       ├── anti-patterns.md
│   │       └── env-matrix.md
│   ├── v3-workflow-e2e-conformance/   # 活栈黑盒工作流 E2E（浏览器+HTTP，出 ODR）
│   │   ├── SKILL.md
│   │   └── references/
│   │       ├── workflow-matrix.md      # P0–P10 ↔ 设计 ↔ 判定模板
│   │       ├── playwright-recipes.md   # 登录/回测/纸交易/探索定位器与踩坑
│   │       ├── rate-limit-playbook.md  # 限流测量与请求预算
│   │       └── evidence-spec.md        # 目录/JSON/截图/脱敏
│   ├── qa-env-map/                     # QA 环境四层归属 + 只读 MCP 接线（ADR-054）
│   │   ├── SKILL.md
│   │   └── references/
│   │       ├── mcp-wiring.md           # Grafana/K8s/ArgoCD/Traefik/GitHub 与 SSH 隧道
│   │       └── qa-ops-gateway.md       # 写面网关：8 动词 / 请求形状 / 环境变量 / 拒绝码
│   ├── docs-governance/                # 长效文档治理：权威分层 / ADR 生命周期 / 上下文治理
│   │   ├── SKILL.md
│   │   └── references/
│   │       └── governance-playbook.md  # 决策树 / 处置矩阵 / 迁移模板 / 研究依据
│   └── clean-code-go/                  # Go 代码清理：先建工具与测试基线，再按风险×收益排序
│       ├── SKILL.md
│       └── references/
│           ├── baseline-and-equivalence.md   # 基线取数 / 可静态证明等价 / diff 自审 / 跳过登记
│           ├── go-smells.md                  # 可判定的坏味道清单（判据 / before-after）
│           ├── refactor-playbook.md          # 小步手法与「行为不变」的证明方式
│           └── checklist.md                  # 开工前 / 每次提交 / 收尾验收清单
├── cmd/
│   ├── e2e-runner/                     # 活栈 E2E 诚实性闸门（三态退出码 + 自测/破坏验证）
│   ├── qa-ops/                         # QA 写面白名单网关（策略 + 审计 fail-closed + 回退）
│   ├── fixture-loader/                 # V3 E2E §10 夹具装填（隔离库、apply/cleanup/dry-run）
│   ├── persona-token/                  # V3 E2E §10 角色 JWT 签发（0600 文件、agent 断言）
│   └── db-observer/                    # V3 E2E §10 只读白名单查询（JSON + 行数）
├── docs/
│   └── v3-e2e-test-interfaces.md       # 上述三个工具的用法/schema/退出码/环境变量/命令串
└── plans/
    └── v3/
        └── manifest.yaml         # 编排清单（顺序/预算/阶段门/来源与 sha256）
```

> **判据不在这里**：系统级用例统一住中枢仓 `tellurion:docs/test-plans/v3.yaml`（跨仓用例用
> `cross_repo:` 标注）；未来单服务级计划才回各自仓。本仓只放 harness。

## 探针（`probes/`）

```bash
go test ./probes/ -v                                   # 默认目标：../../tellurion
V3_TARGET_REPO=/path/to/tellurion go test ./probes/ -v  # 指定目标仓
```

- 不 import 被测仓（core 的 module path 是单段 `tellurion`，无法被 require）；
  形状判据走 go/parser 静态断言，只有 `tellurion-contracts` 这类可 require 的纯形状包才真跑。
- 目标仓不存在 → `Skip`（在 runner 的三态里记 `inconclusive`，**不算 pass**）。
- 断言的判据都指回 V3A 编号，失败信息里直接写「需要改什么」。

## 怎么用

**一句话启动（推荐）**

```text
按照这个计划执行测试
```

新 session 收到这句 → 读 [START-HERE.md](START-HERE.md) → 按 `plans/v3/manifest.yaml`
的 `run.order` 逐阶段派工（用例从各仓 `docs/test-plans/v3.yaml` 读）→ 自己验收 → 出总报告。
人不需要在阶段之间做任何协调；只有 preflight 失败或基线阶段红时它才会停下来问。

**手动控制（单阶段）**

```text
给 session：加载 skills/v3-test-plan-runner/SKILL.md
给输入：    <repo>/docs/test-plans/v3.yaml 的一个 phase（如 G3）+ 环境声明 + 预算
要输出：    三态结论 + 逐用例证据 + 破坏验证记录 + 未做项 + 人审问题
```

人会看的是 `report.md` 的十问，不是「测试全绿」。

**活栈工作流 E2E（与上面互补，不是替代）**

```text
给 session：加载 skills/v3-workflow-e2e-conformance/SKILL.md
给输入：    活栈 base_url + 真实凭据（运行期给）+ 判据基准（V3 白皮书最高）+ 工作流范围
要输出：    相符性矩阵（符合/部分/缺失/不可判）+ ODR（tellurion-docs:docs/archive/odr/）+ 按仓 follow-ups
```

上面两个技能是**代码/计划驱动**的 Go 测试（门禁 pass/fail）；本技能是**活栈黑盒**（用户走不走得通 + 与设计相不相符），
两者共用同一套设计判据、但回答不同问题。分工详见该 SKILL.md §0。

**活栈 E2E 诚实性闸门（`cmd/e2e-runner`）**

```bash
E2E_REQUIRE_STACK=1 E2E_EXPECT_COMMIT=<base_sha> E2E_BASE_URL=http://127.0.0.1:8085 \
  E2E_SERVICE_TOKEN=<token> E2E_EXPECT_IMAGE_DIGEST=<sha256:...> \
  go run ./cmd/e2e-runner --workdir <worktree> --test-cmd 'go test ./e2e/... -count=1 -json'
go test ./cmd/e2e-runner/ -count=1   # 自测 + 破坏验证（缺栈/缺 token/零用例/force-skip/commit 不一致）
```

退出码 `0=PASS`、`1=FAIL`、`2=INCONCLUSIVE`：要求栈时缺栈 / 缺 token 非零；零用例或全 skip
一律 FAIL；`E2E_FORCE_SKIP` 不得把 required stack 变成 pass；服务端 build commit / 镜像
digest / revision 与 `base_sha` 不一致即非零。

**V3 E2E §10 测试接口一期（`cmd/fixture-loader` / `cmd/persona-token` / `cmd/db-observer`）**

```bash
# 只接受一次性隔离库（env_* / tellurion_test_* / tellurion_e2e_*，拒绝共享 tellurion-next）
go run ./cmd/fixture-loader apply --file cmd/fixture-loader/testdata/round-a.json --dsn "$FIXTURE_DATABASE_DSN"
go run ./cmd/persona-token --realm core --role viewer --subject e2e_viewer --out-dir /tmp/v3tokens
go run ./cmd/db-observer --template reference_runs --run-id <run_id>
```

完整 schema、退出码、环境变量与「fixture apply → 发请求 → db-observer 断言」可复制命令串见
[docs/v3-e2e-test-interfaces.md](docs/v3-e2e-test-interfaces.md)。写 `market.*` 仅作测试装填，
不构成数据归属证据；沙箱无隔离栈时**未实跑真库**（单测覆盖 + 负控已落）。

## 与设计文档的关系

- 计划来源：[`tellurion-docs:docs/design/v3-0-test-plan.md`](../tellurion-docs/docs/design/v3-0-test-plan.md)
- 判据基准：V3 白皮书 / Vision 承接 / 目标架构 owner 矩阵 / 2026-12-08 实现 vs 设计审计（V3A-01~14）
- 本仓**不复述**上述正文，只把「怎么执行、怎么拒绝、怎么留下证据」写成可操作的文件。

## 状态

| 项 | 状态 |
|---|---|
| 技能骨架 + 6 份 references | 已落 |
| `plans/v3/manifest.yaml` | 编排清单（顺序/预算/阶段门/来源 sha256） | 已落 |
| `probes/` 三条缺口探针（V3A-03 / V3A-10 / V3A-14 表达层） | 已跑：HEAD `f586d9f` 快照上 2 红 1 绿；当前工作树 3 绿（F→P 成立） |
| `skills/qa-env-map` | 已落：QA 四层归属 / 不变量 / 禁止项 / 只读 MCP 接线（ADR-054）；观测栈未部署，Grafana 面待栈落地 |
| `skills/clean-code-go` | 已落：v2 包（`SKILL.md` + 4 份 references），未在本仓实跑 |
| `cmd/qa-ops` | 已落：8 动词白名单写网关 + 策略校验 + 审计 fail-closed + 失败回退；单测 18 条 + 4 条破坏验证通过，**未连真集群实跑** |
| `cmd/e2e-runner` | 已落：活栈 E2E 诚实性闸门 + 21 条自测/破坏验证（缺栈 / 缺 token / 零用例 / 全 skip / force-skip / commit·digest 不一致均非零）；**未连真栈实跑** |
| `cmd/fixture-loader` | 已落：声明式 JSON 场景（market/账户持仓/RebalanceDecision/WFA/晋级/三态）+ apply/cleanup/dry-run + 隔离库硬校验；单测含拒绝共享 `tellurion-next` 负控；**未连隔离栈实跑** |
| `cmd/persona-token` | 已落：core/orchestration 角色 JWT + claims 摘要 + 0600 文件 + agent 禁 admin/reviewer/approver 断言；**未连真栈实跑** |
| `cmd/db-observer` | 已落：只读白名单模板（reference_runs/run_provenance/explore_runs/research_attempts 等）+ SELECT-only 守卫 + 隔离库硬校验；单测含拒绝非隔离目标负控；**未连隔离栈实跑** |
| 判据迁入功能仓 | 已落并提交 `tellurion:docs/test-plans/v3.yaml`（56 条用例 / G0–G11）；manifest 绑定 sha256 |
| 首轮执行（hermetic 腿，G0/G1/G3/G5 全量） | 未开始 |
| `temp-db` / `isolated-stack` 腿 | 未开始 |
| 度量与历史缺陷回放集 | 未开始 |
