# Playwright / HTTP 实测配方（2026-12-13 固化）

> 来自一次真实 QA 集群（`ui.<host>.nip.io`，JWT 全闸）的系统级 E2E。
> 选择器基于 `tellurion-ui` 的 `data-testid`。**换栈先 recon 再套用**，不要假设 testid 不变。

## 0. 环境

- Python 3.13 + Playwright（chromium 已装），`sync_playwright()`；
- 截图与 JSON 落 `<evidence_dir>`（见 `evidence-spec.md`）；
- 凭据运行期注入，不写死。

## 1. 登录（真实登录，禁止伪造 token）

```python
def login(page, BASE, USER, PASS):
    page.goto(BASE + "/screener", wait_until="domcontentloaded", timeout=30000)
    page.wait_for_selector('[data-testid="login-title"]', timeout=20000)
    page.fill('[data-testid="login-username"] input', USER)
    page.fill('[data-testid="login-password"] input', PASS)
    page.click('[data-testid="login-submit"]')
    page.wait_for_url(lambda u: "/login" not in u, timeout=25000)
    page.wait_for_timeout(600)
```

## 2. 导航主链（P1）

侧栏 `nav-item-*`：`home / explore / review / backtest / backtest-compare / walkforward /
strategy-lab / factors / screener / data-sync / alerts / paper-trading / compliance / system-admin`；
另有 `research`（研究总览）、`evidence`（证据质问）两个深链路由。
每页记录：`title`、`header-user` 是否存在、控制台 `console` 错误、`response` 里非 2xx 的 `/api/*`。

## 3. 回测（P3）——含锁值陷阱

```python
# fill_timing 下拉（naive-ui）
sel = page.locator("xpath=(//*[contains(text(),'fill_timing')]/following::div[contains(@class,'n-base-selection')])[1]").first
sel.click(); page.wait_for_timeout(400)
page.locator(".n-base-select-option:has-text('next_open')").first.click()

# locked_params 三键（锁值必须=引擎实际生效值）
for tid, val in [("lock-slippage", "0.001"), ("lock-commission", "0.0003")]:
    loc = page.locator(f'[data-testid="{tid}"]'); inp = loc.locator("input")
    (inp if inp.count() else loc).first.fill(val)
page.get_by_role("button", name="锁定并保存").first.click()

# 同步 / 异步 是模式切换，「运行回测」才触发
page.get_by_role("button", name="同步", exact=True).first.click()
page.get_by_role("button", name="运行回测").first.click()
```

- **陷阱 F5**：表单「滑点率」默认 `0.0001`，但引擎撮合实际滑点是 `0.001`；锁 `0.0001` 会被
  `locked_params_drift` 400 精确拒绝。黑盒验收要如实记这个口径不一致。
- 报告子读面：`GET /api/backtest/{id}/report`、`/trades`、`/equity`（净值曲线走 `/equity`，与 K 线无关）。

## 4. 纸交易 / 执行（P7）

testid：`manual-order-symbol/side/type/quantity/price/submit`、`paper-orders/positions/account`、
`paper-refresh`、`manual-order-preflight`。

- 下拉选项点开后是 `.n-base-select-option`；
- **陷阱 F2**：`POST /api/execution/orders` 对无 `decision_id` 的手工单回 400（UI 表单无该字段）；
- 外部信号空流是合法：`GET /api/signals` 200 `[]`。

### 紧急平仓（Kill Switch）二次确认

- 组件 `EmergencyFlatten.vue`；按钮文案「紧急平仓 (Arm)」；
- 点 Arm → **不是弹窗**，而是就地展开：`原因`(必填 textarea) + `Token`(password) + `取消/确认紧急平仓`；
- `POST /api/execution/emergency-flatten` 未配 `trading.emergency_token` → **503 fail-closed（正确，非缺陷）**；
- 断言「二次确认存在」用「点 Arm 后出现原因/Token 输入」，不要等 `.n-modal`（会等空）。

## 5. 探索 / 审阅（P5）

- 输入：首个 input/textarea 的 placeholder「想试的方向」，第二个 input 是 `max_tries`；
- 按钮：`开始探索 / 叫停 / 指方向 / 追问 / 标记`；面板：`verdict-panel`、`intervention-bar`；
- 研究总览 `/research` 聚合「待审阅候选 / 待回填 / 待复核 / 待处理故障」四数，任一源未知显示「—」（**不是 0**）。

## 6. 常见 Playwright 坑

- `get_by_role("button", name=lambda ...)` **不支持** lambda；用 `page.locator("button:has-text('开始选股')")`；
- 动态页先 `wait_for_load_state("networkidle")` 或固定 `wait_for_timeout(1800)` 再读 DOM；
- 下拉/日期是 naive-ui 组件，不是原生 `<select>`，按 `.n-base-select-option` 点选；
- 页面 token 在 localStorage，脚本 `requests` 拿不到，后端核对要**另起登录**。

## 7. 带 token 的 HTTP 交叉核对（PowerShell 片段）

```powershell
$base='http://ui.<host>.nip.io'
$login = Invoke-RestMethod -Method Post -Uri "$base/api/auth/login" `
  -ContentType 'application/json' -Body (@{username=$u;password=$p}|ConvertTo-Json) -TimeoutSec 20
$H=@{Authorization=("Bearer " + $login.access_token)}
# 读面
Invoke-WebRequest -Uri "$base/api/stocks/count" -Headers $H -UseBasicParsing
# 写面（带 body）
Invoke-WebRequest -Method Post -Uri "$base/api/compliance/check" -Headers $H `
  -ContentType 'application/json' -Body (@{symbol='300750.SZ'}|ConvertTo-Json) -UseBasicParsing
```

常驻探针端点（实测有意义的一批）：

```text
GET  /api/auth/status                       # 鉴权开没开（无凭据可调）
GET  /api/stocks/count                      # 票池规模 + latest_date
POST /api/screen                            # {pe_max,pb_max,limit}
GET  /api/ohlcv/{symbol}?start_date=&end_date=   # 只认 YYYYMMDD（ISO 会 400）
GET  /api/market/index[?symbol=]
GET  /api/strategies ; GET /api/strategies/{id}
GET  /api/backtest?limit=3 ; /api/backtest/{id}/report|trades|equity|monitor
GET  /api/backtest/compare?ids=a,b
POST /api/walkforward ; POST /api/batch ; GET /api/batch/{id}
GET  /api/compliance/requirements|boards|divestment/{holder-types,methods,rules}
POST /api/compliance/check|abnormal/run|report/daily|divestment/check
GET  /api/alerts/history|stats ; POST /api/alerts/force-check
GET  /api/review/pending ; GET /api/explore/runs ; GET /api/signals
GET  /api/execution/account|positions|orders
GET  /api/auth/admin/users ; GET /api/auth/admin/audit   # 注意带 admin 段
```

> 403/422 也可能是「正确语义」：`compliance/check` 对不满足适当性的板块返回 **422 + CheckResponse**，
> 这不是请求失败，要从 body 读结论。
