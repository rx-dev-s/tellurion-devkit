# 证据规范（目录 / JSON / 截图）

> 目标：任何一条判定都能被第三方用**响应体片段或截图**复核，且不含口令/明文 token。
> 证据落 `<evidence_dir>`（缺省 `<repo>/.trae/qa-e2e/` 或 `%TEMP%/v3e2e/<run_id>/`），**不写进 devkit 仓**。

## 1. 目录布局

```text
<evidence_dir>/
├── recon.json                 # 环境指纹 + 路由可达性 + rate_limit
├── probe*.json                # 后端 API 批量探测（登录一次，串行打）
├── pX_*.json                  # 某工作流浏览器会话的结构化结果
├── pX_*.png                   # 对应截图（full_page）
└── matrix.md                  # 相符性矩阵（见 workflow-matrix.md）
```

## 2. `recon.json` 字段

```json
{
  "base_url": "http://ui.<host>.nip.io",
  "auth": {"auth_enabled": true, "bootstrap_required": false, "role": "admin"},
  "rate_limit": {"observed_limit": 100, "window_seconds": 60},
  "pages": [{"path": "/backtest", "status": 200, "header": true, "console_errors": [], "http_errors": []}],
  "saved_at": "2026-12-13T..."
}
```

## 3. API 探测（`probe*.json`）

每条记录统一形状，**不落口令、不落完整 Authorization**：

```json
{"name": "ohlcv_compact", "method": "GET", "status": 200,
 "body": "{\"ohlcv\":[{\"close\":10.5,...}]}"}
```

- `body` 截断但保留能判定结论的关键字段（状态码/枚举/计数/错误码）；
- 422/403 也是结论，要保留 body（很多"拒绝"是正确语义）；
- `request` 要点（方法/路径/body 关键键）写进 `name` 或另起字段，别贴完整 DSN/token。

## 4. 浏览器会话（`pX_*.json`）

至少含：`inspect`（页面 inputs/btns/testids）、`resps`（关键端点状态+body 片段）、
`body_after` 或关键面板文本、`screenshot` 路径。典型：

```json
{
  "screener": {"clicked": true, "resps": [{"status":200,"b":"{\"count\":50,...}"}],
               "rows": 20, "readouts": "票池规模 5928 只 | 指数 未读取"},
  "screenshot": "p2_screener_submit.png"
}
```

## 5. 截图命名

`p<编号>_<工作流>_<状态>.png`，如 `p2_screener_submit.png`、`p7_emergency.png`、`p9_review.png`。
`full_page=True`；判定依赖视觉时（如「二次确认出现」「表格渲染」）必须截。

## 6. 敏感信息

- 口令：**不落任何文件**（命令里也不回显）；
- token：只留 `token_len`，不留值；
- DSN：可留**库名**，删口令段；
- 参考 `tellurion:AGENTS.md §5` 的 `tools/redact-env.sh` 口径。

## 7. 缺失即不合格

某判定若没有「状态码+响应体片段」或「截图」之一 → 该条记 `inconclusive`，不得写「符合」。
