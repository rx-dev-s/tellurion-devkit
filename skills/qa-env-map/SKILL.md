---
name: qa-env-map
description: QA 环境的真相源地图与只读观测接线：判断 QA 改动归哪一层（Terraform / k8s-gitops / ArgoCD / K8s）、怎么把 Grafana / K8s / ArgoCD 只读观测面接进会话。用于「QA 环境怎么部署的」「这个改动该改哪里」「把 QA 观测接进来看看」；不执行写操作，写只经 qa-ops 网关。
version: 0.1.0
last_verified: 2026-12-14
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

## §3 禁止项（绝不）

- ❌ 任何形式的 `kubectl edit/patch/apply/scale/rollout restart` 改期望状态（`rollout restart` 会改 Pod 模板注解，被 selfHeal 回滚并二次滚动；重启用删 Pod）。
- ❌ `argocd rollback`（与 selfHeal 持续冲突）；回滚只用 **git revert**。
- ❌ 把 kubeconfig、ArgoCD token、tfstate、secret 值读进会话或写进证据。
- ❌ 让 MCP 服务器绑 `0.0.0.0`（ArgoCD MCP 有 CVE-2026-82456：HTTP 绑全网卡且不校验调用方）。
- ❌ 在本仓或业务仓新建 infra 清单 / values 文件副本。
- ❌ 未经 PR 直推 `homelab-terraform` 或 `k8s-gitops` 的 `main`。

## §4 读面：四个只读 MCP

接线配置、端口、SSH 隧道与最小权限凭证见 [`references/mcp-wiring.md`](references/mcp-wiring.md)。

| 面 | MCP | 用来回答 |
|---|---|---|
| 指标 / 日志 / 告警 / 仪表盘 | Grafana MCP（官方开源） | 「这条 5xx 什么时候开始」「哪个告警在响」 |
| Pod / 事件 / 日志 / 只读资源 | Kubernetes MCP（`containers/kubernetes-mcp-server`，read-only toolset） | 「为什么 CrashLoopBackOff」「配额还剩多少」 |
| app 状态 / diff / 健康度 | ArgoCD MCP（stdio 或 loopback + token） | 「实际与 git 差在哪」「谁 OutOfSync」 |
| 路由 / 中间件 / 证书 | Traefik MCP（只读） | 「这个域名为什么 404」 |
| 两个 infra 仓与 PR | GitHub MCP / `gh` | 「谁改的、什么时候 merge」 |

> 观测栈的**清单已入库**（`homelab-terraform` 的 `observability` namespace 已 apply 成功；
> `k8s-gitops` 的 `platform/` 五份 chart + dashboard + ServiceMonitor 已合并），但
> `qa-platform` 这个 Application 还**没有在宿主 bootstrap**（需在 192.168.0.102 上
> `kubectl apply -f argocd/repos.yaml -f argocd/qa-platform.yaml`），所以 Prometheus /
> Grafana / Loki / Tempo **此刻还没跑起来**。Grafana MCP 的接线先写在这里，栈落地后即可用；
> 在那之前只有 K8s / ArgoCD / GitHub 三面可用。

## §5 写面：一个白名单网关

**唯一的写路径**是 `qa-ops` 薄网关（ADR-054 D3），8 个动词：

```text
gitops_patch  gitops_revert  restart_pods  run_smoke
silence_alert  create_env  destroy_env  infra_plan
```

- 网关只做：策略校验 → 执行 → 等条件 → smoke 验证 → 失败回退 → 写审计；不代理读请求。
- 审计账本 = QA PG `ops.audit` + Loki 结构化日志 + git commit SHA；**审计写失败即拒绝执行**（fail-closed）。
- 网关绑 `127.0.0.1`，会话经 SSH 隧道访问；写入凭证只在网关进程内，会话只拿网关 token。
- 实现与请求/拒绝码：`cmd/qa-ops`，逐项说明见 [`references/qa-ops-gateway.md`](references/qa-ops-gateway.md)。
- 网关尚未在 QA 宿主部署，**此刻写操作的正确姿势仍是：人开 PR**。会话不得自行找替代写路径。

## §6 访问约定

```text
入口域名   http(s)://<service>.192.168.0.102.nip.io
镜像       127.0.0.1:5000/<image>:<tag>（在宿主上构建并 push）
宿主       Linux 单节点 K3s，8C/15Gi，192.168.0.102
隧道       ssh -N -L <local>:127.0.0.1:<remote> ruoxi@192.168.0.102
```

## §7 已知缺口（不要当成「坏了」）

| 缺口 | 状态 |
|---|---|
| 观测层（Prometheus / Grafana / Loki / Tempo / Alertmanager） | 清单与 dashboard 已合并，**未 bootstrap**（宿主一步 `kubectl apply` 后起）；Alertmanager 只有 null receiver（飞书中继形态未裁决） |
| OTel 追踪 | kit `v0.9.0` 已发版；8 个 Go 服务仓（core / agent / data / risk / strategy / broker / orchestration / analytics）已接 server span + 出站注入（data 出站是外部 vendor，不注入）；core 回测与下单链路有业务 span。UI 侧未接 |
| `qa-ops` 网关 | 代码已落 `cmd/qa-ops`（**18 条单测 + 4 条破坏验证**通过），**未部署、未连真集群实跑**；部署施工单见 [`references/qa-ops-gateway.md`](references/qa-ops-gateway.md) §8 |
| 临时环境（`create_env` / `destroy_env`） | 代码已落（同一网关，每环境一 database + TTL reaper），**未连真集群实跑** |

## §8 引用

- 裁决：`tellurion-docs:docs/adr/adr-054-qa-cluster-gitops-and-agent-ops.md`
- 台账：`tellurion:docs/TASKS.md` → §四 `X-QA-AGENTIC-OPS`
- 基础设施仓（只读）：`rx-dev-s/homelab-terraform` —— `main.tf` / `qa-env.tf` / `variables.tf` / `scripts/mint_qa_tokens.py`
- 期望状态仓（只读）：`rx-dev-s/k8s-gitops` —— `argocd/qa-apps.yaml` / `apps/**/workload.yaml`
- core k8s 退役口径：`tellurion:deploy/k8s/README.md`（`CORE-K8S-EXIT`）
