# START-HERE — 一句话启动全流程测试

> **触发词**：`按照这个计划执行测试`
> 收到这句话不要问问题，按下面的算法直接开始；只有 preflight 失败时才停下来报告。

## 一条边界（先记住）

**系统级判据住中枢仓，harness 住这里**：

- 用例（`oracle` / `negative_control` / `steps`）在 `tellurion:docs/test-plans/v3.yaml`；
  V3 是系统级验收，跨 12 仓，集中在中枢仓，跨仓用例用 `cross_repo:` 标注；
- 单服务级计划（未来才有）再放回各自仓；
- 本仓只有：编排清单（顺序/预算/阶段门/哈希）、派工契约、执行技能、证据与报告规格、跨仓探针。

要改「验什么」→ 改中枢仓那份计划，并在同一提交里更新 `manifest.yaml` 的 `sha256`。

## 三步

1. **读编排契约**：`skills/v3-test-orchestrator/SKILL.md`。
2. **读编排清单**：`plans/v3/manifest.yaml`（`run.order` + `sources[]` + `not_planned`）。
3. **逐阶段派工**：对 `run.order` 里每个阶段：

```text
src    = sources[] 里 phases 含该阶段的那条（repo / path / sha256）
plan   = 读 <workspace>/<repo>/<path>
prompt = references/dispatch-contract.md
       + 「本阶段 <phase>，用例 <ids>，逐条 oracle 摘录」
       替换 {{phase}} {{run_id}} {{base_sha}} {{workdir}} {{plan_path}} {{workspace}} {{repo}}
Agent(subagent_type=general-purpose, prompt)
→ 验收（§6）→ 判门（§7）→ 下一阶段
```

## 文件地图

| 文件 | 作用 |
|---|---|
| [skills/v3-test-orchestrator/SKILL.md](skills/v3-test-orchestrator/SKILL.md) | 编排算法（你读这个就够了） |
| [skills/v3-test-orchestrator/references/dispatch-contract.md](skills/v3-test-orchestrator/references/dispatch-contract.md) | 派工契约：角色、权限、证据、交付字段 |
| [plans/v3/manifest.yaml](plans/v3/manifest.yaml) | 顺序 / 预算 / 阶段门 / 来源与 sha256 / not_planned |
| `tellurion:docs/test-plans/v3.yaml` | 用例本体（与代码同仓） |
| [skills/v3-test-plan-runner/SKILL.md](skills/v3-test-plan-runner/SKILL.md) | 单阶段执行细则（执行者读它） |
| [skills/v3-workflow-e2e-conformance/SKILL.md](skills/v3-workflow-e2e-conformance/SKILL.md) | **活栈黑盒工作流 E2E**（浏览器+HTTP，判「符合/缺失/不可判」，出 ODR）——与上面的代码级测试互补 |
| [probes/](probes/) | 跨仓缺口探针（`go test ./probes/ -v`） |

## 五条硬规则

1. **一个阶段一个 subagent**，不要一个 subagent 跑全部阶段。
2. **在干净副本里跑**：`git worktree add <tmp>/wt-v3test-<run_id> <base_sha>`；跑完删除。
   共享工作树里绝不改坏、绝不提交。
3. **只读诊断**：不修实现、不改测试、不改计划、不放宽断言、不提交、不推送。
4. **三态**：`pass` / `fail` / `inconclusive`；`inconclusive` 必须带环境证据，不得算通过。
5. **验收靠证据**：`tests_executed > 0`、证据文件存在、`git status` 里没有 `_test.go` 改动、
   `sources[].sha256` 收工后与开始时一致。

## 结束时给人看什么

`%TEMP%/v3runs/<run_id>/report.md` 的十问 + 逐阶段三态表 + 未做项（含 `not_planned`）+ 人审问题。
**不要**说「测试全绿」——除非每个阶段都是 `pass` 且没有跳过项。
