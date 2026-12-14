# QA 只读 MCP 接线手册

> 本文件只钉三件不可协商的事：**绑 `127.0.0.1` + 经 SSH 隧道**、**stdio 优先**、**只读凭证**。
> 各 MCP 的二进制名 / 参数以它自己仓库的 README 为准，本文不复制上游文档正文。
> 裁决依据：`tellurion-docs:docs/adr/adr-054-qa-cluster-gitops-and-agent-ops.md` D3 / D6。

## 0. 共同前提

```text
宿主       ruoxi@192.168.0.102（Linux 单节点 K3s）
会话位置   开发机（Windows）；所有服务端 MCP 经 SSH 隧道访问
凭证原则   读面只读 SA / Grafana Viewer / ArgoCD 只读 token；写凭证永不下发到会话
```

隧道（按需开，不要常驻开一堆）：

```bash
ssh -N -L 3000:127.0.0.1:3000 ruoxi@192.168.0.102   # Grafana
ssh -N -L 8080:127.0.0.1:8080 ruoxi@192.168.0.102   # ArgoCD（若走 loopback HTTP）
ssh -N -L 6443:127.0.0.1:6443 ruoxi@192.168.0.102   # K8s API（若不落地本地 ssh config）
```

**任何 MCP 都不得监听 `0.0.0.0`。** ArgoCD MCP 尤其：CVE-2026-82456 —— HTTP 传输绑全网卡且不校验调用方，
只允许 **stdio**，或「loopback 绑定 + 每次请求校验 token」。

## 1. Grafana MCP（指标 / 日志 / 告警 / 仪表盘）

**状态：暂不可用** —— 观测栈尚未部署（两个 infra 仓都没有 Prometheus / Grafana / Loki / Tempo）。
栈落地前这一节只是接线预告。

```toml
# 期望形态（栈落地后启用）
[grafana]
command = "mcp-grafana"
transport = "stdio"
env = { GRAFANA_URL = "http://127.0.0.1:3000", GRAFANA_API_KEY = "<service-account-token: Viewer>" }
```

- 凭证用 **Grafana service account token，角色 `Viewer`**；不要用 admin 的。
- token 只写进会话本地的 MCP 配置文件（不入仓、不进证据目录）。
- 采样 / 保留：指标与日志 7 天；trace 10–20%，错误与慢请求由 tail sampling 保留（ADR-054 D5）。

## 2. Kubernetes MCP（Pod / 事件 / 日志 / 只读资源）

```toml
[kubernetes]
command = "npx"
args = ["-y", "kubernetes-mcp-server@latest", "--read-only", "--kubeconfig", "<path-to-qa-kubeconfig>"]
transport = "stdio"
```

- **必须带 `--read-only`**（禁用破坏性工具）；具体 flag 名以 `kubernetes-mcp-server --help` 为准。
- kubeconfig 用**只读 ServiceAccount 的 kubeconfig**，不是 `~/.kube/config` 里的 admin。
- 只读 SA / ClusterRole 属于基础设施，**必须经 `rx-dev-s/homelab-terraform` 的 PR 落地**，
  不要在会话里 `kubectl create` 一个「临时」SA。
- 能回答的：Pod 状态与重启原因、事件、`logs`（含 `previous`）、配额余量、Ingress 与 Endpoints。
- 不能做的：`edit/patch/apply/scale/delete/exec/port-forward 到写面`。删 Pod 重启属写面 → 走 `qa-ops` 的 `restart_pods`。

## 3. ArgoCD MCP（app 状态 / diff / 健康度）

**只能用 stdio。**

```toml
[argocd]
command = "<mcp-for-argocd-binary>"
transport = "stdio"
env = { ARGOCD_BASE_URL = "https://127.0.0.1:8080", ARGOCD_API_TOKEN = "<read-only-token>", ARGOCD_INSECURE = "true" }
```

- token 用 ArgoCD **只读（`role:readonly`）本地账号**签发的 token，不用 admin。
- 若上游只提供 HTTP 传输：必须 `127.0.0.1` 绑定 + 网关侧校验 bearer token，二者缺一不可；
  这是 CVE-2026-82456 的缓解条件，不是可选优化。
- 能回答的：`qa-apps` 的 Sync / Health、与 git 的 diff、谁 OutOfSync、同步历史。
- 回滚**不要**用 `argocd rollback`（与 selfHeal 冲突），只走 `gitops_revert`。

## 4. Traefik MCP（路由 / 中间件 / 证书，只读）

- 只读用途：查 router / service / middleware / 证书到期；**不提供写**。
- 形态同上：stdio 优先；若只能 HTTP，绑 loopback 且只暴露只读 API，不开 dashboard 写面板。
- 能回答的典型问题：`<service>.192.168.0.102.nip.io` 为什么 404 / 502、证书是否过期、入口是否指向正确 service。

## 5. GitHub（两个 infra 仓与 PR）

- 只读用途：读 `rx-dev-s/k8s-gitops`、`rx-dev-s/homelab-terraform` 的文件与提交、看 PR 状态。
- 这是**唯一**允许看到 terraform 与 gitops 内容的通道；即便如此，tfstate 与 secret 值**不得读进会话**。
- 需要写（开 PR / 推分支）时用 `gh`，且只推分支、不直推 `main`。

## 6. 上线自检（每个 MCP 接完跑一遍）

```text
[ ] MCP 进程监听地址是 127.0.0.1（或 stdio），不是 0.0.0.0           # netstat / ss 可见
[ ] 凭证角色是只读（Grafana Viewer / K8s view / ArgoCD readonly）
[ ] 一次读调用返回真实数据（不是空数组冒充成功）
[ ] 一次写尝试被拒（K8s：RBAC Forbidden；ArgoCD：无 rollback 工具）
[ ] 配置文件未入仓（git status 干净；token 只在本地）
[ ] 断开 SSH 隧道后调用失败（证明没有绕过隧道直连 LAN）
```

任一不满足 → 该 MCP 记为 **未接线**，不要写成「可用」。
