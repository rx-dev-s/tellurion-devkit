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

- 单测 **18 条**覆盖：策略拒绝 10 类、审计 fail-closed、started→finished 两条记录、gitops_patch 命令序列与文件改写、脏工作树拒绝、`restart_pods` 命令形状（`delete pod -l app=` + `rollout status`）、rollout 超时（execution_failed 且**不谎报回退**）、`gitops_revert`（分支 + `git revert --no-commit` + push + PR + 审计 SHA）、create_env 失败回退、destroy_env 清理、smoke 域名白名单与非 200、silence 创建、infra_plan 只回计数且不含值、401/403/503 映射、配置拒起 4 条。
- 破坏验证 **4 条**（在 `%TEMP%` 副本或独立 worktree 里做，改坏即红、还原即绿）：副本上界放宽为 `>=`、审计失败改为忽略、`create_env` 回退改为不删库、`rollout status` 改成 `rollout pause`。
- **未做**：连真集群实跑（kubectl / gh / terraform / PG 凭证都在宿主）；`git push --force-with-lease` 与 `gh pr create` 的真实鉴权路径；reaper 的真实定时回收。这些在下面 §8 的施工单里逐条验证。

## 8. 部署与首次实证（QA 宿主施工单）

> 本机（开发机）**没有**宿主的免密 SSH，也没装 QA 的 kubeconfig（`kubectl config get-contexts` 只有 `rancher-desktop`）。所以这一节只能在 192.168.0.102 上执行；执行完把输出贴回 `tellurion:docs/TASKS.md` 的 `X-QA-AGENTIC-OPS` P2。

### 8.1 构建与安装

```bash
# 在宿主上取 devkit（或从开发机 scp 交叉编译产物）
cd ~ && git clone https://github.com/rx-dev-s/tellurion-devkit.git   # 已有则 git pull
cd tellurion-devkit && go build -o ~/qa-ops ./cmd/qa-ops && ./qa-ops -h 2>&1 | head -3

# 两个本地仓（期望状态写路径 + infra_plan 需要）
test -d ~/k8s-gitops || git clone https://github.com/rx-dev-s/k8s-gitops.git ~/k8s-gitops
test -d ~/homelab-terraform || git clone https://github.com/rx-dev-s/homelab-terraform.git ~/homelab-terraform
git -C ~/k8s-gitops status --porcelain   # 必须为空（脏工作树会被 gitops_* 拒绝）
```

### 8.2 环境文件（不写进 shell history）

```bash
umask 077
cat > ~/.qa-ops.env <<'EOF'
QA_OPS_ADDR=127.0.0.1:8199
QA_OPS_TOKEN=<openssl rand -hex 32 生成>
QA_OPS_ADMIN_DSN=postgres://postgres:<pw>@127.0.0.1:5432/postgres
QA_OPS_GITOPS_DIR=/home/ruoxi/k8s-gitops
QA_OPS_TERRAFORM_DIR=/home/ruoxi/homelab-terraform
QA_OPS_LOKI_URL=http://127.0.0.1:3100/loki/api/v1/push
QA_OPS_ALERTMANAGER_URL=http://127.0.0.1:9093
QA_OPS_SMOKE_HOSTS=192.168.0.102.nip.io
EOF
```

启动期任一不满足即拒起（绑非回环 / token < 32B / DSN 缺 / 仓路径缺 / 副本 > 3 / TTL > 24h）——**这是预期行为**，不要为了让进程起来去放宽。

### 8.3 常驻（systemd 用户单元，重启即回到期望状态）

```bash
mkdir -p ~/.config/systemd/user
cat > ~/.config/systemd/user/qa-ops.service <<'EOF'
[Unit]
Description=tellurion QA write gateway
After=network-online.target

[Service]
Type=simple
EnvironmentFile=%h/.qa-ops.env
ExecStart=%h/qa-ops
Restart=on-failure
RestartSec=3
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=strict
ReadWritePaths=%h/k8s-gitops %h/homelab-terraform

[Install]
WantedBy=default.target
EOF
systemctl --user daemon-reload && systemctl --user enable --now qa-ops
loginctl enable-linger "$USER"    # 让用户单元在未登录时也活着
systemctl --user status qa-ops --no-pager | head -12
curl -sS http://127.0.0.1:8199/healthz   # 期望 200
```

### 8.4 从开发机连（SSH 隧道，不暴露 LAN）

```bash
ssh -N -L 8199:127.0.0.1:8199 ruoxi@192.168.0.102    # 另开窗口保持
curl -sS http://127.0.0.1:8199/healthz
```

### 8.5 首次实证（按顺序做，每条留输出）

```bash
TOKEN=$(ssh ruoxi@192.168.0.102 'grep ^QA_OPS_TOKEN= ~/.qa-ops.env | cut -d= -f2')

# ① 正常路径：重启一套服务并等就绪（应回 status=ok，detail 含 rollout 已就绪）
curl -sS -X POST http://127.0.0.1:8199/v1/actions -H "Authorization: Bearer $TOKEN" \
  -d '{"verb":"restart_pods","reason":"P2 首次实证","namespace":"qa","service":"analysis-service"}'

# ② 期望状态写路径：改镜像 → PR（应回 PR URL 与 commit，git 仓出现分支）
curl -sS -X POST http://127.0.0.1:8199/v1/actions -H "Authorization: Bearer $TOKEN" \
  -d '{"verb":"gitops_patch","reason":"P2 首次实证","service":"analysis-service","image":"127.0.0.1:5000/qa/tellurion-core:<当前 tag>"}'

# ③ infra 只读：应只有计数与资源地址，不含任何敏感值
curl -sS -X POST http://127.0.0.1:8199/v1/actions -H "Authorization: Bearer $TOKEN" \
  -d '{"verb":"infra_plan","reason":"P2 首次实证"}'
```

四类拒绝（必须真的拒，且写审计）：

```bash
curl -sS -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:8199/v1/actions \
  -H "Authorization: Bearer $TOKEN" -d '{"verb":"restart_pods","reason":"x","namespace":"prod"}'
#   期望 403 forbidden_namespace

curl -sS -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:8199/v1/actions \
  -H "Authorization: Bearer $TOKEN" -d '{"verb":"gitops_patch","reason":"x","service":"analysis-service","image":"docker.io/library/nginx:latest"}'
#   期望 403 forbidden_target

curl -sS -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:8199/v1/actions \
  -H "Authorization: Bearer $TOKEN" -d '{"verb":"restart_pods","reason":"x","service":"analysis-service","command":"rm -rf /"}'
#   期望 400 invalid_request（未知字段，不是「忽略后照做」）

PGPASSWORD=<pw> psql -h 127.0.0.1 -U postgres -d postgres -c "ALTER TABLE ops.audit RENAME TO audit_bak" \
  && curl -sS -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:8199/v1/actions \
       -H "Authorization: Bearer $TOKEN" -d '{"verb":"restart_pods","reason":"x","service":"analysis-service"}'
#   期望 503 audit_unavailable，且 kubectl 未被调用（fail-closed）
#   ⚠️ 做完立刻改名回来：ALTER TABLE ops.audit_bak RENAME TO audit;
```

四个「改坏 → 变红」的护栏验证（在 `%TEMP%` 副本或独立 worktree 做，不要在共享树里做）：见 §7 列出的四条；每条都要贴出红输出与还原后的绿输出。

### 8.6 完成判据

- `systemctl --user status qa-ops` active，`healthz` 200；
- §8.5 ①②③ 三条正常路径都 `status=ok`，且 ② 的 PR 能在 GitHub 上看到；
- 四类拒绝都拿到期望状态码，`ops.audit` 里有对应 `failed` 记录；
- §8.5 的 `audit_unavailable` 实验期间 `kubectl` 零调用（看 `detail` 或宿主 `journalctl --user -u qa-ops`）。

