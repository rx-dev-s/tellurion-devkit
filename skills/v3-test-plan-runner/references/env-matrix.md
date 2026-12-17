# 环境矩阵：建、跑、清

三类环境，能力递增、成本递增。**能用低一档就不上升一档。**

## 1. hermetic（无库无网）

适用：G0 / G1 / G3（纯算法部分）/ G5（契约部分）/ G6 / G9-01。

```bash
# 干净副本（工作区脏时必须）
git worktree add ../wt-<label> <base-sha>
cd ../wt-<label>
go build ./...
go test ./<pkg>/... -count=1 -race
gofmt -l .
```

判据要点：

- `gofmt -l .` 必须为空（工作区脏时本地结果不可信）；
- 禁用 `time.Sleep` 同步并发；
- 网络：默认断网可跑；若某用例必须联网，说明它不属于 hermetic。

清理：`git worktree remove --force ../wt-<label>`。

## 2. temp-db（临时库）

适用：G2 / G4 / G5（读面）/ G7 / G8 / G9-02 / G9-04。

建：

```sql
CREATE DATABASE tellurion_test_<run_id>;
```

然后用**启动路径**跑一次迁移（只在这一步用 `NewPostgresStore`），之后库侧测试一律
用 `NewPostgresStoreConnected`（连库 + ping，不迁移）。这是本仓
`store_migration_isolation_test.go` 钉住的边界。

```bash
export TEST_DATABASE_DSN='postgres://…/tellurion_test_<run_id>?sslmode=disable'
go test -tags=integration ./pkg/storage/... ./pkg/backtest/... -count=1
```

纪律：

- DSN 只指向 `tellurion_test_*`；指向部署库即**拒绝执行**；
- 不删共享库里的行、不改共享库 schema；
- 证据里只记库名，不记口令。

清理：`DROP DATABASE tellurion_test_<run_id>;`（失败也继续，记日志）。

## 3. isolated-stack（跨仓真栈）

适用：G10（orchestration→core 日调度、analytics / strategy 真栈读面）。

建：

```bash
COMPOSE_PROJECT_NAME=v3test_<run_id> docker compose -f <repo>/deploy/compose.yaml up -d
docker compose -p v3test_<run_id> ps       # 全 healthy 才继续
curl -s localhost:<port>/readyz            # 三项 ok
```

纪律：

- 工程名独立，端口不与本地默认栈冲突；
- 外部依赖（真实柜台、真实 token 源）**不接**，用 mock 通道；
- 断言必须包含真实 HTTP 状态码 + 库内原值，不能只看 in-process；
- 栈起不来 → `inconclusive`，**不许**用 in-process 结果顶替；
- **活栈 E2E 必须过机器闸门 `cmd/e2e-runner`**（不可只靠提示词）：

```bash
E2E_REQUIRE_STACK=1 E2E_EXPECT_COMMIT=<base_sha> E2E_BASE_URL=http://127.0.0.1:<port> \
  E2E_SERVICE_TOKEN=<token> E2E_EXPECT_IMAGE_DIGEST=<sha256:...> \
  go run ./cmd/e2e-runner --workdir <worktree> --test-cmd 'go test ./e2e/... -count=1 -json'
```

  退出码语义：`0=PASS`、`1=FAIL`、`2=INCONCLUSIVE`，只有 0 可写进报告为通过。
  缺栈 / 缺 token / 零用例 / 全 skip / `E2E_FORCE_SKIP=1` 与 `E2E_REQUIRE_STACK=1` 同用 /
  服务端 commit 或镜像 digest 与 `base_sha` 不一致 → 一律非零。
  自测与破坏验证：`go test ./cmd/e2e-runner/ -count=1`。

清理：

```bash
docker compose -p v3test_<run_id> down -v
```

## 4. 三档之间的降级规则

| 计划要求 | 实际上不可用时 |
|---|---|
| `isolated-stack` | 记 `inconclusive`，不降级到 `temp-db` |
| `temp-db` | 记 `inconclusive`，不降级到 `hermetic` |
| `hermetic` | 环境问题本身即缺陷（无网跑不了说明有隐藏依赖） |

降级只允许在**报告里显式登记**并请求人审，不能静默替换。
