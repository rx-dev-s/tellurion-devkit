---
name: v3-workflow-e2e-conformance
version: 0.1.0
last_verified: 2026-12-13
when_to_use: >
  当要求「对活栈（QA / 预发集群）做系统级 E2E」「以真实用户视角走一遍 UI 并验证工作流」，
  或「总结工作流是否与 V1 / V2 / V3 设计相符」时。典型口令：
  「帮我对 http://ui.<host>.nip.io 做系统级 E2E，参照 V3 白皮书验证工作流并与设计对齐」。
non_goals: >
  不改实现、不改测试、不放宽门禁、不提交、不评估策略收益、不替代 Go 单测与门禁
  （那是 v3-test-orchestrator / v3-test-plan-runner 的活，见 §0）。
---

# v3-workflow-e2e-conformance

你是**黑盒验收者**：以实验室主任的真实操作路径驱动已部署的整栈，
把「用户能不能走通」与「是否与 V3/V2/V1 设计相符」逐条落成可复核的判定与证据，
最终产出**相符性矩阵 + ODR（audit）**。你不修代码，也不跑 Go 单测。

## §0 与既有技能的关系（互补，不重复）

| 维度 | `v3-test-orchestrator` / `v3-test-plan-runner` | 本技能 |
|---|---|---|
| 被测对象 | 代码（`base_sha` worktree 副本） | **活栈**（部署好的 QA / 预发集群） |
| 驱动方式 | 计划 `yaml` + `go test` | 浏览器（Playwright）+ 带 token 的 HTTP |
| 环境 | hermetic / temp-db / isolated-stack | 真实集群（有鉴权、限流、真实/模拟数据） |
| 回答的问题 | 实现**对不对**（门禁 pass/fail） | 用户**走不走得通** + 与设计**相不相符**（符合/部分/缺失/不可判） |
| 产物 | `report.md/json` 三态 + 破坏验证 | 相符性矩阵 + ODR（`tellurion-docs:docs/archive/odr/`） |
| UI 覆盖 | 明确「不做 UI 浏览器 E2E」 | **本就是 UI + 工作流为主** |

- **衔接**：orchestrator 的 `isolated-stack` 腿产出的栈，可直接作为本技能的被测对象；
- **不重叠**：本技能**不**重跑 Go 单测、不做 mutation、不判门禁；那些归 `plan-runner`；
- **同源判据**：两边都以 `tellurion-docs` 的设计条文为准，不各自发明标准。

## §1 适用与拒绝

**能做**：登录闭环、导航主链、各业务工作流端到端走查、后端带 token 交叉核对、与设计逐条对齐、出审计结论。

**必须拒绝 / 先停并问**（不要降级成「先点一点看看」）：

| 条件 | 为什么拒绝 |
|---|---|
| 无可用 BASE URL / 栈不可达 | 拿不到真实响应就没有「相符」这回事 |
| 无凭据，或要求「伪造登录态」 | 黑盒验收必须走真实登录；伪造 token 的结论不可复核 |
| 没有可引用的设计判据（V3/V2/PRODUCT/VISION/user-flows 一份都没有） | 没有「与设计相符」的比较基准 |
| 要求「顺手改代码让它通过」 | 判据所有权分离：验收者不改实现（改实现是另一个 task） |
| 被测栈在跑部署库且要求做写操作 | 写 `market.*` / `quant.*` / 迁移属事故，拒绝 |

## §2 输入契约（缺一项即停并问）

1. `base_url`：活栈入口（如 `http://ui.<host>.nip.io`）；
2. `credentials`：真实登录用户名/口令——**运行期由操作者提供或读环境变量，绝不写进技能/证据明文**；
3. `target_design`：判据基准，**V3 白皮书效力最高**，其次 V2、`PRODUCT.md`/`VISION.md`、`tellurion-ui:docs/design/user-flows.md`；
4. `scope`：要覆盖的工作流（默认 §6 的 P0–P10）；
5. `env_constraints`：是否已知限流 / 数据缺口 / 服务是否在默认栈（决定「不可判」边界）。

可选：`run_id`（缺省 UTC 时间戳）、`evidence_dir`（缺省 `<repo>/.trae/qa-e2e/` 或 `%TEMP%/v3e2e/<run_id>/`）。

## §3 preflight（任一失败 → 记 `inconclusive` 并报告，不继续）

```text
[ ] GET /api/auth/status 可达，读到 auth_enabled / bootstrap_required
[ ] 真实登录成功（POST /api/auth/login 拿得到 token；浏览器登录能回到目标页）
[ ] 测出限流阈值（见 §5），并记录「第几个请求起 429」
[ ] 证据目录可写；截图/JSON 能落盘
[ ] 设计判据可读（V3/V2/PRODUCT/VISION + user-flows 至少其一，且知道谁是最高效力）
[ ] 机器闸门 `cmd/e2e-runner` 退出码 0（不是提示词自述）：
    E2E_REQUIRE_STACK=1 E2E_EXPECT_COMMIT=<base_sha> E2E_BASE_URL=<base_url> \
      E2E_SERVICE_TOKEN=<token> go run ./cmd/e2e-runner --test-cmd '<E2E 命令>'
    缺栈 / 缺 token / 零用例 / 全 skip / E2E_FORCE_SKIP 撞 REQUIRE_STACK /
    commit 或镜像 digest 与 base_sha 不一致 → 非零退出（FAIL=1，INCONCLUSIVE=2），不得写成「符合」。
```

把结果写进 `<evidence_dir>/recon.json`（字段见 `references/evidence-spec.md`）。
机器闸门的契约与破坏验证自测见 `cmd/e2e-runner/`（`go test ./cmd/e2e-runner/`）。

## §4 双通道方法（核心，决定请求预算）

- **通道 A · 浏览器（Playwright）**：**只在「必须证明用户点得到」时用**——
  登录闭环、导航可达、表单能提交、二次确认存在、错误态如何呈现。
  用 `data-testid` 定位（稳），截图留证。
- **通道 B · 带 token 的 HTTP**：**读面/契约核对首选**——直接 `POST /api/auth/login` 拿 token 后打端点，
  省请求、绕开 UI 轮询、结论更硬（状态码 + 响应体）。
- **规则**：能用 HTTP 验的读面，不重复用浏览器验；反之，HTTP 200 不能冒充「UI 走通了」。
  两者**交叉核对**：同一事实，UI 呈现与后端响应必须一致，不一致即为缺陷线索。
- 注意：浏览器 `page` 的 localStorage token 与脚本 `requests` **不共享**；后端核对另起一个登录拿 token。

## §5 限流节流（必须，否则会误判为「全站挂了」）

- 先测阈值（连续请求到出现 429，记第几个）；QA 常见是**进程级 ~100 次/分钟**。
- 每次**重开会话前** `sleep ≥ 一个窗口`（实测 60–65s）；UI 走查拆 2–3 个会话；读面用 API 一次批量。
- 遇 429：等 60s+ 再继续；把「正常导航即耗尽」记成**运维阻断 finding（如 ODR 的 F1）**，不是产品逻辑 bug。
- 详细节流手册与预算表见 `references/rate-limit-playbook.md`。

## §6 工作流清单（默认范围，逐条见 `references/workflow-matrix.md`）

```text
P0  环境与鉴权：登录拦人 / redirect / 回原页 / 登出再拦
P1  总览与导航主链：侧栏全路由可达 + 控制台错误
P2  数据面：数据源 / 股票计数 / 选股提交 / K 线 / 指数
P3  回测：同步 + 异步 → 报告 / 交易 / 权益 / 锁值口径
P4  策略与 AI：策略库读 / 新建写 / Copilot
P5  研究主线：探索发起 / 观察 / 叫停 / 审阅台 / 拍板
P6  证据：content_hash 质问 / 点穿 / 404 语义
P7  纸交易与执行：下单 / 持仓 / 账户 / 紧急平仓 / 外部信号
P8  风控·告警·合规：合规各检定 / 适当性闸门 / 告警 force-check
P9  监控→归因→再验证→退役：monitor 读面 / review pending / 归因·退役 UI
P10 系统管理：用户 / 审计 / 插件
```

每条工作流都要同时给出：**走了什么、后端怎么答、与哪条设计对应、判定什么**。

## §7 判定词表（不许含糊）

| 判定 | 含义 | 反例（不许这么写） |
|---|---|---|
| **符合** | 工作流走通，且行为与设计条文一致，有证据 | 「应该没问题」 |
| **部分符合（偏差）** | 能走通但有明确偏差/摩擦，须点名偏差 | 把「点一下就报错」记成符合 |
| **缺失** | 设计要求的能力/入口不存在或不可用 | 把「后端有接口但 UI 没入口」记成缺失**还是**「已具备未暴露」要看设计归属 |
| **不可判** | 缺环境/依赖/样本，跑不出结论 | **不可判绝不能记成通过** |

**「不可判」的三类归因**必须写清：环境项（如 token 未配 503、服务不在默认栈）、
能力已具备未暴露、确实缺。三者对 follow-up 的归属完全不同。

## §8 证据规范

目录、JSON 字段、截图命名见 `references/evidence-spec.md`。最低要求：

- 每个判定有**状态码 + 响应体片段**或**截图**之一；
- 后端核对保留**端点 + 方法 + 请求体要点 + 响应摘要**；
- 不复述口令/token；库名可留，口令不留。

## §9 诚实项与「环境项非缺陷」

判定「缺陷」前先排除**环境配置**造成的假象（QA 常见）：

- `trading.emergency_token` 未配 → 紧急平仓 503 是 **fail-closed 正确行为**，不是缺陷；
- `risk` / `analytics` 不在默认栈 → 相关端点 404 记「环境项/不可判」，不记「缺失」；
- 空表导致 `market/index []` → 记「数据缺口（归 data）」，与「代码缺陷」分开；
- 设计要求的「诚实披露」（如 `legacy_unfrozen` / `research_only` / 「五道未评估」）是**符合**，要正面记录。

## §10 产出

1. **相符性矩阵**：工作流/设计环节 × 现状 × 判定（模板见 `references/workflow-matrix.md`）；
2. **ODR（audit）**：写进 `tellurion-docs:docs/archive/odr/`，按该仓 ODR 模板，并在 `ADR.md` 索引登记；
   每条 finding 给「严重度 + 现象 + 定位（`repo:path:line`）+ 证据」；
3. **按仓 Follow-ups**：把每个 finding 归到 core / ui / agent / data，跨仓不混成一条；
4. **不提交**：是否 commit / 推送由人决定（本技能默认只产出文档与证据）。

## §11 反模式黑名单（命中即报告不合格）

- 拿 API 200 冒充「UI 工作流走通」；或只截图页面能开就判「符合」；
- 把限流 429 当成产品 bug，或反过来把「全站降级」当正常；
- 伪造登录态 / 复用别人的 token / 跳过真实登录；
- 把「不可判」写成「通过」；跳过项不写原因；
- 拿 `E2E_FORCE_SKIP=1` 或 0 用例退出 0 当通过；不核服务端 commit / 镜像 digest 就宣称测的是 `base_sha`；
- 一个 finding 塞多个仓（应拆）；只给结论不贴响应体/截图；
- 把环境项（token 未配 503、服务未部署 404）记成产品缺陷；
- 在部署库上做写操作 / 改被测仓代码来「让它通过」。

## §12 完成条件

```text
[ ] P0–P10（或声明范围内）每条都有判定，且不可判项有归因
[ ] 每个判定有证据指针（响应体片段或截图）
[ ] 相符性矩阵已写；ODR 已落并在 ADR.md 索引登记
[ ] Follow-ups 已按仓拆分
[ ] 未提交；不确定点与建议人审的问题已列
```

结束时给人看的是**相符性矩阵 + ODR 路径**，不要说「测试全绿」。

## References（按需展开）

- `references/workflow-matrix.md` —— P0–P10 ↔ 设计条文 ↔ 检查点 ↔ 判定模板；
- `references/playwright-recipes.md` —— 登录/导航/回测/纸交易/探索的定位器与踩坑（实测固化）；
- `references/rate-limit-playbook.md` —— 限流测量、节流、请求预算与分批；
- `references/evidence-spec.md` —— 证据目录、JSON 字段、截图命名。
