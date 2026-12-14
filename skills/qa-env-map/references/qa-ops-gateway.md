# qa-ops 写网关（`tellurion-devkit/cmd/qa-ops`）

会话**唯一**的写路径。不是第二个控制面：不代理读请求，不提供「执行任意命令」的逃生阀。

裁决：`tellurion-docs:docs/adr/adr-054-qa-cluster-gitops-and-agent-ops.md` D3 / D4 / D6。

## 1. 形态

```text
HTTP   POST http://127.0.0.1:8199/v1/actions      # 需 Authorization: Bearer $QA_OPS_TOKEN
       GET  http://127.0.0.1:8199/healthz          # 无需 token（绑回环，仅本地探针）
进程   跑在 QA 宿主（有 kubectl / gh / terraform / PG 凭证），会话经 SSH 隧道访问
```

启动期硬校验（任一不满足即拒起）：绑回环、token ≥ 32 字节、`ops.audit` DSN、两个本地仓路径、副本上限 ≤ 3、TTL 上限 ≤ 24h。

## 2. 请求形状

```json
{
  "verb": "restart_pods",
  "reason": "为什么做（必填，进审计）",
  "namespace": "qa",
  "service": "analysis-service",
  "image": "127.0.0.1:5000/qa/tellurion-analysis-service:<tag>",
  "commit": "<7–40 位 sha>",
  "url": "http://analysis-service.192.168.0.102.nip.io/healthz",
  "alert": "QaDown",
  "env": "e2e-a",
  "ttl_seconds": 3600,
  "replicas": 1
}
```

未知字段直接 400（`DisallowUnknownFields`）——多一个 `command` 字段也不会被接受。

## 3. 八个动词

| 动词 | 做什么 | 必填 | 回退 |
|---|---|---|---|
| `gitops_patch` | 改 `apps/<service>/workload.yaml` 的 image 行 → 分支 → commit → push → PR | `service` `image` | 切回 base 分支 |
| `gitops_revert` | `git revert --no-commit <sha>` → 分支 → commit → push → PR | `commit` | 切回 base 分支 |
| `restart_pods` | `kubectl delete pod -l app=<svc>` + `rollout status` | `service` | 无（幂等） |
| `run_smoke` | GET 目标 URL，要求 200（有超时） | `url` | 无 |
| `silence_alert` | Alertmanager `/api/v2/silences`，到期自动失效 | `alert` `ttl_seconds` | 删 silence |
| `create_env` | 同一 PG 建 `env_<env>` 库 + 登记 TTL | `env` `ttl_seconds` | 删库 + 清 lease |
| `destroy_env` | 删库 + 删 `tellurion.dev/env=<env>` 工作负载 + 清 lease | `env` | 无（破坏性，已审计） |
| `infra_plan` | `terraform plan` + `show -json`，只回增删改计数与资源地址，**不返回值、不 apply** | — | 无 |

TTL 到期回收由进程内 reaper 执行（`QA_OPS_REAP_INTERVAL`，默认 5 分钟），每次回收写一条审计。

## 4. 拒绝码

| 码 | HTTP | 触发 |
|---|---|---|
| `invalid_request` | 400 | 缺必填字段 / 未知动词 / 未知字段 |
| `forbidden_namespace` | 403 | namespace 不是 `qa` 或 `qa-*` |
| `forbidden_target` | 403 | env 命中 prod/kube-*/argocd；镜像不是 `127.0.0.1:5000/qa/...`；smoke 域名不在白名单 |
| `replicas_out_of_range` | 403 | 副本超出 `[0,3]` |
| `ttl_out_of_range` | 403 | TTL > 24h |
| `audit_unavailable` | 503 | `ops.audit` 写不进去 → **拒绝执行** |
| `execution_failed` | 502 | 命令/HTTP 失败（此时已尝试回退，回退结果写进 `detail`） |

## 5. 审计

每次动作两条记录：`started` → `ok` / `failed`（附 `commit_sha`、`duration_ms`、`detail`）。

- **持久账本** = QA PG `ops.audit`（唯一 required sink，fail-closed）；
- **镜像账本** = Loki（`QA_OPS_LOKI_URL`，best-effort：Loki 挂了不阻塞执行，因为它通常跟被测服务一起挂）；
- **git commit SHA** 写进 `ops.audit.commit_sha` 与 PR 正文。

## 6. 环境变量

| 变量 | 必填 | 说明 |
|---|---|---|
| `QA_OPS_TOKEN` | ✅ | 会话侧 bearer token，≥32 字节；写凭证不下发 |
| `QA_OPS_ADMIN_DSN` | ✅ | QA PG 管理连接（建 `ops.*`、建删临时库） |
| `QA_OPS_GITOPS_DIR` | ✅ | `k8s-gitops` 本地克隆（必须是干净工作树） |
| `QA_OPS_TERRAFORM_DIR` | ✅ | `homelab-terraform` 本地克隆（只 plan） |
| `QA_OPS_LOKI_URL` | – | 镜像账本 |
| `QA_OPS_ALERTMANAGER_URL` | – | `silence_alert` 需要 |
| `QA_OPS_SMOKE_HOSTS` | – | 逗号分隔允许的域名后缀，默认 `192.168.0.102.nip.io` |
| `QA_OPS_MAX_REPLICAS` / `QA_OPS_MAX_TTL` | – | 默认 3 / 24h，超过则拒起 |

## 7. 现状与未验证项（如实登记）

- 单测 15 条覆盖：策略拒绝 10 类、审计 fail-closed、started→finished 两条记录、gitops_patch 命令序列与文件改写、脏工作树拒绝、create_env 失败回退、destroy_env 清理、smoke 域名白名单与非 200、silence 创建、infra_plan 只回计数且不含值、401/403/503 映射、配置拒起 4 条。
- 破坏验证 3 条（在 `%TEMP%` 副本里做，改坏即红、还原即绿）：副本上界放宽为 `>=`、审计失败改为忽略、`create_env` 回退改为不删库。
- **未做**：连真集群实跑（kubectl / gh / terraform / PG 凭证都在宿主）；`git push --force-with-lease` 与 `gh pr create` 的真实鉴权路径；reaper 的真实定时回收。这些在部署到 QA 宿主的施工单里逐条验证。
