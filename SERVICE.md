---
service-card: 1
repo: tellurion-devkit
kind: tooling
lifecycle: production
owner: ruoxizhnya
impact: none

requires:
  - tellurion-contracts
required-by: []
calls: []
called-by: []

truth:
  readme: README.md
  agents: AGENTS.md
  architecture: null
  api: null
  db: null
  dataflow: null
  runbook: null
  tasks: null

status: evergreen
last-verified: 2026-12-18
verified-by: 2026-12-18 复核 README / AGENTS / SERVICE / cmd（qa-ops、e2e-runner）/ probes / plans 与 go 测试；按工作区 go.mod 反向扫描确认无消费方；未写端口、版本与数量
---

# 服务卡：tellurion-devkit

> **一句话**：开发侧 AI 资产仓——给 session 用的执行技能、机器可读编排清单与跨仓缺口探针。
>
> `tooling` · `production` · `none` · `ruoxizhnya`

## 1. 这是什么

它是**唯一消费者是 agent session** 的资产仓：技能（怎么派工、怎么验收、怎么留证据）、编排清单（阶段顺序、预算、阶段门、来源哈希）与跨仓探针（把设计缺口写成会红的断言）。它不参与任何业务仓的 `go build`，不持有业务数据，也不被任何仓 require。

**它拥有**：`skills/`（执行技能与 references）、`plans/<line>/manifest.yaml`（编排清单）、`probes/`（跨仓缺口探针）、`cmd/`（`qa-ops` 写面网关、`e2e-runner` 活栈诚实性闸门、`fixture-loader` / `persona-token` / `db-observer` V3 E2E §10 测试接口）、`docs/v3-e2e-test-interfaces.md`、`START-HERE.md`（一句话入口）。
**它不拥有**：业务判据本体（系统级用例住 `tellurion:docs/test-plans/v3.yaml`，单服务级计划将来才回各仓）、任何业务实现、契约、测试与执行产物。

## 2. 它不做什么

- 不在业务仓里建 `skills/` / `plans/` 的副本——一处定义，多处引用。
- 不存放业务判据：系统级用例统一住中枢仓，跨仓用例用 `cross_repo:` 标注；本仓只放 harness。
- 不往业务仓塞诊断用例；探针住本仓，目标仓只读。
- 探针不 import 被测仓的业务包；形状判据走 `go/parser`，行为判据只依赖 `tellurion-contracts` 这类纯形状包。
- 不把执行产物（日志、覆盖率、临时库 DSN、补丁）提交进本仓；证据落本机临时目录。
- 不改 `tellurion-docs` 的设计正文来让计划自洽——计划迁就设计，不是反过来。

## 3. 与谁相连

**运行期没有边**：本仓没有常驻进程，不被任何进程加载，也不调用任何服务。

### 谁 require 它（编译期）

| 消费方 | 用法 | 它坏了会怎样 |
|---|---|---|
| 无 | — | 没有任何仓 require 本仓；坏了只影响下一次派工 session |

### 它 require 谁（编译期）

| 依赖 | 用法 | 对方坏了会怎样 |
|---|---|---|
| `tellurion-contracts` | 探针真 marshal 一次纯形状包，用来表达「负结论」 | 探针编译失败；技能与计划文件不受影响 |

> 探针**读**目标仓（默认 `../../tellurion`，由 `V3_TARGET_REPO` 指定）但不 import 它；目标仓不存在时记 `inconclusive`，**不算通过**。

## 4. 运行时身份

- **常驻进程**：无。
- **存活/就绪语义**：无端口、无探针。
- **执行入口**：`go test ./probes/`（目标仓由 `V3_TARGET_REPO` 指定）；`go run ./cmd/e2e-runner`（活栈 E2E 诚实性闸门，自测 `go test ./cmd/e2e-runner/`）；`go run ./cmd/fixture-loader|persona-token|db-observer`（V3 E2E §10 测试接口，见 `docs/v3-e2e-test-interfaces.md`）；技能由 session 按 `START-HERE.md` 加载。
- **部署真相**：不适用——本仓不部署，无 Dockerfile / compose。
- **端口**：不适用。

## 5. 数据与契约归属

| 维度 | 归属 | 真相源 |
|---|---|---|
| DB schema | 不拥有表、不迁移；`fixture-loader` / `db-observer` 仅连**一次性隔离库**做测试装填与只读查询（拒绝共享 `tellurion-next`，写 `market.*` 不构成数据归属证据） | 业务仓 schema 迁移（`tellurion` / `tellurion-data` / `tellurion-orchestration` / `tellurion-agent`） |
| 跨仓 DTO / 契约 | 只**消费** `tellurion-contracts` 的纯形状包；不定义任何跨仓形状 | contracts `docs/API.md` |
| 对外 HTTP | 无 | — |

## 6. 坏了怎么办

- **影响面**：`none`——没有运行时、没有消费方的编译依赖；坏了只让下一次测试派工 session 拿不到技能、清单或探针。
- **先确认（按顺序）**：
  1. 探针是否因目标仓缺失记 `inconclusive`——那不算通过，先确认 `V3_TARGET_REPO` 指向的仓在不在。
  2. 编排清单登记的来源哈希是否仍与中枢仓计划一致；不一致说明判据已漂移，先改中枢仓那份计划，再在同一提交里回改清单。
  3. 技能里的每条判据是否仍能指回 `tellurion-docs` 的设计条文或某仓护栏；指不回去的判据只是噪声。
- **升级路径**：`owner` → 跨仓争议 → core `docs/TASKS.md`
- **runbook**：无（本仓不起停）；执行产物与隔离纪律见 `AGENTS.md` §4。

## 7. 5 分钟后去哪

| 我想…… | 读这个 |
|---|---|
| 一句话启动整轮测试 | `START-HERE.md` |
| 知道本仓放什么、禁止什么 | `AGENTS.md` |
| 知道技能怎么派工、怎么验收 | `skills/v3-test-orchestrator/SKILL.md`、`skills/v3-test-plan-runner/SKILL.md` |
| 验证活栈工作流是否与 V3/V2/V1 设计相符（出 ODR） | `skills/v3-workflow-e2e-conformance/SKILL.md` |
| 知道阶段顺序、预算与阶段门 | `plans/v3/manifest.yaml` |
| 知道探针断言了哪些缺口 | `probes/` |
| 知道系统级用例本体在哪 | `tellurion:docs/test-plans/v3.yaml` |
