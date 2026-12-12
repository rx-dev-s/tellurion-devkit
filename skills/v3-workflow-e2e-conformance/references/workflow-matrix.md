# 工作流 × 设计相符性矩阵（模板 + 检查点）

> 判据基准优先级：**V3 白皮书**（`tellurion-docs:docs/design/v3-0-target-design-whitepaper.md`，效力最高）
> > V2 白皮书 > `PRODUCT.md` / `VISION.md` > `tellurion-ui:docs/design/user-flows.md`。
> 本文件只给「每条工作流查什么、对哪条设计、怎么判」，**不复述设计正文**。

## 用法

1. 复制下面「矩阵模板」到 `%TEMP%/v3e2e/<run_id>/matrix.md`；
2. 逐行填「现状（实测）」与「判定」（词表见 SKILL.md §7）；
3. 每个判定挂一个证据指针（`evidence/xxx.json` 或 `png`）。

## 逐工作流检查点

| 编号 | 工作流 | 必查 | 设计对应 |
|---|---|---|---|
| P0 | 登录闭环 | 未登录→`/login?redirect=...`；登录回原页；header 身份区；登出后再拦 | ADR-026 SPA 鉴权三态；`tellurion:bootstrap.DecideAuthStartup` |
| P1 | 导航主链 | 侧栏每个 `nav-item-*` 可达、有 header、控制台错误数 | `tellurion-ui:docs/design/user-flows.md` 导航 |
| P2 | 数据面 | `/api/stocks/count`、`/api/screen` 提交、`/api/ohlcv/:symbol`、`/api/market/index` | V3 §3.1 DatasetSnapshot；`tellurion:docs/ARCHITECTURE.md §2` 数据归属 |
| P3 | 回测 | 同步 200 completed；报告/`/trades`/`/equity`；`locked_params` 三键口径 | V3 §3.1 Batch 粗验；`tellurion-ui:pages/BacktestEngine.vue`；ADR 参数锁定 |
| P4 | 策略与 AI | `GET /api/strategies`；`POST /api/strategies`（写路由归属）；Copilot 提案 | V3 StrategyDefinition；strategy 服务归属 |
| P5 | 研究主线 | `POST /api/explore/runs`；四干预；失败是否诚实（`legacy_unfrozen`/`research_only`） | V3 §3.1 ResearchSpec→Protocol；ADR-023 |
| P6 | 证据 | 证据质问 UI；`/api/evidence/{hash}` 200/404 语义 | V3 EvidenceBundle；ADR-022 §5 |
| P7 | 纸交易/执行 | 下单/持仓/账户；`decision_id` 语义；紧急平仓二次确认；`/api/signals` | ADR-046 闸门链；F16 mock 口径 |
| P8 | 风控·告警·合规 | 合规 9 端点；适当性 check 422/200；alerts force-check | `tellurion:pkg/compliance`；风险归属 |
| P9 | 监控→归因→退役 | `/{id}/monitor`；`/api/review/pending`；归因/退役 UI | V3 §9 监控退役；`tellurion-ui:api/monitor.ts` |
| P10 | 系统管理 | `admin/users`；审计端点；plugins | ADR-026；`tellurion:docs/openapi.yaml` |

## 矩阵模板

```markdown
| 阶段 | 实测现状 | 设计对应 | 判定 |
|---|---|---|---|
| P0 登录闭环 | 未登录→/login?redirect=/screener；登录回原页；登出再拦 | ADR-026 | 符合 |
| P2 数据面 | 选股 200/50只；K线 compact200/ISO400；index 空 | V3 §3.1 / ARCH §2 | 部分（F7/F9） |
| ... | ... | ... | ... |
```

## V3 §3.1 主链对齐子表（给"研究主线"用）

```markdown
| 环节 | 现状 | 判定 |
|---|---|---|
| ResearchSpec | 探索表单字段是否覆盖 | 缺失/部分/符合 |
| DatasetSnapshot+provenance | 快照/provenance 是否暴露 | … |
| UniverseSpec+LabelSpec | 版本化票池/标签 UI | … |
| ResearchProtocol 冻结 | registration_mode 是否 frozen | … |
| Factor/SignalModel | 因子退役口径 / 信号经策略 | … |
| StrategyDefinition | 策略聚合身份 | … |
| PortfolioPolicy+RiskPolicy | 五道闸门是否真判 | … |
| Batch 粗验 | 回测可用+报告完整 | … |
| Event 精验（权威） | 是否权威事件内核 | … |
| EvidenceBundle | 双重复核/聚合账本 | … |
| Shadow→ForwardPaper→批准 | 纸交易+晋级 | … |
| 监控→归因→再验证→退役 | monitor/归因/退役 | … |
```

判定只允许：**符合 / 部分符合（偏差）/ 缺失 / 不可判**；不可判必须写「为什么判不了 + 归因类别」。
