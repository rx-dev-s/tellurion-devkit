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

### 1.1 当前生产部署实况（2026-12-31 只读实测，与 §8 早期部署模板不同）

| 项 | 实测值 |
|---|---|
| 二进制与 pid/日志 | 二进制 `~/qa-bin/qa-ops`（0755）；pid 文件 `~/qa-ops.pid`；日志 `~/qa-ops.log` |
| 环境文件 | **`~/qa-ops.env`**（权限实测 **0600 `ruoxi:ruoxi`**）——**不是** `~/.qa-ops.env`；token 只在远端 shell 内用 `sed -n 's/^QA_OPS_TOKEN=//p' ~/qa-ops.env` 提取，禁止 `cat` |
| 进程托管 | 2026-12-15 17:25 起以 **`nohup` 裸进程**运行（`~/qa-ops.pid`、ppid=1），`GET http://127.0.0.1:8199/healthz` 实测返回 `{"status":"ok"}`；**`qa-ops.service`（user 与 system 级）均不存在，`Linger=no`** → **宿主重启或进程被杀后不会自动拉起** |
| `QA_OPS_GITOPS_DIR` | **`/home/ruoxi/qa-repos/k8s-gitops`**（不是 `~/k8s-gitops`；12-31 实测 HEAD `a07846c`、工作树干净） |
| `QA_OPS_TERRAFORM_DIR` | **`/home/ruoxi/actions-runner/_work/homelab-terraform/homelab-terraform`**（位于 self-hosted runner `_work` 目录内，CI 清理 `_work` 会使 `infra_plan` 找不到目录） |
| 未配置的环境变量 | `QA_OPS_ALERTMANAGER_URL` **未设置**（`silence_alert` 当前不可用，调用必 400）；`QA_OPS_LOKI_URL` **未设置**（Loki 镜像账本未启用）；`QA_OPS_SMOKE_HOSTS` **未设置**（默认 `192.168.0.102.nip.io`） |
| 审计表位置 | K3s namespace `qa` 的 `postgres-0` Pod 中 **`tellurion` 数据库**的 `ops.audit`（不是 `postgres` 库） |
| 生产 `ops.audit` 聚合（只查计数、未读 `detail`/`reason`） | 共 **25 行、全部 `status='ok'`**：`create_env` 10、`destroy_env` 10（时间 12-14～12-15），`gitops_patch` / `gitops_revert` / `infra_plan` 各 1（12-15），`restart_pods` / `run_smoke` 各 1（12-14）；0 行 `started` 滞留、0 行 `failed`、0 行 `reaped`；`silence_alert` 0 条；12-15 之后无新记录 |

> ⚠️ **绝不拿共享生产 `ops.audit` 做改名/删表实验**（见 §8.5 重写后的安全探针）。

## 2. 请求形状

```json
{
  "verb": "restart_pods",
  "reason": "为什么做（必填，进审计）",
  "namespace": "qa-e2e-demo",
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

（上面 JSON 是**字段全集示意**，实际一次请求只传该动词的必填/相关字段 + `reason`；`image`/`commit`/`url`/`alert`/`env` 混传虽不因多余已知字段报错，但属于脏请求，不建议。）

- **`Request` 恰好只有这 11 个 JSON 字段**（`policy.go` L29–L41）。**没有 `labels` 字段**！
- 未知字段直接 400 `invalid_request`（`DisallowUnknownFields`）——多一个 `command` 或 `labels` 字段都当场 400（**不执行、不写审计**）。
- `reason` 必填（空字符串 400）。
- **`namespace` 留空默认填 `"qa"`**（`policy.go` L97–98），而白名单正则 `^qa(-[a-z0-9]([a-z0-9-]*[a-z0-9])?)?$` **允许 `"qa"` 本身**（另拒绝包含 `prod`/`production`/`kube-system`/`kube-public`/`argocd` 子串、大小写不敏感的 namespace 和 `env`）。**这不是「只能碰隔离环境」的沙箱**！
- 执行顺序（`verbs.go` L43–47）：**先 `g.Policy.Check(&req)`，通过后才开始写审计 `started` 并执行**。因此 `Policy.Check` 阶段拒绝的请求**零集群/DB 副作用、也不写 `ops.audit`**。

## 3. 八个动词

| 动词 | 做什么（源码逐行核实） | 必填 | 回退与关键边界 |
|---|---|---|---|
| `gitops_patch` | 改 `QA_OPS_GITOPS_DIR` 下 `apps/<service>/workload.yaml` 的 `image:` 值：**要求恰好 1 行 `image:`**（0 行或 >1 行拒绝），整行值替换为 `image`（其余字节不变）→ 要求工作树干净 → 从 `GitopsBase` 切 `qa-ops/patch-*` 分支 → commit/push → `gh pr create` **开 PR（不 merge）** | `service` `image` | 回滚仅本地 `git checkout <base>`（已 push 的远端分支不会自动删除）。`image` 正则限 `^127\.0\.0\.1:5000/qa/[a-z0-9][a-z0-9._-]*:[A-Za-z0-9._-]{1,64}$`。`replicas` 字段只过范围校验，**不会被写进清单**；路径按 `service` 定位、不看 `namespace` |
| `gitops_revert` | 在 `QA_OPS_GITOPS_DIR` 切 `qa-ops/revert-*` 分支执行 `git revert --no-commit <commit>` → commit/push → **开 PR** | `commit`（7–40 hex） | 同上（仅本地切回 base）。**不限制被 revert 的文件范围/namespace**——传入 `commit` 前必须确认该 commit 只属于目标变更 |
| `restart_pods` | `kubectl -n <namespace> delete pod -l app=<service> --wait=false`，随后 `kubectl -n <namespace> rollout status deployment/<service> --timeout=120s`（不修改 Pod 模板注解） | `service`（**不是 `labels`**） | **无回滚函数**（返回 nil）。`namespace` **省略默认 `"qa"`** → **省略会重启共享 `qa` 下同名服务！** 非本轮专属环境勿用 |
| `run_smoke` | 发 **HTTP GET**（不带 Authorization），要求状态码**恰好 200**（超时默认 `QA_OPS_SMOKE_TIMEOUT` 30s）；最多读 2 KiB，只在 `detail` 记状态码与字节数、**不回显 body** | `url` | 无回滚。`Hostname()` 须为 `127.0.0.1`/`localhost` 或 `QA_OPS_SMOKE_HOSTS` 后缀本身/子域，否则在执行阶段返 **403 `forbidden_target`**（**写 1 条 `failed` 审计行**，不发 HTTP）。注意白名单含 `127.0.0.1` 意味着能探宿主回环任意 GET 200 的 HTTP 端点，勿对带副作用的 GET 接口调用 |
| `silence_alert` | 向 `QA_OPS_ALERTMANAGER_URL` POST `/api/v2/silences`（matcher `alertname`、期限 `ttl_seconds`、createdBy `qa-ops`） | `alert` `ttl_seconds`（>0 且 ≤24h） | 若后续动作失败且有 silenceID 则尝试 DELETE 删除；但本动词是链尾时**到期自动失效**，网关不主动 DELETE。**当前生产 `QA_OPS_ALERTMANAGER_URL` 未设置 → 执行阶段返回 400 并写 1 条 `failed` 审计行，当前不可用，不要试调** |
| `create_env` | **只**在共享 PG 实例建 database `env_<env（连字符转下划线）>` 并写 `ops.env_lease` TTL 租约 | `env`、`ttl_seconds`（均必填，`ttl_seconds` >0 ≤24h） | 建库后登记租约失败则回滚 drop 库 + 清租约；成功则到期由 reaper 回收。**不创建任何 K8s namespace / Deployment / Service / Pod**（`verbs.go` L313–333 无 `kubectl`）——它不是「一键拉起隔离微服务栈」！ |
| `destroy_env` | ① 删除 `env_<env>` database（先 `pg_terminate_backend` 杀掉该库全部现有连接，再 `DROP DATABASE IF EXISTS`）② `kubectl -n <namespace> delete deployment,service,configmap -l tellurion.dev/env=<env> --ignore-not-found` ③ `DELETE FROM ops.env_lease WHERE env=$1` | `env` | **无回滚（不可逆）**。`dbNamePattern` 强制 `^env_[a-z0-9_]{2,40}$`，只能删 `env_` 前缀库、删不了 `tellurion` 主库；但 **`namespace` 省略默认 `"qa"`**，且库不存在不报错、照样继续删 K8s 标签负载！ |
| `infra_plan` | 在 `QA_OPS_TERRAFORM_DIR` 跑 `terraform plan -no-color -input=false -lock=false -out=tfplan` + `terraform show -json tfplan` 汇总计数摘要，**只 plan 不 apply** | — | 无回滚；会在 `QA_OPS_TERRAFORM_DIR` 写 `tfplan` 文件（不修改云/集群资源）；目录当前在 runner `_work` 内，被 CI 清理时会失败 |

**TTL 自动回收（reaper）源码精确行为**（`main.go` L56–89，区别于主动调 `destroy_env`）：进程内 ticker 按 `QA_OPS_REAP_INTERVAL`（默认 5 分钟）扫 `ops.env_lease` 中 `expires_at <= now` 的租约，对每条**只调 `DropDatabase` + `ClearLease`**（删库+清租约，**完全不删任何 K8s 负载**，若手工建了带 `tellurion.dev/env` 标签的 Pod/Deployment 想靠 TTL 连 Pod 一起回收，**reaper 不会收**！）。reaper 写审计是**新插一行独立记录**：`actor='ttl-reaper'`、`verb='create_env'`（统计 `create_env` 调用量时注意区分！）、`target=<env>`、`reason='TTL 到期自动回收'`、`status='reaped'`（成功）或 `'failed'`——所以 **`ops.audit.status` 有 `started` / `ok` / `failed` / `reaped` 四种取值**。

## 4. 拒绝码

| 码 | HTTP | 触发与是否写审计 |
|---|---|---|
| `unauthorized` | 401 | 缺 `Authorization: Bearer` 或 token 常量时间比对失败（`server.go` L39–42、L68–76）。**在解析 body、写审计之前返回，不写 `ops.audit`、零副作用** |
| `method_not_allowed` | 405 | `/v1/actions` 收到非 POST 方法（`server.go` L34–37）。**在鉴权与写审计之前返回，不写审计**（未知路径 `/foo` 则返回 404 `not_found`） |
| `invalid_request` | 400 | **HTTP/解析/策略层（不写审计）**：JSON 解析失败、未知字段（含 `labels`/`command`）、未知动词、缺 `reason`/`service`/`env` 等必填、字段格式不符正则、`ttl_seconds` 负数；**执行层（写 1 条 `failed` 审计行）**：`run_smoke` 的 URL 解析失败、`silence_alert` 未配 `QA_OPS_ALERTMANAGER_URL` |
| `forbidden_namespace` | 403 | namespace 不匹配 `^qa(-...)?$` 或命中 `prod`/`production`/`kube-system`/`kube-public`/`argocd` 禁词（`Policy.Check` 阶段，**不写审计**） |
| `forbidden_target` | 403 | `Policy.Check` 阶段（**不写审计**）：`env` 命中禁词、镜像不符 `127.0.0.1:5000/qa/...`；**执行阶段（写 1 条 `failed` 审计行）**：`run_smoke` 目标 `Hostname()` 不在 smoke 白名单 |
| `replicas_out_of_range` | 403 | 传了 `replicas` 且不在 `[MinReplicas, MaxReplicas]`（默认 `[0,3]`；`Policy.Check` 阶段，**不写审计**） |
| `ttl_out_of_range` | 403 | `ttl_seconds` > 0 且超过 `MaxTTL`（默认 24h）（`Policy.Check` 阶段，**不写审计**） |
| `audit_unavailable` | 503 | `ops.audit` 写失败（fail-closed）：执行前 `started` 写不进去 → **拒绝执行动作**；执行后结束审计写不进去 → **拒绝宣称成功** |
| `execution_failed` | 502 | 命令/HTTP 执行失败（仅当该动词实现了 rollback 时才尝试回退；回滚结果写 `detail`）。另：`server.go` `statusForCode` 预留了 `"verification_failed"` → 502 映射，但当前 `verbs.go` 没有任何动词发出该 code |



## 5. 审计

**「单测两条事件、PG 表里一行」的真相**（最容易误读的一点）：

- `verbs.go` `Perform` 确实先后两次调用 `Audit.Append`（`started` → `ok`/`failed`），单测的 `MemoryAuditor` 把每次 Append 追加进切片，所以单测断言看到 2 条记录；
- 但生产 `main.go` L29–33 绑的是 `MultiAuditor{Required: PgAuditor{DB: db}, Optional: LokiAuditor{...}}`，其中 `PgAuditor` 调 `deps.go` L112–131 的 `AppendAudit`：`INSERT INTO ops.audit (...) VALUES (...) ON CONFLICT (audit_id) DO UPDATE SET ...`（`at` 保留首插开始时间）。因此 **PG `ops.audit` 表里每个进入执行阶段的动作只有 1 行**，完成后 `status` 被就地更新为 `ok`/`failed`（`reaper` 自己另起新 `audit_id` 写 `reaped`）；只有进程中途崩溃/被杀，行才会停留在 `status='started'`。`ops.audit` 共 10 列：`audit_id, at, verb, actor, reason, target, status, commit_sha, detail, duration_ms`（没有单独的 `pr_url` 列，PR URL 在 `detail` 文本里）。

- **持久账本** = QA PG `ops.audit`（位于 K3s `qa/postgres-0` 的 `tellurion` 库，`MultiAuditor` 中 `Required` 唯一必需 sink，fail-closed）；
- **镜像账本** = Loki（`QA_OPS_LOKI_URL`，`MultiAuditor` 中 `Optional` best-effort：Loki 挂了不阻塞执行；**当前生产未配置、未启用**）；
- **git commit SHA** 写进 `ops.audit.commit_sha` 与 PR 正文。

## 6. 环境变量

| 变量 | 必填 | 说明 |
|---|---|---|
| `QA_OPS_TOKEN` | ✅ | 会话侧 bearer token，≥32 字节；写凭证不下发 |
| `QA_OPS_ADMIN_DSN` | ✅ | QA PG 管理连接（建 `ops.*`、建删临时库） |
| `QA_OPS_GITOPS_DIR` | ✅ | `k8s-gitops` 本地克隆（必须是干净工作树） |
| `QA_OPS_TERRAFORM_DIR` | ✅ | `homelab-terraform` 本地克隆（只 plan） |
| `QA_OPS_LOKI_URL` | – | Loki push 镜像账本（**2026-12-31 实测生产未设置**；若以后要配，Loki 在 K3s 是 ClusterIP `loki:3100`，宿主 `127.0.0.1:3100` 实测未监听，别照抄 `127.0.0.1`） |
| `QA_OPS_ALERTMANAGER_URL` | – | `silence_alert` 需要（**2026-12-31 实测生产未设置，`silence_alert` 当前不可用**；Alertmanager 在 K3s ClusterIP `alertmanager-operated:9093` / `kps-kube-prometheus-stack-alertmanager:9093`，宿主 `127.0.0.1:9093` 未监听） |
| `QA_OPS_SMOKE_HOSTS` | – | 逗号分隔允许的域名后缀，默认 `192.168.0.102.nip.io`（生产未设，走默认值；`127.0.0.1` 与 `localhost` 恒允许） |
| `QA_OPS_MAX_REPLICAS` / `QA_OPS_MAX_TTL` | – | 默认 3 / 24h，超过则拒起 |

## 7. 现状与未验证项（如实登记）

- 单测 **18 条**覆盖：策略拒绝 10 类、审计 fail-closed、started→finished 两次 Append（PG 侧 UPSERT 为同一行）、gitops_patch 命令序列与文件改写、脏工作树拒绝、`restart_pods` 命令形状（`delete pod -l app=` + `rollout status`）、rollout 超时（execution_failed 且**不谎报回退**）、`gitops_revert`（分支 + `git revert --no-commit` + push + PR + 审计 SHA）、create_env 失败回退、destroy_env 清理、smoke 域名白名单与非 200、silence 创建、infra_plan 只回计数且不含值、401/403/503 映射、配置拒起 4 条。
- 破坏验证 **4 条**（在 `%TEMP%` 副本或独立 worktree 里做，改坏即红、还原即绿）：副本上界放宽为 `>=`、审计失败改为忽略、`create_env` 回退改为不删库、`rollout status` 改成 `rollout pause`。
- **已连真集群/真库跑通过的（2026-12-31 按生产 `ops.audit` 聚合实证）**：`create_env` ok 10 次、`destroy_env` ok 10 次（真实 PG 建库/踢连接/删库、租约登记与清理链路已跑通）；`gitops_patch` ok 1、`gitops_revert` ok 1（推分支、`gh pr create` 鉴权与开 PR 链路曾成功；注意 `status=ok` 在开 PR 后即写，**不代表 PR 已被 merge 或被 ArgoCD 同步**）；`restart_pods` ok 1、`run_smoke` ok 1、`infra_plan` ok 1。2026-12-31 本次只读核查**未重跑**这些写动作。
- **仍未实证 / 当前不可用的部分**：① `silence_alert` 审计 0 次且生产未配 `QA_OPS_ALERTMANAGER_URL`（**当前不可用**）；② 生产 `ops.audit` **0 行 `failed`**（真网关上的拒绝码、`audit_unavailable` fail-closed 目前只有单测/破坏验证覆盖，未在共享生产网关跑破坏性实验——按 §8.5 的安全探针做零副作用自检）；③ reaper **0 行 `status='reaped'`**（到期自动回收的真实定时触发与删库效果未获生产实证，且 reaper 不删 K8s 负载）；④ `destroy_env` 删 `deployment,service,configmap` 标签分支是否实际删到过非空 K8s 对象，无法从 `ok` 计数证明（`--ignore-not-found` 空匹配也返回 `ok`）；⑤ Loki 镜像账本未启用；⑥ nohup 进程退出/宿主重启后的恢复未演练，且无 systemd 托管不会自愈（恢复需人工在宿主执行 `set -a; . ~/qa-ops.env; set +a; nohup ~/qa-bin/qa-ops >> ~/qa-ops.log 2>&1 &`——重启前必须先确认 `8199` 无监听，避免双进程）。

## 8. 部署与首次实证（QA 宿主施工单）

> **⚠️ 重要时效警告（2026-12-31）**：开发机现已有 QA 免密 SSH（`ssh -i C:\Users\ruoxi\.ssh\id_ed25519_qa -o BatchMode=yes ruoxi@192.168.0.102`，已实测可用）。但网关**早已在生产运行**，且本节 §8.1–§8.3 的**首次部署模板路径（`~/qa-ops`、`~/.qa-ops.env`、`~/k8s-gitops`、systemd 单元）与现网实际（§1.1）不一致**：**不要照抄去重建目录、覆盖 `~/qa-ops.env`、重启拉起第二个进程（会争用 `127.0.0.1:8199`）或手动执行 `systemctl enable`**。§8.1–§8.3 仅作历史参考保留；迁移到 systemd 属运维形态变更，须经用户明确批准并先核对现有 pid/端口。

### 8.1 构建与安装（历史模板：生产已在 `~/qa-bin/qa-ops` 运行，勿直接覆盖运行中的二进制）

```bash
# 在宿主上取 devkit（或从开发机 scp 交叉编译产物）
cd ~ && git clone https://github.com/rx-dev-s/tellurion-devkit.git   # 已有则 git pull
cd tellurion-devkit && go build -o ~/qa-ops ./cmd/qa-ops && ./qa-ops -h 2>&1 | head -3

# 两个本地仓（期望状态写路径 + infra_plan 需要）
test -d ~/k8s-gitops || git clone https://github.com/rx-dev-s/k8s-gitops.git ~/k8s-gitops
test -d ~/homelab-terraform || git clone https://github.com/rx-dev-s/homelab-terraform.git ~/homelab-terraform
git -C ~/k8s-gitops status --porcelain   # 必须为空（脏工作树会被 gitops_* 拒绝）
```

### 8.2 环境文件（历史模板：生产环境文件是 `~/qa-ops.env` 不是 `~/.qa-ops.env`；下面的 DSN/Loki/Alertmanager 地址均为未生效示例，勿覆盖现有 env）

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

### 8.3 常驻（历史目标模板：当前生产仍是 nohup 裸进程、无此 unit、`Linger=no`；迁移须先获用户批准）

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

### 8.5 网关自检（2026-12-31 重写：零副作用探针 + 授权后的自有临时资源闭环）

> 旧版 §8.5 的四个问题已废弃重写：① `TOKEN=$(ssh ... grep ... ~/.qa-ops.env)` 把 token 拉回开发机且读错文件；② `restart_pods` 打在共享 `"namespace":"qa"` 的 `analysis-service` 上会重启在跑业务；③ 未知字段测试说明误称「会写审计」（实际 `DisallowUnknownFields` 在写审计前 400）；④ 曾要求在共享生产库把审计表改名做 fail-closed 实验，这会直接破坏唯一账本并引发全局 503。

所有远端脚本经 SSH 把整段 stdin 交给 QA 宿主 bash 执行，**token 全程留在远端 shell 变量中，不回显、不传回开发机、不开 `set -x`**。Bash 示例在 Windows PowerShell 下请用 Python `subprocess.run(..., input=script.encode('utf-8'))` 调用 `ssh -i <key> -o BatchMode=yes ruoxi@192.168.0.102 bash -s`（避免 PowerShell 改写引号与 CRLF）。

**A 组 · 零副作用自检（执行这些会产生任何业务或审计副作用吗？——不会）**：依据 `verbs.go` L45–47 与 `server.go`，401、405、`DisallowUnknownFields` 400、`Policy.Check` 403/400 **全部发生在 `ops.audit` 首次写入之前**，既不碰 K8s/PG 业务资源，也不增加一行 `ops.audit`。

```bash
set -euo pipefail
BASE=http://127.0.0.1:8199
echo "healthz: $(curl -sS $BASE/healthz)"

# A1. 无 token POST → 期望 401 unauthorized
c=$(curl -sS -o /dev/null -w '%{http_code}' -X POST $BASE/v1/actions -H 'Content-Type: application/json' --data '{}')
echo "A1 no-token=$c (expect 401)"; test "$c" = 401

TOKEN=$(sed -n 's/^QA_OPS_TOKEN=//p' ~/qa-ops.env); test -n "$TOKEN"
trap 'unset TOKEN' EXIT

# A2. namespace=prod → 期望 403 forbidden_namespace（Policy.Check 拦截，不进执行、不写审计）
b=$(jq -cn '{verb:"restart_pods",namespace:"prod",service:"nonexistent-selftest-probe",reason:"qa-ops self-check A2 (no side effect)"}')
c=$(curl -sS -o /dev/null -w '%{http_code}' -X POST $BASE/v1/actions -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' --data "$b")
echo "A2 forbidden_namespace=$c (expect 403)"; test "$c" = 403

# A3. 未知字段 labels → 期望 400 invalid_request（DisallowUnknownFields 拦截）
b=$(jq -cn '{verb:"restart_pods",namespace:"qa-selftest",service:"nonexistent-selftest-probe",labels:{app:"x"},reason:"qa-ops self-check A3"}')
c=$(curl -sS -o /dev/null -w '%{http_code}' -X POST $BASE/v1/actions -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' --data "$b")
echo "A3 unknown-field=$c (expect 400)"; test "$c" = 400

# 事后只读核对 ops.audit 总数未增加（在 qa/postgres-0 的 tellurion 库查 count(*) 即可，不要 SELECT detail/reason）
```

需要补充「其它 400/403 拒绝对应的镜像/副本/TTL」时，同样只构造 **`Policy.Check` 阶段就能拒掉的请求**（坏 image 前缀、replicas=9、ttl_seconds=9999999、缺 `reason`、缺 `service`），这类请求**全部零审计行、零资源副作用**。相反，`run_smoke` 白名单外 URL 或 `silence_alert`（未配 URL）属于**执行阶段**拒绝，**会写 1 条 `failed` 审计行**——日常自检不要为了凑拒绝码去制造 `failed` 行。

**严禁的旧实验**：任何对共享生产库 `ALTER TABLE ops.audit RENAME/DROP/TRUNCATE` 的 fail-closed 测试都**禁止**执行（改名期间所有写动作全部 503 且 SSH 中断会遗忘恢复）。`audit_unavailable`（503）要验证时，另在**非生产测试库**（如本地 Docker PG 或一次性临时库）用测试 token 和独立端口（如 `127.0.0.1:18199`）启动一个隔离 `qa-ops` 实例，在其中故意停库/改测试 schema 权限验证 fail-closed，与生产 `ops.audit` 完全隔离。

**B 组 · 需用户授权的正向写链路自检**（会写 `ops.audit` 审计行；只在用户批准后做）：

- `run_smoke`（只发 HTTP GET、最温和）：POST `{"verb":"run_smoke","namespace":"qa-selftest","reason":"<工单号：自检>","url":"http://grafana.192.168.0.102.nip.io/login"}` → 期望 HTTP 200、`status=ok`，审计新增 1 行 `ok`。
- `create_env` + `destroy_env` 闭环（只动 `env_` 前缀 PG 库；`destroy_env` 显式指向本轮新建的空测试 namespace 以删除 0 个 K8s 对象）：
  1. 取唯一 `env` 名（如 `selftest<MMddHHmm>`，须满足 `^[a-z0-9][a-z0-9-]{1,30}$`，对应库名 `env_<...>`），先在 PG 只读确认不存在同名库；
  2. 调 `create_env`（`env` 同上，`ttl_seconds: 900`）→ 断言 `status=ok`；
  3. **如需测试 K8s 标签清理**，工作负载也必须由本轮建在**专属测试 namespace** 并打 `tellurion.dev/env=<该env>` 标签（建 namespace 本身不在网关能力内，且测试后由本轮自行清理）；否则**不要为测试而往共享 `qa` 塞带标签的 Deployment**；
  4. 调 `destroy_env`：**必须显式指定 `namespace`，且这个 namespace 必须真实存在**（`verbs.go` L335–348 顺序固定为：先删库 → 再 `kubectl -n <ns> delete ... --ignore-not-found` → 最后 `ClearLease` 清租约）：
     - ⚠️ **namespace 不存在的部分执行陷阱**：`kubectl delete` 对不存在的 namespace 会报 `namespaces "<ns>" not found` 并以非零码退出 → `destroy_env` 返回 502 `execution_failed`，**但第 ① 步数据库已经删掉、且第 ③ 步 `ClearLease` 没执行 → 留下一条孤儿租约**（之后 reaper 扫到它再 `DropDatabase IF EXISTS` 虽幂等，但平白制造 `failed` 审计与排障噪音）。
     - 干净做法：用一个**真实存在的测试 namespace**（若是 `qa`，执行前必须先用只读命令 `kubectl -n qa get deploy,svc,cm -l tellurion.dev/env=<env>` 确认输出为空——即除 `No resources found` 外无任何资源），且 `env` 为全环境没人用过的唯一值，这样 K8s 匹配数为 0、`ClearLease` 正常执行，整个调用返回 `ok`。
  5. 验证 PG 中 `env_<...>` 库已消失、`ops.env_lease` 无该 `env` 行、`ops.audit` 对应两行动作均为 `status='ok'`。

`restart_pods`（对共享 `qa`）、`gitops_patch`/`gitops_revert`（开 PR 写 GitHub）、`silence_alert`（当前未配置必失败）**不属于日常自检项**，只在明确业务需要并经批准后执行。

四个「改坏 → 变红」的代码护栏验证（只在本机 `%TEMP%` 副本或独立 worktree 里改代码跑 `go test ./cmd/qa-ops` 做，不在共享 worktree 做）：副本上界放宽为 `>=`、审计失败改为忽略、`create_env` 回退改为不删库、`rollout status` 改成 `rollout pause`（与 §7 对应）。

### 8.6 完成判据

- **A 组零副作用自检**：`healthz` 200，A1=401、A2=403、A3=400 全部断言成立；事后只读查询 `ops.audit` 总行数与自检前一致（证明没有写审计、没有执行动作）。
- **B 组（若获授权执行）**：被授权的动词返回 HTTP 200 且 `status='ok'`，`ops.audit` 对应行 `status='ok'`，无 `started` 滞留，临时库/租约/临时标签负载全部清理干净。
- **安全红线未触碰**：生产 `ops.audit` 未被改名/删表/清行；未重启共享 `qa` 下非本轮目标 Pod；未推未经评审的 GitOps PR；token、DSN、kubeconfig 未出现在本地终端/证据/提交文件里。
- 如需把网关从 nohup 迁移到 systemd 常驻，属于单独运维变更：先在隔离窗口获批执行，验收 `systemctl --user status qa-ops` active、旧 nohup 进程已退出、`healthz` 200 且 `systemctl --user is-enabled` 无冲突，再回写 §1.1 实况。