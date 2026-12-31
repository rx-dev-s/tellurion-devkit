# AGENTS — tellurion-devkit

> 本文件是本仓唯一入口。判据：一个 session 只 checkout 本仓，就知道「这里放什么、怎么改、禁止什么」。

## 1. 这是什么仓

**开发侧 AI 资产仓**：agent 技能（`skills/`）与机器可读计划（`plans/`）。

- 不是运行时服务，不参与任何业务仓的 `go build`，不持有业务数据；
- 不复制业务仓的实现、契约、测试；需要时**读**，不**抄**；
- 技能里的每条判据都必须能指回 `tellurion-docs` 的设计条文或某仓的护栏文件。

## 2. 边界

**允许**

- 新增 / 修改技能与 references；
- 新增 / 修改计划文件（`plans/<line>/<name>.yaml`）；
- 维护 `cmd/` 下的 QA/E2E 工具（`qa-ops`、`e2e-runner`、`fixture-loader`、`persona-token`、`db-observer`）与对应文档（`docs/`）；
- 记录「技能被试用后的反馈」，但只写进技能自身或计划注释，不建 run 产物目录（见 §4）。

**禁止**

- 在业务仓里新建 `skills/`、`plans/` 的副本 —— 一处定义，多处引用；
- **在本仓存放业务判据**：系统级用例统一住中枢仓 `tellurion:docs/test-plans/v3.yaml`，
  跨仓用例用 `cross_repo:` 标注；未来的单服务级计划才回各自仓；
  本仓只放 harness（顺序、预算、阶段门、契约、证据规格）与跨仓探针；
- 往业务仓塞诊断用例（探针住本仓 `probes/`，目标仓只读）；
- `probes/` 里 import 被测仓的业务包（core 的 module path 是单段 `tellurion`，require 不了）；
  形状判据用 go/parser，行为判据只依赖 `tellurion-contracts` 这类纯形状包；
- 把执行产物（日志、JUnit、覆盖率、临时库 DSN）提交进本仓；
- 复制业务仓代码作为「示例实现」；引用一律写 `repo:path:line`；
- 修改 `tellurion-docs` 的设计正文来让计划自洽 —— 计划迁就设计，不是反过来；
- 自动推送远端。本仓默认只本地提交（是否 push 由人决定）。

## 2.1 探针口径

- 目标仓由 `V3_TARGET_REPO` 指定，缺省 `../../tellurion`（相对 `probes/`）；
- 目标仓不存在 → `t.Skip`，在 runner 三态里记 `inconclusive`，**不得当通过**；
- 每条探针的失败信息必须写明 V3A 缺口编号与「需要改什么」，否则它只是一条会红的噪声；
- 探针的尖锐度用「对 HEAD 快照跑一遍应为红」自证（`git archive <sha> -o ...` 到 `%TEMP%`，
  **不要在共享工作树里改坏**）。

## 3. 提交纪律

沿用各业务仓同一套（见 `tellurion:AGENTS.md` §8）：

- 一个改动一个 commit；message 用 `<type>(<scope>): <subject>`；
- 只 `git add <path>…` 或 `git commit -o -- <paths>`，**禁止 `git add -A/.`**；
- 提交前跑：`git status --short` 与 `git diff --cached --name-only` 逐行确认。

## 4. 执行产物放哪

技能执行时**不往本仓写**。一次执行的工作目录是隔离环境：

- 代码改动：`git worktree add ../wt-<label> <base-sha>`（业务仓内，用完即删）；
- 证据：`%TEMP%/v3runs/<run_id>/`（本机临时目录），报告摘要随人审单提交到对应业务仓或
  `tellurion-docs:docs/reviews/`，不落在本仓。

因此 `.gitignore` 里对 `runs/`、`*.patch`、`*.log` 的忽略只是**兜底**，不是允许写。

## 5. 技能怎么被加载

**顶层（一条口令跑完）**：用户说「按照这个计划执行测试」→ 读 `START-HERE.md` →
`skills/v3-test-orchestrator/SKILL.md` → 按 `plans/v3/manifest.yaml` 的 `run.order`
逐阶段读 `<repo>/docs/test-plans/v3.yaml` 并派 `general-purpose` subagent
（prompt = `skills/v3-test-orchestrator/references/dispatch-contract.md` + 该阶段用例摘录）。

**单阶段**：读 `skills/v3-test-plan-runner/SKILL.md`（一屏可读，含拒绝条件），
只在它明确要求时展开 `references/*.md`。

两条共同点：`§2 输入契约` 缺项时**停并提问**，不得自行假设 DSN、预算或权限。

## 6. 当前内容

| 资产 | 用途 | 状态 |
|---|---|---|
| `START-HERE.md` | 一句话入口（触发词 + 三步 + 五条硬规则） | 已落 |
| `skills/v3-test-orchestrator` | 阶段编排：派工、验收、总报告 | 已落，未实跑 |
| `skills/v3-test-plan-runner` | 单阶段执行，出三态结论与证据 | 骨架完成，未实跑 |
| `skills/v3-workflow-e2e-conformance` | **活栈黑盒工作流 E2E**：浏览器 + 带 token HTTP，判「符合/部分/缺失/不可判」，产出相符性矩阵 + ODR | 已落，已实跑（一次 QA 全链路，产出 ODR-079） |
| `skills/qa-env-map` | **QA 环境读图 + 只读 MCP 接线**：四层归属、不变量、禁止项、四个只读 MCP 与 SSH 隧道 | 已落（ADR-054；2026-12-31 实况修订：观测栈已在 K3s `observability` 运行且健康，会话侧 MCP 仍需按手册接线并过自检；`qa-ops` 已在宿主 `127.0.0.1:8199` 运行但为 nohup 裸进程、无 systemd 托管） |
| `skills/docs-governance` | **长效文档治理**：权威分层、归档 / ADR 生命周期、处置表与 coding agent 上下文治理（含 `references/governance-playbook.md`） | 已落 |
| `skills/clean-code-go` | **Go 代码清理**：gofmt/vet/staticcheck/deadcode/gocyclo/ineffassign + 测试基线，按风险×收益排序，一次只改一个坏味道、保持行为不变，收尾出可回滚报告 | 已落（原样引入，未在本仓实跑） |
| `cmd/qa-ops` | **QA 写面白名单网关**：8 动词、命名空间/TTL/副本/镜像策略、审计 fail-closed（`ops.audit`）、失败回退、绑回环 | 已落，单测 18 条 + 4 条破坏验证通过（restart_pods 命令形状、rollout 超时、gitops_revert 分支/revert/PR、审计 fail-closed）；2026-12-31 查生产 ops.audit 已见部分动词真集群实跑 ok 记录（未逐项重跑，详见 `skills/qa-env-map/references/qa-ops-gateway.md` §7）；silence_alert 当前未配 Alertmanager URL 不可用 |
| `cmd/e2e-runner` | **活栈 E2E 诚实性闸门**：`E2E_REQUIRE_STACK=1` 缺栈/缺 token 非零、零用例/全 skip FAIL、`E2E_FORCE_SKIP` 不得把 required stack 变 pass、服务端 commit/镜像 digest/revision 对齐 `base_sha` 否则非零 | 已落，21 条自测（含二进制退出码破坏验证）通过；**未连真栈实跑** |
| `cmd/fixture-loader` | **V3 E2E §10 夹具装填**：声明式 JSON 场景 → market/账户持仓/RebalanceDecision/WFA/晋级/三态；apply/cleanup/dry-run + 每表实际行数 + 隔离库硬校验 | 已落，单测通过（含拒绝共享 `tellurion-next` 负控）；**未连隔离栈实跑** |
| `cmd/persona-token` | **V3 E2E §10 角色 JWT**：core viewer/trader/admin/service、orchestration reviewer/approver/human_reviewer；密钥只读环境；claims 摘要 + 0600 token 文件；agent 禁 admin/reviewer/approver | 已落，单测通过；**未连真栈实跑** |
| `cmd/db-observer` | **V3 E2E §10 只读观察**：白名单模板覆盖 `reference_runs`/`run_provenance`/`explore_runs`/research attempt 明细等 + SELECT-only 守卫 + 隔离库硬校验 + JSON/行数 | 已落，单测通过（含拒绝非隔离目标负控）；**未连隔离栈实跑** |
| `docs/v3-e2e-test-interfaces.md` | 三个 V3 E2E §10 工具的用法/schema/退出码/环境变量与可复制命令串；写明写 `market.*` 不构成数据归属证据 | 已落 |
| `plans/v3/manifest.yaml` | 顺序 / 预算 / 阶段门 / 来源 sha256 / not_planned | 已落 |
| `probes/` | V3A-03 / V3A-10 / V3A-14（表达层）三条缺口探针 | 已跑，F→P 成立 |
| `tellurion:docs/test-plans/v3.yaml` | 系统级计划中枢（56 条用例，覆盖 G0–G11 全 12 阶段） | 已落并提交；身份由 `plans/v3/manifest.yaml` 的 `sources[].sha256` 绑定 |
