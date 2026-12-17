---
name: v3-test-plan-runner
version: 0.1.0
last_verified: 2026-12-09
when_to_use: >
  当任务要求「执行 V3 测试计划」「跑某个 G0–G11 阶段」「为一次提交取证」「复现并判定一个缺陷」，
  或有人声称「已经验证通过」但拿不出证据时。
non_goals: >
  不改 CI 基础设施、不放宽门禁阈值、不发布、不做性能调优、不评估策略收益或模型效果、
  不做 UI 浏览器 E2E、不自动提交或推送。
---

# v3-test-plan-runner

## §1 适用与拒绝

**能做**：按计划执行用例、采集证据、做破坏验证抽样、出三态结论与报告。

**必须拒绝执行**（直接回绝并说明原因，不降级成「先跑跑看」）：

| 条件 | 为什么拒绝 |
|---|---|
| 计划文件缺失或 phase 不存在 | 没有判据就没有「通过」这回事 |
| 计划里某条 P0 用例写不出 `negative_control` | 该用例只能当 `smoke`，进了门禁就是假护栏 |
| 工作树脏且无法建 `git worktree` | 共享树里改坏会牵连并行会话（`tellurion:AGENTS.md` §8） |
| `TEST_DATABASE_DSN` 未指向临时库，而计划要求 `temp-db` | 在部署库上跑迁移/删行是事故，不是测试 |
| 计划要求 `isolated-stack` 但栈起不来 | 记 `inconclusive`，不许用 in-process 结果顶替 |
| 被要求「改测试让它绿」 | 判据所有权分离：执行者不得修改既有断言 |

## §2 输入契约（缺一项即停并提问）

必填：

1. `plan`：计划路径（默认 `<repo>/docs/test-plans/v3.yaml`，与代码同仓）；
2. `phase`：`G0`…`G11` 中的一个；
3. `allow_code_change`：`false`（默认）/ `true`。本轮默认 **false = 只读诊断**；
4. `budget`：最大用例数或最大 wall-clock；
5. `env`：`hermetic` / `temp-db`（给 DSN）/ `isolated-stack`（给 compose 工程名与端口）。

可选：`run_id`（缺省用 UTC 时间戳）、`base_sha`（缺省 `git rev-parse HEAD`）。

## §3 preflight（任一失败 → `inconclusive`，不继续）

```text
[ ] base_sha 可解析，且 = 计划要求的基线
[ ] 隔离：worktree 可建可删（allow_code_change=true 时必查）
[ ] 工具链：go 版本、gofmt、make、python 脚本存在
[ ] hermetic：无网可跑（G0/G1/G3/G5/G6/G9-01）
[ ] temp-db：DSN 指向临时库；能建表、能删库；不调迁移入口
[ ] isolated-stack：compose 工程名独立、端口不冲突、健康检查通过
[ ] isolated-stack 的 E2E 腿：`cmd/e2e-runner` 退出码 0（缺栈/缺 token/零用例/全 skip/
    FORCE_SKIP 撞 REQUIRE_STACK/commit 或镜像 digest 不一致均非零，见 cmd/e2e-runner）
[ ] 计划自审：每条用例 12 字段齐、oracle 可机械判定、negative_control 非空
```

## §4 计划自审（不过则不执行）

对每条用例回答：

1. `oracle` 能否写成布尔判断（值 / 不变量 / 差分 / 状态码 + 响应体）？
2. `negative_control` 说得出「改坏成什么样它必红」吗？说不出 → 该条降 `smoke`。
3. 涉及的文件是否列进 `forbidden_changes`？
4. `ci` 是 `gate` 还是 `diagnostic`？`diagnostic` 不进默认套件。

## §5 执行循环

```text
preflight → 计划自审 → 隔离准备 → 逐用例 plan→act→observe→verify
        → 破坏验证抽样 → 三态判定 → 报告 → 清理（fail-safe）
```

铁律：

- `act` 只在隔离环境内（worktree / 临时库 / 独立栈）；
- `observe` 只读 **runner 采集的**证据，不读 agent 自己写的结论；
- 任何一步失败都要先分类（§8），再决定继续还是停。

## §6 证据规范

目录与命名见 `references/evidence-spec.md`。最少要留下：

- 命令原文 + 退出码 + 起止时间；
- 被测 commit（`base_sha`）与工作区状态（`git status --short` 原文）；
- 环境指纹：go 版本、OS、迁移版本、DSN 的**库名**（不含口令）、栈版本；
- 用例级：`junit` 片段或 `-run` 输出片段（含 `--- FAIL` / `--- PASS` 行）；
- 缺失即 `inconclusive`，不许「我记得跑过」。

## §7 破坏验证

做法、预算与等价体过滤见 `references/mutation-playbook.md`。

最低要求：**每条 P0 `gate` 用例至少 1 条改坏记录**，并给出「红在哪一行」。三种判读：

| 现象 | 判读 |
|---|---|
| 该红的那条红了 | 有效 |
| 该红的没红 | oracle 不够尖锐 → 记缺陷，该用例降级 |
| 不该红的也红 | 变异等价体或夹具耦合 → 换变异点重做 |

破坏验证一律在独立 worktree 或 `%TEMP%` 副本里做，**禁止在共享工作树**。

## §8 失败分类（五类，各自固定动作）

| 类 | 判定依据 | 动作 |
|---|---|---|
| 环境问题 | 连接失败 / 端口占用 / 迁移缺失 | 修环境重试 ≤1 次，仍失败 → `inconclusive` |
| 用例本身错 | 与冻结契约不符 | 记录 + 提交人审，**不自行放宽** |
| 被测代码错 | 反证成立、判据失败 | 报告缺陷 + 最小复现（命令 + 输出） |
| 需求不清 | 写不出 oracle | 停止并提问 |
| 预算耗尽 | 超出 `budget` | `inconclusive` + 已完成部分的证据 |

## §9 幂等与重跑

- 每 run 一个 `run_id`；重跑从头算，不复用旧证据；
- 清理幂等：worktree、临时库、栈都可重复删除且不报错；
- 同一 run 内不重试到绿；重试必须记次数与原因。

## §10 产物

```text
%TEMP%/v3runs/<run_id>/
  report.md          # 十问（references/report-template.md）
  report.json        # 机器可读：三态 + 逐用例 + 证据指针
  evidence/          # 命令、退出码、junit、日志片段、指纹
  patch.diff         # 仅 allow_code_change=true 时
```

## §11 提交报告前自检

```text
[ ] 三态结论明确，`inconclusive` 有原因
[ ] 每条用例有 id / layer / env / 结果 / 证据指针
[ ] tests_executed > 0，跳过项逐条列原因
[ ] 活栈 E2E 由 `cmd/e2e-runner` 判过：退出码 0 才算 pass；force-skip / 零执行 / 缺 token / commit 不一致不算
[ ] 是否删/改过既有断言？（应为否）
[ ] 是否新增 t.Skip / xfail / 条件 return？（应为否）
[ ] 是否新增 mock 顶替真依赖？（应为否，或已申报）
[ ] 是否在共享工作树 / 部署库上动过手？（应为否）
[ ] 「不确定点」非空
[ ] 破坏验证记录：注入点 / 该红的用例 / 实际红在哪
```

## §12 反模式黑名单

命中任一条即报告不合格。完整清单与静态审计规则见 `references/anti-patterns.md`。

摘要：删断言换绿 · 新增 skip · mock 真依赖 · 只断言「不抛异常」· 改实现迎合测试 ·
共享库上跑迁移 · 跑旧构建产物 · 0 用例算通过 · sleep 掩盖 flaky · 无限重试 ·
等价变异体造成假红 · 只给结论不给证据 · 既写实现又宣布通过 · 有测试文件当已验通过。

## §13 报告模板

十问、三态写法和「未验证项单独成节」的格式见 `references/report-template.md`。

## 本轮默认权限（只读诊断）

`allow_code_change=false` 时：

- ✅ 跑用例、采证据、跑破坏验证（隔离副本里）、出报告；
- ✅ 报告缺陷与最小复现；
- ❌ 改实现、改测试、改计划、改门禁、提交、推送；
- ❌ 失败后「顺手修一下」。

失败即转人审：报告里单列「建议人审的问题清单」。
