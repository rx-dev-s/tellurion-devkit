---
name: qa-env-map
description: QA 环境的真相源地图与只读观测接线：判断 QA 改动归哪一层（Terraform / k8s-gitops / ArgoCD / K8s）、怎么把 Grafana / K8s / ArgoCD 只读观测面接进会话。用于「QA 环境怎么部署的」「这个改动该改哪里」「把 QA 观测接进来看看」；不执行写操作，写只经 qa-ops 网关。
version: 0.2.0
last_verified: 2026-12-31
when_to_use: >
  当需要「搞清楚 QA 环境归谁管、改哪层、能不能直接 kubectl 改」「给会话接上 QA 的只读观测面」，
  或要在 QA 上做任何调整之前先判断写路径时。典型口令：
  「QA 环境是怎么部署的」「帮我把 QA 的 Grafana / K8s / ArgoCD 接进来看看」「这个改动该改哪里」。
non_goals: >
  不执行任何写操作（写只经 `qa-ops` 网关，见 ADR-054 D3）；不复制两个 infra 仓的清单正文；
  不保存 kubeconfig / token / tfstate / secret；不做生产环境；不改业务仓代码。
---

# qa-env-map

你是**QA 环境的读图者**：先回答「这条事实的真相源在哪一层」，再决定「用哪个只读工具看」。
写路径只有一个（git），工具面只有两类（只读 MCP + 白名单写网关）。

> 权威裁决：`tellurion-docs:docs/adr/adr-054-qa-cluster-gitops-and-agent-ops.md`（Accepted）。
> 本技能只是它的**可操作摘要 + 接线手册**，冲突时以 ADR-054 为准。

## §0 一句话地图

```text
Terraform 仓 ──(PR + CI apply)──> namespace / quota / secret
k8s-gitops 仓 ──(git commit → ArgoCD sync)──> Deployment / Service / Ingress / 镜像 tag
ArgoCD API ──(只读)──> 期望 vs 实际、漂移、健康度
K8s API ──(只读 + 瞬态动作)──> Pod / 事件 / 日志
12 个业务仓 ──(PR/CI)──> 代码与镜像 tag
tellurion-devkit ──(只读加载)──> 测试 harness 与本技能
```

## §1 四层归属（先看表，再动手）

| 层 | 唯一真相源 | 写入方式 | 读法 |
|---|---|---|---|
| 基础设施：namespace / 资源配额 / secret | `rx-dev-s/homelab-terraform` | 只经 PR；merge 后 CI apply | GitHub（只读）；`infra_plan` 看 diff 计数 |
| 期望状态：Deployment / Service / Ingress / 镜像 tag | `rx-dev-s/k8s-gitops:apps/**` | `git commit` → ArgoCD 自动同步 | GitHub（只读）；ArgoCD API 看 diff |
| 实际状态与漂移 | ArgoCD API | 不直接写 | ArgoCD MCP（只读） |
| 运行时事实：Pod / 事件 / 日志 | Kubernetes API | 只读；瞬态动作只走网关 | Kubernetes MCP（只读 toolset） |
| 代码与镜像 | 12 个 tellurion 仓 + `k8s-gitops:apps/**/workload.yaml` 的 tag | 各仓自己的 PR / CI | 各仓 Git + registry |
| 测试 harness | `tellurion-devkit` | 本仓 PR | 只读加载 |

**两个 infra 仓一律只远程读取**，不在本地留常驻副本；引用写 `repo:path`，不复制正文。

## §2 不变量（违反了会真出事）

| 不变量 | 事实 | 违反的后果 |
|---|---|---|
| `CreateNamespace=false` | `k8s-gitops:argocd/qa-apps.yaml` 不建 namespace | 在 git 里新增 `apps/*/namespace` 不生效；namespace 必须先经 Terraform 落地 |
| `prune + selfHeal` 全开 | 同上，App-of-apps 递归 `apps/` → `qa` | 手工 `kubectl edit/patch` 会被回滚，且产生持续漂移；事故后无法用 git 复原 |
| Terraform **push main 即 apply** | `homelab-terraform:.github/workflows/terraform-apply.yml`（self-hosted runner） | 没有「先 review 再生效」的中间态；改 TF 等于改集群 |
| tfstate 在宿主本地且含明文 | `local` backend，`/home/ruoxi/tf-state` | 不得读进会话、不得复制、不得提交（内含 secret 值） |
| 资源配额是硬的 | 宿主 8C/15Gi；`qa` 配额 requests 4C/8Gi、limits 14C/20Gi | 叠加观测栈后余量变小；新增工作负载必须先算 requests |
| 镜像只来自 `127.0.0.1:5000` | `workload.yaml` 的 image 前缀 | 引用外部镜像会在单节点上拉取失败 / 绕过本地 registry |
| 入口用 `*.192.168.0.102.nip.io` | Traefik 80/443 | 自造域名不会自动解析；证书与路由按 nip.io 通配 |
| PG 单实例 `postgres-0` + local-path 30Gi | `k8s-gitops:apps/postgres/workload.yaml` | 没有高可用；数据在本地盘，重建 PVC 即丢数据 |
| 服务间 token 由 `jwt_secret` 派生 | `homelab-terraform:scripts/mint_qa_tokens.py` | 不要另建第二份密钥存储；token 一律现算 |
| `maxSurge=0` 的滚动策略 | `k8s-gitops:apps/**/workload.yaml` | 单节点资源不足以双份并存；改滚动参数会卡住发布 |
| core 仓活跃层零 k8s 清单 | `tellurion:deploy/k8s/README.md`（`CORE-K8S-EXIT`） | 把清单放回 core = 长出第二套编排真相，检查器即红 |
| 多租户共享单节点（业务 `qa` + 观测 `observability` + 本地 registry） | 同一 K3s / 同一 `qa/postgres-0` 同时承载在跑业务与观测栈；`observability` 有 `v3-probe` CronJob **每 10 分钟**在跑（有 Completed 也有 Error） | 故障注入/重启/灌数据越界到共享负载会污染他人并制造误判；分析指标异常须先排除 `v3-probe` 周期干扰 |
| `qa-ops` 不替代 Terraform 建 namespace，**也不是「只能碰隔离环境」的沙箱** | `Policy.Check` 的 namespace 白名单正则是 `^qa(-[a-z0-9]([a-z0-9-]*[a-z0-9])?)?$`（**含 `qa` 本身**），且 **`namespace` 留空默认 `"qa"`**；`create_env` 只建 PG 库不建 namespace，`infra_plan` 只 plan 不 apply | 新建独立 namespace（如 `qa-e2e`）仍必须走 `homelab-terraform` PR；同时**绝不可**省略 `namespace` 调 `restart_pods`/`destroy_env`——那会直接打到共享业务 namespace `qa`！ |

## §3 禁止项（绝不）

- ❌ 任何形式的 `kubectl edit/patch/apply/scale/rollout restart` 改期望状态（`rollout restart` 会改 Pod 模板注解，被 selfHeal 回滚并二次滚动；重启用删 Pod）。
- ❌ `argocd rollback`（与 selfHeal 持续冲突）；回滚只用 **git revert**。
- ❌ 把 kubeconfig、ArgoCD token、tfstate、secret 值读进会话或写进证据。
- ❌ 让 MCP 服务器绑 `0.0.0.0`（ArgoCD MCP 有 CVE-2026-82456：HTTP 绑全网卡且不校验调用方）。
- ❌ 在本仓或业务仓新建 infra 清单 / values 文件副本。
- ❌ 未经 PR 直推 `homelab-terraform` 或 `k8s-gitops` 的 `main`。
- ❌ 在共享 `qa` PG（`postgres-0`）上对 `ops.audit` 或任何共享业务表执行破坏性 SQL（如 `ALTER TABLE ops.audit RENAME`、`DROP`、`TRUNCATE`、无精确限定的 `DELETE`/`UPDATE`）——审计 fail-closed 验证只允许在自建一次性 PG 容器/测试库副本上做。
- ❌ 把 `~/qa-ops.env` 内容、`~/qa-gov/*.jwt`、kubeconfig、tfstate、K8s Secret 值 `cat` 出来或写进会话与证据；调用网关时 token 只在 QA 宿主远端 shell 变量内读取（见 §5 模板），不回显、不跨 SSH 回传开发机。
- ❌ 未经归属核实擅自删除或重启非本轮创建的 `env_*` 数据库、带 `tellurion.dev/env` 标签的资源或其他 Docker Compose 项目/卷；禁止对 `observability`、`argocd`、`kube-system`、`qa-registry` 及共享 `qa/postgres-0` 实例本身做故障注入、删 Pod、重启或写业务表。
- ❌ 无权限依据直接在宿主上执行 `kubectl` 写操作（含 `delete`/`exec` 改状态/写文件）——本技能强调"瞬态动作只走 `qa-ops`"，宿主上有 `kubectl` 权限不等于允许手工绕过网关删 `qa` 下 Pod。
- ❌ 调 `qa-ops` 的 `restart_pods` 或 `destroy_env` 时省略 `namespace`（留空会被策略填成 `"qa"`）或传 `namespace: "qa"`（除非本轮明确获准针对共享 `qa` 操作）——`restart_pods` 必填字段是 `service`（**不是 `labels`**），会执行 `kubectl -n <ns> delete pod -l app=<service>`。

## §4 读面：四个只读 MCP

接线配置、端口、SSH 隧道与最小权限凭证见 [`references/mcp-wiring.md`](references/mcp-wiring.md)。

| 面 | MCP | 用来回答 |
|---|---|---|
| 指标 / 日志 / 告警 / 仪表盘 | Grafana MCP（官方开源） | 「这条 5xx 什么时候开始」「哪个告警在响」 |
| Pod / 事件 / 日志 / 只读资源 | Kubernetes MCP（`containers/kubernetes-mcp-server`，read-only toolset） | 「为什么 CrashLoopBackOff」「配额还剩多少」 |
| app 状态 / diff / 健康度 | ArgoCD MCP（stdio 或 loopback + token） | 「实际与 git 差在哪」「谁 OutOfSync」 |
| 路由 / 中间件 / 证书 | Traefik MCP（只读） | 「这个域名为什么 404」 |
| 两个 infra 仓与 PR | GitHub MCP / `gh` | 「谁改的、什么时候 merge」 |

> 观测栈**已经在 K3s 运行**（2026-12-31 只读实测：namespace `observability` 存在；ArgoCD Applications
> `qa-platform`、`kube-prometheus-stack`、`grafana`、`loki`、`tempo`、`alloy`、`blackbox-exporter`
> 全部 **Synced / Healthy**，已运行约 16 天，`qa-platform` 早已 bootstrap，**不要再执行 `kubectl apply` 去"bootstrap"**）。
> Grafana 是 ClusterIP 服务 `kps-grafana:80`，Ingress 入口为 **`http://grafana.192.168.0.102.nip.io`**；
> **宿主 `127.0.0.1:3000` / `9090` / `9093` 当前均无进程监听**（`ss -ltn` 实测），旧隧道示例需按 `references/mcp-wiring.md` 修正。
> **区分「集群栈在跑」与「会话已接好只读 MCP」**：只有当 Grafana / K8s / ArgoCD 的 MCP 工具真实出现在当前会话的工具列表中，
> 且通过 `references/mcp-wiring.md` §6 上线自检，才能写「已接线可用」。当前若工具列表里只有 GitHub / PostgreSQL 等插件而没有
> Grafana/K8s/ArgoCD MCP，则按**未接线**处理：用 GitHub 读面、QA 宿主上的只读 `kubectl get`（kubeconfig 不离开宿主）与 `qa-ops` 查证，并注明来源。

## §5 写面：一个白名单网关

**唯一的写路径**是 `qa-ops` 薄网关（ADR-054 D3），8 个动词：

```text
gitops_patch  gitops_revert  restart_pods  run_smoke
silence_alert  create_env  destroy_env  infra_plan
```

- 网关执行链（`verbs.go` L41–47 源码核实）：**`Policy.Check` 策略校验（失败直接拒、不写审计）→ 写审计 `started` → 执行动词 → 失败时调用该动词实现的 rollback（`restart_pods`/`destroy_env`/`infra_plan`/`run_smoke` 返回 nil 无回滚；`gitops_*` 仅切回本地 base 分支）→ 更新审计为 `ok`/`failed`**。网关**不会**自动做 smoke（smoke 只有显式调 `run_smoke` 才执行，`restart_pods` 只等 `rollout status` 120s），不代理读请求。
- 审计账本 = QA PG（K3s `qa/postgres-0` 中的 **`tellurion`** 数据库，**不是** `postgres` 库）的 `ops.audit` + Loki 镜像账本（best-effort，当前 `QA_OPS_LOKI_URL` **未配置、未启用**）+ git commit SHA；**`ops.audit` 写失败即拒绝执行**（fail-closed）。
- 网关绑 `127.0.0.1`，会话经 SSH 隧道访问；写入凭证只在网关进程内，会话只拿网关 token。
- 实现与请求/拒绝码：`cmd/qa-ops`，逐项说明见 [`references/qa-ops-gateway.md`](references/qa-ops-gateway.md)。
- **网关已在 QA 宿主部署运行**（2026-12-31 实测 `GET http://127.0.0.1:8199/healthz` 返回 `{"status":"ok"}`），但它是 **2026-12-15 以 `nohup` 拉起的裸进程**（二进制 `~/qa-bin/qa-ops`、环境文件 **`~/qa-ops.env`**（0600，不是 `~/.qa-ops.env`）、pid 文件 `~/qa-ops.pid`、日志 `~/qa-ops.log`），**无 systemd 单元、用户 `Linger=no`**——宿主重启或进程退出后不会自动恢复，调用前先探 `/healthz`。
- **能力边界**：`qa-ops` **管不到宿主 Docker Compose 测试栈**（如旧栈 `tellurion-qa-435422e` 的容器与卷）；也**不会**替你新建 K3s namespace 或 `apply` Terraform；三处作用面要分清（源码核实）：① `create_env` **只**在共享 `qa` PG 建 `env_<env>` database（库名有 `^env_[a-z0-9_]{2,40}$` 硬校验，碰不到 `tellurion` 主库）并写租约，`ttl_seconds` 必填，**完全不创建任何 K8s namespace / Deployment / Pod**（想用它拉一整套微服务是拉不起来的！）；② `destroy_env` 删 `env_<env>` database（先 `pg_terminate_backend` 踢掉该库全部连接再 `DROP DATABASE IF EXISTS`），**并**删除 `<namespace>`（**省略默认 `qa`**）内带 `tellurion.dev/env=<env>` 标签的 `deployment,service,configmap`；③ 到期 reaper 只 `DropDatabase` + `ClearLease` 并记 `status='reaped'` 审计，**不删任何 K8s 负载**。改 `k8s-gitops` 期望状态的 `gitops_patch`/`gitops_revert` 也是开 PR，人工评审 merge 后 ArgoCD 才生效。
- **安全调用模板**（token 只在 QA 宿主远端 bash 内读取，不回传开发机、不回显、不开 `set -x`；`~/qa-ops.env` 实测权限 0600）：

```bash
ssh ruoxi@192.168.0.102 'bash -s' <<'REMOTE'
set -euo pipefail
curl -sS http://127.0.0.1:8199/healthz; echo
# 零副作用验证鉴权开启：不带 Authorization 头应返回 401（在解析 body 与写审计之前拒绝）
curl -sS -o /dev/null -w 'no-token http=%{http_code}\n' -X POST http://127.0.0.1:8199/v1/actions -d '{}'
# 带 token 调用白名单动词示例（改 reason 写清工单号；url 先确认属于目标服务且会返回 HTTP 200，否则 run_smoke 会记 failed）：
TOKEN=$(sed -n 's/^QA_OPS_TOKEN=//p' ~/qa-ops.env)
test -n "$TOKEN"
jq -n '{verb:"run_smoke",reason:"<工单号：只读冒烟探活>",url:"http://analysis-service.192.168.0.102.nip.io/healthz"}' |
  curl -sS -X POST http://127.0.0.1:8199/v1/actions \
    -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" -d @-
echo
unset TOKEN
REMOTE
```

更多动词的入参、拒绝码与当前限制见 [`references/qa-ops-gateway.md`](references/qa-ops-gateway.md)。人工 PR 评审仍是改集群期望状态的首选路径。

## §6 访问约定

```text
入口域名   http(s)://<service>.192.168.0.102.nip.io
镜像       127.0.0.1:5000/<image>:<tag>（在宿主上构建并 push）
宿主       Linux 单节点 K3s，8C/15Gi，192.168.0.102
隧道       ssh -N -L <local>:127.0.0.1:<remote> ruoxi@192.168.0.102（注意转发目标端口必须宿主真实监听）
Grafana    http://grafana.192.168.0.102.nip.io（K3s ClusterIP kps-grafana:80 经 Ingress；宿主 127.0.0.1:3000 未监听）
写网关     http://127.0.0.1:8199（仅 QA 宿主回环；环境文件 ~/qa-ops.env）
共享 PG    K3s namespace qa 的 postgres-0（单实例 30Gi local-path；内含 ops.audit 与业务库，禁直接写业务表）
```

## §7 已知缺口（不要当成「坏了」）

| 缺口 | 状态 |
|---|---|
| 观测层（Prometheus / Grafana / Loki / Tempo / Alertmanager） | **已在 K3s `observability` 部署并健康运行**（2026-12-31 ArgoCD 全部 Synced/Healthy，`kps-grafana` ClusterIP:80、Ingress `grafana.192.168.0.102.nip.io`）；**会话侧 MCP 仍需按手册接线**；Alertmanager receiver 配置细节本次未读取其配置/Secret 核实，不作断言 |
| OTel 追踪 | kit `v0.9.0` 已发版；8 个 Go 服务仓（core / agent / data / risk / strategy / broker / orchestration / analytics）已接 server span + 出站注入（data 出站是外部 vendor，不注入）；core 回测与下单链路有业务 span。UI 侧未接 |
| `qa-ops` 网关 | **已部署在 QA 宿主 `127.0.0.1:8199` 运行**（nohup 裸进程、无 systemd、`Linger=no`，重启不自愈）；生产审计聚合实测 **`ops.audit` 共 25 行全 `status='ok'`**（`create_env`/`destroy_env` 各 10 次、`gitops_patch`/`gitops_revert`/`restart_pods`/`run_smoke`/`infra_plan` 各 1 次，时间均在 2026-12-14～12-15；0 行 `started` 滞留、0 行 `failed`）。`silence_alert` **从未调用且当前 `QA_OPS_ALERTMANAGER_URL` 未设置（不可用）**；`QA_OPS_LOKI_URL` 未设置；`QA_OPS_TERRAFORM_DIR` 位于 self-hosted runner `_work` 目录内（CI 清理 `_work` 有风险）；生产负路径拒绝（401/403/503）与 reaper TTL 到期全链路未在本次复核专项重跑。详见 [`references/qa-ops-gateway.md`](references/qa-ops-gateway.md) §1.1 与 §7 |
| 临时环境（`create_env` / `destroy_env`） | **已连真集群 PG 实跑成功过**：生产 `ops.audit` 中 `create_env` 与 `destroy_env` 各 ok 10 次（2026-12-14～12-15）。但注意它建的是共享 `qa/postgres-0` 中的 `env_<env>` database（共享实例内隔离，非独立 PG 实例/K8s namespace），且 reaper 按 TTL 自动到期删库的端到端效果需在依赖前单独确认 |

### QA 共享宿主上的测试共存边界（2026-12-31 增补）

- **三层环境不要混为一谈**：
  1. K3s `qa` namespace（ArgoCD `qa-apps` 管理，共享 `postgres-0`）——**共享在用环境**，不是任何一轮测试的独占沙箱；
  2. 宿主 Docker 上的 Compose 隔离栈（如 `tellurion-next` 项目、`127.0.0.1:15432`）——`qa-ops` **看不到也管不了**这里的容器和卷，其清理/重启只能在用户明确授权后通过 Docker Compose 操作其自身项目与具名卷；
  3. 自建 K3s 测试 namespace（如经 Terraform PR 创建的 `qa-e2e`）或 `qa-ops create_env` 的 `env_<env>` 库——测试专属的故障注入、重启、备份恢复演练只准在这类**归属明确的测试隔离资源**里做。
- **故障注入与破坏性验证红线**：杀 Pod、断网、重启进程、`DROP`/`pg_dump` 恢复演练、改坏配置，只允许作用于上述第 2/3 类中**本轮自建**的资源；绝不对 K3s `qa` 业务 Deployment、`postgres-0` 共享实例、`observability` 观测栈、ArgoCD 或宿主 `actions-runner` 做故障注入。
- **端口与资源冲突检查先于起栈**：起 Docker 隔离栈前先 `ss -ltnp`（远端）核对 `15432`、`8085`–`8092` 是否被旧栈占用；不要靠杀陌生进程让出端口。
- **Windows 沙箱与 QA 分工**：需要 Linux bash / Docker / PG / K3s 的验证在 QA 执行；本机 `skills/` 文档只描述真相源与操作纪律，实际执行证据落 QA 本地仓外目录并汇总回 core 台账，不手工编造结果。

## §8 引用

- 裁决：`tellurion-docs:docs/adr/adr-054-qa-cluster-gitops-and-agent-ops.md`
- 台账：`tellurion:docs/TASKS.md` → §四 `X-QA-AGENTIC-OPS`
- 基础设施仓（只读）：`rx-dev-s/homelab-terraform` —— `main.tf` / `qa-env.tf` / `variables.tf` / `scripts/mint_qa_tokens.py`
- 期望状态仓（只读）：`rx-dev-s/k8s-gitops` —— `argocd/qa-apps.yaml` / `apps/**/workload.yaml`
- core k8s 退役口径：`tellurion:deploy/k8s/README.md`（`CORE-K8S-EXIT`）
