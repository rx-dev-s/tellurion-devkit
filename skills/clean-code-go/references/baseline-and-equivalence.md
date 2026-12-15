# 基线协议与可证明等价

本文件固定两件事：**开工前的基线怎么取**，以及**哪些变换能在不看运行结果的情况下断定行为未变**。
它不重复 `go-smells.md` 的编号判据与 `refactor-playbook.md` 的手法，只补两者的共同前提与边界。

## A. 基线协议

在仓根执行，产物统一落 `/tmp/clean-<repo>/`（`<repo>` 用仓名，例如 `/tmp/clean-tellurion/`）。

```bash
set -o pipefail
OUT="/tmp/clean-<repo>"
mkdir -p "$OUT"

git rev-parse HEAD          | tee "$OUT/head.txt"
git status --short          | tee "$OUT/git-status.txt"
go version                  | tee "$OUT/versions.txt"
staticcheck -version        | tee -a "$OUT/versions.txt"

gofmt -l .                  | tee "$OUT/gofmt.txt"
go build ./...              | tee "$OUT/build.txt"
go vet ./...                | tee "$OUT/vet.txt"
staticcheck ./...           | tee "$OUT/staticcheck.txt"
go test ./... -count=1      | tee "$OUT/test.txt"
# agent / analytics / broker 三仓改串行，与该仓 CI 一致：
# go test ./... -count=1 -p 1 | tee "$OUT/test.txt"

go test ./... -count=1 -coverprofile="$OUT/cover.out" \
  && go tool cover -func="$OUT/cover.out" | tail -1 | tee "$OUT/coverage.txt"
```

逐条要求：

| 项 | 要求 |
|---|---|
| 起点 | 仓根取 `git rev-parse HEAD`；`git status --short` 原样记录，区分「本次清理」与「既有改动」 |
| 版本 | `go version` 与每个分析工具的版本都记录；`staticcheck` 等工具的版本跟该仓 CI 的 pin |
| 工具版本来源 | CI 配置里写死的版本；CI 未 pin 时**先问，不猜**，也不退化成最新版 |
| 版本选取禁令 | 禁止浮动版本（不写死版本号即浮动）：结果随网络时间漂移，基线不可复现 |
| 测试 | `go test ./... -count=1`；`agent` / `analytics` / `broker` 加 `-p 1`，与 CI 的串行口径一致 |
| 仓内护栏 | 按该仓 `AGENTS.md` / README 列出护栏命令（导出面、包边界、发布矩阵等）并逐条执行，漏一条视为基线未建立 |
| 覆盖率 | `go tool cover -func` 的 total，作为收尾对比的唯一数字 |
| 产物位置 | 只落 `/tmp/clean-<repo>/`；不进工作区、不进 commit |
| 基线红 | 任一命令非绿 → **整仓跳过**，只报告（命令、退出码、首段输出、判断依据），不修 |
| 需要 DB 的仓 | 不设 DSN。`SKIP`、`connection refused`、`no such table` 属设计行为，记 SKIP **不算红**，报告写「未覆盖：需 DB」 |
| 分析工具 | 用 `go run pkg@<pin>`；不写 `go.mod` / `go.sum`（该形式只动模块缓存） |

退出条件：每条命令都有明确结果（绿 / 红 / 不可用 / SKIP），且都能指回 `$OUT` 里的一个文件。

## B. 可静态证明等价的变换

「可静态证明」= 只看代码与全仓检索就能断定外部可观察行为不变，不需要新增运行时证据。

| 变换 | 成立前提（逐条满足才算等价） | 越界即不等价 |
|---|---|---|
| 内部符号改名 | 非导出；名字不出现在结构体 tag、日志字段、错误文本、配置键、反射字符串里 | 导出符号；JSON / DB tag；`MethodByName` / `FieldByName` 的目标名 |
| 提取 / 内联纯函数 | 无 I/O、无包级状态、无 goroutine、无 `defer` 时机依赖；调用顺序与短路顺序不变 | 有副作用；`defer` 提前或延后；方法集变化破坏接口实现 |
| 删死代码 | 全仓 `grep` 含 `_test.go`、构建标签、`MethodByName` / `FieldByName`、反射字符串，全部无命中；公开符号一律不删 | 只搜生产代码；只在当前平台编译的 `_windows.go` / `_linux.go`；外部消费者可能有引用 |
| 消重复 | 调用顺序、错误包装链（`%w` 层数）、日志条数与字段、返回值形状不变 | 合并后错误文案变模糊；日志从两条变一条；`defer` 从每处一次变一次 |
| guard clause / 拆条件 | 可达集合不变、错误文本逐字不变；条件含浮点时按 NaN 单独确认 | 把 `!(x > 0)` 改写成 `x <= 0`；把短路求值改成全求值 |
| 注释纠错 | 改的是与代码矛盾的描述；导出符号 doc 只补不删 | 删掉解释「为什么」的注释；删掉 `// Code generated` 头 |
| 魔法字面量提常量 | 值与类型完全相同，含单位（`30 * time.Second` 提出来仍是 `time.Duration`） | 把无类型整数常量提到需要显式转换的位置，或把 `int` 提成 `time.Duration` |

需要单独判的点：

- **浮点与 NaN**：`!(x > 0)` 对 NaN 为真，`x <= 0` 对 NaN 为假。没有 NaN 断言就不改；要改先补边界测试。
- **短路顺序**：`a() && b()` 改成 `b() && a()` 即使布尔结果相同也不等价——副作用次数与顺序变了。
- **敏感度最高的写法**：`if !ok { ...大段... }` 与 `if ok { ...大段... }` 之间搬代码，只允许整块平移，不允许顺手调整块内语句次序。
- **接收者一致性例外**：含 `sync.Mutex`（或任何不可复制字段）的类型，把值接收者改成指针接收者会改变复制语义（复制锁、复制 pending 状态），属并发语义变化。**只登记缺陷，不修**，进 §F。

## C. 节奏与顺序

- 一次一个 smell，一个 commit；单个 diff ≤ 约 200 行，超了就拆。
- 顺序固定为：P0（死代码 / 格式 / 无效赋值）→ 单文件 P1（嵌套 / 过长 / 命名 / 布尔）→ 跨文件 P1/P2（重复 / 参数 / 错误处理）。
- S9 / S10 / S12 / S13（过早抽象、包级可变状态、切片别名、goroutine 泄漏）**默认只报告**，按 §F 登记。
- 补特征测试单独 commit，且排在重构之前；同一 commit 里既有测试又有实现，等于没有基线。

## D. 每步验证

每个 smell 改完立即全量跑，不是只跑目标包：

```bash
gofmt -l <files>
go test ./... -count=1
go vet ./...
staticcheck ./...
```

- 目标包绿但全量红 → **本步失败**，回滚（`git checkout -- <files>` 或 revert 本次 commit），失败原因写进报告，不静默重试。
- 收尾补 `go test ./... -race -count=1`；平台不支持 cgo / race 时在报告注明「以 CI 为准」，不得省略记录。
- 基线是 SKIP 的项（如需 DB 的包）在本步仍是 SKIP，不得当成绿。

## E. diff 自审

提交前逐条过，任一条不满足就拆或回滚：

- 范围：diff 只含本条 smell 的区域；无整文件重排、无纯空白改动、无 import 顺序抖动。
- 残留：无调试输出、无注释掉的代码、无占位 `TODO`。
- 依赖：`go.mod` / `go.sum` 零改动；无新增或升级依赖。
- 分轮：第一轮零 `_test.go` 改动；第二轮零生产代码改动（补特征测试属第一轮）。
- 逐字不变：错误文本、日志字段与条数、默认值、JSON / DB tag、HTTP 状态码。
- 公开面：公开符号零新增、零删除、零签名变化——`go doc -all ./<pkg>` 或仓内导出面指纹的 diff 为空。

```bash
git diff --stat
git diff --word-diff
git diff -- '*go.mod' '*go.sum'          # 应为空
go doc -all ./<pkg> > /tmp/clean-<repo>/doc-after.txt
diff -u /tmp/clean-<repo>/doc-before.txt /tmp/clean-<repo>/doc-after.txt   # 应为空
```

## F. 跳过登记表

不能证明等价、又不该在本轮修的东西，一律进表，不许口头带过。

| 文件:行 | S 编号 | 为什么无法证明 | 建议归属 |
|---|---|---|---|

本轮没有跳过项也要出表，写「无」。「为什么无法证明」只从这几类里选，并写一句具体原因：无测试 / 热路径 / 语义含糊 / 平台分支 / 反射字符串 / 生成代码。
「建议归属」写清下一步落在哪里：本仓后续单、对应业务仓、或需要设计裁决。

热路径与关键路径的额外判据：

- 热路径：先 `benchstat` 取 before / after（同机、同负载、`-count=5`）；退化 > 5% 或分配次数上升即回滚。
- 没有 `benchstat`（工具不可用或该包没有基准）→ 不改热路径，只登记。
- 并发 / 资金 / 安全关键路径无测试覆盖 → 只报告，不补测试也不动刀。

## G. 停止条件

出现以下任一情况，停手并写报告，不要「顺手」扩展范围：

- 基线红（§A 里任一条未绿且无法在限定范围内修复）。
- 必须改公开 API、错误文本或 DDL 才能继续。
- 必须新增依赖或升级工具链。
- 必须跨仓改动，本仓无法单独验证。
- 目标是生成代码 / vendor / 平台专属，且本地无法验证。
- diff 超出预算，或同一处反复冲突。
