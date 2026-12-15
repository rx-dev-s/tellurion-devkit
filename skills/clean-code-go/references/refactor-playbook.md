# Go 小步重构手册

目标不是「改得漂亮」，而是**每一步都能证明行为没变**。本手册只收录低风险、可回滚的手法。

## 0. 三条前提

1. **有基线**：`go test ./...` 绿；没有测试就先写特征测试。
2. **有边界**：一次只处理 `references/go-smells.md` 里的一个编号。
3. **有退路**：一个手法一个 commit；不混入格式化、改名、逻辑修改。

## 1. 开工前的特征测试

特征测试（characterization test）只做一件事：**锁定当前行为**，包括看起来奇怪的输出。

```go
func TestParseCurrentBehavior(t *testing.T) {
	cases := []struct{ in, want string }{
		{"1.", "1"},
		{".5", "0.5"},
		{"+1.0", "1.0"},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			got, err := Parse(tc.in)
			if err != nil {
				t.Fatalf("Parse(%q): %v", tc.in, err)
			}
			if got.String() != tc.want {
				t.Fatalf("Parse(%q) = %q, want %q", tc.in, got.String(), tc.want)
			}
		})
	}
}
```

写法要点：

- 用表驱动，失败信息带输入。
- 只断言**现状**，不修正你认为是 bug 的行为；发现 bug 另开单。
- 覆盖即将改动的函数的所有分支；覆盖不足就先别动。
- 特征测试单独一个 commit：`test(<pkg>): characterize <func> before refactor`。

## 2. 常用手法

### 2.1 Extract Function（抽函数）

**何时用**：一段代码有独立意图，可以被一个动词命名；或函数体 > 60 行。

**步骤**：

1. 选中连续代码块，确认只有一个入口、一个出口（多个 `return` 先统一）。
2. 新函数只接收它真正用到的参数；返回值不超过 2 个。
3. 原位置留一行调用；错误处理保持在原层或明确下移。
4. 跑测试。

**Go 注意**：

- 不要为了少传参把整个 receiver 传进去；只传需要的字段。
- 抽出的函数如果只调用一次且没有独立语义，不要抽。
- 闭包捕获会延长变量生命周期，热路径慎用。

### 2.2 Guard Clauses（前置返回）

**何时用**：嵌套 > 3 层；错误分支在主流程外侧。

**步骤**：把 `if ok { ...大段... }` 改成 `if !ok { return ... }`，主流程左移。

**Go 注意**：

- 错误必须 `%w` 包装并带上下文。
- 不要在 guard 里做副作用（日志、计数），除非原本就在那里。
- `defer` 的位置会随提前返回改变，确认资源释放顺序。

### 2.3 Decompose Conditional（拆条件）

**何时用**：`if` 条件本身超过一行，或同一条件重复出现。

**步骤**：把条件提成有名字的布尔函数/变量，例如 `isEligible(user)`。

**Go 注意**：

- 条件含浮点时不要改写布尔结构（NaN 语义）。
- 布尔函数命名用肯定式：`isExpired` 而不是 `isNotExpired`。

### 2.4 Rename（重命名）

**何时用**：名字与行为不符；`Get` 前缀；stutter；单字母变量作用域过大。

**步骤**：用 `gopls rename` 或 `gorename`；不要手改字符串；跑 `go build ./...`。

**Go 注意**：

- 导出符号改名是 breaking；除非任务明确允许，否则只报告。
- JSON/DB tag、日志字段、错误文本里的名字不属于「改名」范围。
- 测试里的字符串匹配要一起改，但先确认它断言的是行为还是名字。

### 2.5 Remove Dead Code（删死代码）

**何时用**：S4 判据成立。

**步骤**：先 `grep` 全仓确认无引用（含测试、构建标签、反射字符串）；删；跑全量测试。

**Go 注意**：

- 反射按字符串找方法/字段时，`grep` 可能漏；搜 `MethodByName`、`FieldByName`。
- 构建标签文件（`_windows.go`、`_linux.go`）在当前平台不参与编译，删之前看另一平台。
- 公开符号即使仓内无引用也不能直接删——外部消费者可能存在。

### 2.6 Inline（内联）

**何时用**：只被调用一次、名字没有增加信息、或中间层只是转发。

**步骤**：把函数体搬回调用点，删函数；确认没有接口依赖它。

**Go 注意**：接口方法不能被内联删除；方法集变化会影响实现关系。

### 2.7 Introduce Parameter Object（参数对象）

**何时用**：参数 > 4 个；同一组参数在多个函数间传递。

**步骤**：建 struct；调用点改传 struct；零值语义写清楚；补零值测试。

**Go 注意**：

- 结构体按值传递会复制；含锁/大字段时用指针。
- 不要把所有参数都塞进一个「万能 Options」；只合并同组参数。
- 公开 API 改参数形状是 breaking。

### 2.8 Split Phase（拆阶段）

**何时用**：一个函数同时做「校验 → 取数 → 计算 → 持久化 → 渲染」。

**步骤**：按阶段切函数；阶段之间用明确的数据结构传递；错误在阶段边界包装。

**Go 注意**：

- 不要为了拆阶段引入全局状态或可变 context value。
- 阶段函数保持无副作用优先；IO 留在外层。

### 2.9 Table-Driven Test（表驱动测试）

**何时用**：同一函数的多组输入；测试里出现复制粘贴。

**步骤**：`cases := []struct{ name string; in, want T; wantErr error }`；`t.Run`；失败信息带 `name`。

**Go 注意**：

- 不要把所有测试都塞进一张表；集成/并发测试保持独立。
- `t.Parallel` 只在不共享可变状态时加。

### 2.10 Extract Constant（提取常量）

**何时用**：S15 判据成立。

**步骤**：命名带单位（`retryBackoff`、`defaultTimeout`）；集中放在使用处附近；不要建「常量垃圾场」包。

## 3. 行为不变的证明

按成本从低到高：

| 手段 | 命令 | 能证明什么 |
|---|---|---|
| 单元测试 | `go test ./<pkg> -count=1` | 已有断言的输入输出不变 |
| 定向重复 | `go test ./<pkg> -run <Test> -count=5` | 非确定性没有变差 |
| 竞态 | `go test ./<pkg> -race -count=1` | 并发语义未被破坏 |
| 覆盖率对比 | `go tool cover -func` | 没有把测试覆盖改没 |
| 公开面 | `go doc` / 仓内导出面基线 / `apidiff` | 导出符号形状不变 |
| 基准 | `go test -bench . -benchmem -count=5` + `benchstat` | 热路径没有退化 |
| 差异复核 | `git diff --word-diff` | 只改了该改的行 |

### 3.1 基准对比

```bash
OUT="$(mktemp -d)"
go test ./<pkg> -run '^$' -bench . -benchmem -count=5 > "$OUT/before.txt"
# 改代码
go test ./<pkg> -run '^$' -bench . -benchmem -count=5 > "$OUT/after.txt"
benchstat "$OUT/before.txt" "$OUT/after.txt"
```

判据：目标基准退化 > 5% 回滚；分配次数增加要解释。

### 3.2 公开面对比

```bash
go doc -all ./<pkg> > "$OUT/doc-before.txt"
# 改代码
go doc -all ./<pkg> > "$OUT/doc-after.txt"
diff -u "$OUT/doc-before.txt" "$OUT/doc-after.txt"
```

仓内若已有导出面基线（逐行指纹文件），优先跑仓内检查命令，不要自造第二份。

## 4. diff 预算与提交

- 单个 commit：一个 smell，通常 < 200 行 diff；超过就拆。
- 不混入：`gofmt` 全仓、依赖升级、改名、逻辑修复。
- 提交信息模板：

```text
refactor(<pkg>): <一句话说明> (<S编号>)

- 改动：<抽了哪个函数 / 删了哪段死代码>
- 不变：<公开 API / 错误文本 / 日志字段>
- 验证：go test ./<pkg>; go vet ./<pkg>; staticcheck ./<pkg>
```

- 需要补测试时，测试与重构分开两个 commit，顺序是「先测试，后重构」。
- 不 amend 已推送提交；不 force push。

## 5. 回滚

| 情况 | 动作 |
|---|---|
| 刚改、未提交 | `git checkout -- <files>` |
| 已提交、未推送 | `git revert <sha>` 或 `git reset --soft HEAD~1`（仅本地） |
| 已推送 | `git revert <sha>`，保留历史 |
| 测试红但原因不明 | 先回滚到上一个绿 commit，再定位 |

回滚后把「为什么失败」写进报告，不要静默重试。

## 6. 停止条件

出现以下任一情况，停止本轮清理并写报告：

- 测试基线是红的，且无法在限定范围内修复。
- 需要改公开 API、错误文本、协议或数据形状才能继续。
- 需要引入新依赖或升级工具链。
- 需要跨仓改动（本仓无法单独验证）。
- diff 已经超出预算，或同一文件反复冲突。
- 目标代码是生成代码 / vendor / 平台专属且本地无法验证。
