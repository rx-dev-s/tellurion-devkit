---
name: "clean-code-go"
description: "清理真实仓库里的 Go 代码：先跑 gofmt/vet/staticcheck/deadcode/gocyclo/ineffassign 与测试基线，再按风险×收益排序，一次只改一个坏味道且保持行为不变，最后验证并出报告。用户要求整理/清理 Go 代码、降低复杂度、消除重复、提升可读性或做可读性 review 时使用。"
---

# Clean Code for Go

把「清理 Go 代码」做成可执行、可验收的流程：先建立工具与测试基线，再按风险×收益排序，一次只消除一个坏味道，始终保持行为不变，最后用同一套命令证明没改坏。

这个 skill 不产出读书笔记，只产出可复核的 diff、命令输出和一份能逐条回滚的报告。

## 何时触发

- 用户说「清理 / 整理 / 重构 Go 代码」「这个函数太长」「消除重复」「降低复杂度」「review 一下可读性」。
- 接手一个包，准备加功能前先做低风险整理。
- PR 里出现大段复制、超长函数、死代码、注释与代码不一致。

不适用，遇到就说明并停下：

- 需要改变公开 API、数据形状、协议、性能特征的需求——那是功能或设计变更。
- 纯格式化提交——直接 `gofmt` / `goimports`。
- 生成代码、vendor、third_party。
- 没有任何测试、又无法补特征测试的并发 / 资金 / 安全关键路径——先补测试，不要先动刀。

## 硬护栏（逐条遵守）

1. **先基线**：`git status` 干净或明确记录未提交改动；`go test ./...` 必须先绿。测试红或没有测试 → 先写特征测试（characterization test），锁定当前输入输出，再重构。
2. **行为不变**：不改公开 API、错误文本、日志字段、序列化形状、HTTP 状态码、默认值、并发语义。发现必须改，停下来单独立项。
3. **不整包重写**：一次一个 smell，一个 commit；单个 diff 超过约 200 行就拆。
4. **遵守仓内规则**：先读 `AGENTS.md`、`CONTRIBUTING*`、`docs/`（尤其导出面、包边界、发布矩阵这类护栏）；护栏要求同步的文档与基线一起改。
5. **不引入新依赖**：不升级依赖，不把分析工具写进 `go.mod`；工具用已安装二进制或 `go run pkg@version`。
6. **不碰**：带 `// Code generated` 的文件、vendor、mocks/测试替身、历史迁移脚本。
7. **热路径默认不改**：基准测试覆盖的循环与分配点，要改先 `benchstat` 前后对比并单独提交。
8. **每一步可回滚**：小 commit；不 amend 已推送历史；不 force push。

阶段 0（开工前）的基线取数见 `references/baseline-and-equivalence.md` §A：工具版本按该仓 CI pin、`-p 1` 仓清单、基线红整仓跳过与 DB 仓 SKIP 口径、产物目录。

## 阶段 1 — 盘点（只读）

目标：拿到事实基线，不评价、不改代码。

```bash
set -o pipefail                      # 保留各命令退出码；不要用 set -e，基线要全部跑完
OUT="$(mktemp -d)"                 # 基线产物放仓库外
git status --short | tee "$OUT/git-status.txt"

gofmt -l .                          | tee "$OUT/gofmt.txt"
go vet ./...                        | tee "$OUT/vet.txt"
go test ./... -count=1              | tee "$OUT/test.txt"

staticcheck ./...                   | tee "$OUT/staticcheck.txt"
# 未安装时：go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...

deadcode ./...                      | tee "$OUT/deadcode.txt"
# 只对 main 包有意义；库包会把导出符号全报成 unreachable，必须人工过滤

gocyclo -over 15 .                  | tee "$OUT/gocyclo.txt"
# 未安装时：go run github.com/fzipp/gocyclo/cmd/gocyclo@v0.6.0 -over 15 .

ineffassign ./...                   | tee "$OUT/ineffassign.txt"
# 未安装时：go run github.com/gordonklaus/ineffassign@v0.2.0 ./...

dupl -threshold 100 .               | tee "$OUT/dupl.txt"     # 没有就跳过并在报告注明
go test ./... -coverprofile="$OUT/cover.out" \
  && go tool cover -func="$OUT/cover.out" | tail -1 | tee "$OUT/coverage.txt"
```

判据（记录数字，不凭感觉）：

| 信号 | 判据 | 默认级别 |
|---|---|---|
| 格式 | `gofmt -l` 非空 | P0 |
| 编译/静态检查 | `go vet` / `staticcheck` 非空 | 逐条归类 |
| 无效赋值 | `ineffassign` 非空 | P0 |
| 死代码 | `deadcode` 命中 main 包；库包需人工确认 | P0/P3 |
| 复杂度 | 函数 > 60 行，或 `gocyclo` > 15 | P1/P2 |
| 参数 | 参数 > 4 个，或连续 bool 参数 | P1/P2 |
| 重复 | `dupl` 命中，或人工确认 ≥ 3 处同构块 | P1/P2 |
| 测试 | 测试红，或目标包覆盖率低于仓内阈值 | 先补测试 |

产出：基线记录（命令、工具版本、原始输出、退出码），候选清单至少 1 条。基线产物不进仓库。

命令集合与记录格式以 `references/baseline-and-equivalence.md` §A 为准；该文件 §B 界定哪些变换可静态证明等价，§E / §F 是 diff 自审与跳过登记。

退出条件：每条命令都有明确结果（绿 / 红 / 不可用），不可用要注明原因。

## 阶段 2 — 分级

对每条候选打两个分：

- **收益 B**：影响文件/调用方数量、消除的重复行数、是否阻断后续开发、是否每次读代码都要重新理解。
- **风险 R**：测试覆盖、是否公开 API、是否并发/热路径/生成代码、是否跨包。

| 级别 | 条件 | 处理 |
|---|---|---|
| P0 | 机械、零语义：格式、死代码、no-op、无效赋值 | 立即做，单独 commit |
| P1 | 单文件、有测试、行为可锁定：抽函数、guard clause、重命名 | 本轮做 |
| P2 | 跨文件/跨包，有测试但覆盖弱 | 先补特征测试，再小步做 |
| P3 | 公开 API、热路径、并发、生成代码、无测试且难锁定 | 只报告，不动 |

排序：P0 → P1 →（补测试后）P2；同级按收益/风险降序。
预算：一轮最多 5 条 P1/P2，超出写进报告「后续建议」。

退出条件：每条候选都有级别、理由、验证命令；P3 明确写出「不改的原因」。

## 阶段 3 — 逐项重构

一次只做一条，循环：

1. 复述这条 smell 的判据与预期 diff 范围。
2. 覆盖不足时先加特征测试：只断言现状，不改实现，单独 commit。
3. 最小改动：优先 extract function / guard clause / rename / remove dead code；不顺手改邻近代码。
4. 立即验证：`gofmt -l <files>`、`go test ./<pkg>`、`go vet ./<pkg>`、`staticcheck ./<pkg>`。
5. `git diff` 自查：只包含这条 smell；无行为变化；无调试残留。
6. 原子提交：`refactor(<pkg>): <what> (<smell-id>)`。

判据：diff 能一句话说清；测试断言不改（补特征测试除外，且单独提交）；公开符号零变化。

退出条件：本条验证全绿。否则回滚该条（`git checkout -- <files>` 或 revert 本次 commit），把原因记入报告。

## 阶段 4 — 验证

```bash
gofmt -l .
go vet ./...
go test ./... -count=1
staticcheck ./...
go test ./... -race -count=1        # 平台支持 cgo 时；否则注明以 CI 为准
```

再补四项人工核对：

- **公开面**：对比 `go doc` 输出或仓内 API 基线（如导出面指纹文件）；没有基线就逐行看 `git diff`，确认只动内部符号。
- **覆盖率**：与基线对比，下降超过 2 个点必须解释。
- **热路径**：有基准则 `benchstat before.txt after.txt`；退化超过 5% 回滚。
- **文档**：按仓内 AGENTS/README 的触发表更新（改接口、包边界、导出面、发布矩阵时）。

退出条件：全部命令绿；diff 复核通过；报告素材齐全。

## 阶段 5 — 报告

```markdown
## 清理报告：<repo>/<pkg> @ <commit>

### 基线
| 检查 | 结果 |
|---|---|
| gofmt / vet / staticcheck / ineffassign | ... |
| go test | ... |
| 覆盖率 | ... |

### 已处理
| # | 位置 | 类型 | 为什么是问题 | 风险 | 改法 | 验证 |
|---|---|---|---|---|---|---|

### 未处理（附原因）
| 位置 | 类型 | 原因（P3/热路径/公开 API/无测试/生成代码） |
|---|---|---|

### 指标变化
- 函数长度 / gocyclo / 重复块 / 覆盖率：before → after
- 公开 API：无变化 / 变化清单（应为空）

### 回滚
- commit 列表；`git revert <sha>` 可逐条回滚
```

报告要求：每条发现必须落到 `文件:行`；「为什么是问题」写可观察后果（读不懂、改一处漏一处、错误被吞），不写「不符合最佳实践」。

## 参考文件

- `references/go-smells.md`：可判定的坏味道清单（判据 / before-after / 什么情况下不该改）。
- `references/refactor-playbook.md`：小步手法与「行为不变」的证明方式。
- `references/checklist.md`：开工前、每次提交、收尾验收清单。
