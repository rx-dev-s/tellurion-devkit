# 证据规范

原则：**证据由 runner 采集，agent 只读**。agent 自己写的「通过」不算证据。

## 1. 目录

```text
%TEMP%/v3runs/<run_id>/
├── report.md
├── report.json
├── trace/
│   └── commands.log          # 每条命令原文 + cwd + 起止时间 + exit code
├── evidence/
│   ├── fingerprint.json
│   ├── TP-G3-02/
│   │   ├── cmd.txt
│   │   ├── stdout.txt
│   │   ├── stderr.txt
│   │   ├── exit_code
│   │   └── junit.xml         # 有则放，没有就写 none
│   └── ...
└── patch.diff                # 仅 allow_code_change=true
```

`run_id` 格式：`YYYYMMDDTHHMMSSZ-<phase>-<short-sha>`。

## 2. 指纹（`fingerprint.json`，必填字段）

```json
{
  "base_sha": "…",
  "worktree_dirty": false,
  "go_version": "go1.26.11",
  "os": "windows/amd64",
  "plan_path": "<repo>/docs/test-plans/v3.yaml",
  "plan_sha256": "…",
  "phase": "G3",
  "env_kind": "temp-db",
  "dsn_database": "tellurion_test_<run_id>",
  "migration_version": 83,
  "stack_project": null,
  "started_at": "…",
  "finished_at": "…"
}
```

纪律：

- `plan_sha256` 用来证明「跑的是这份计划」，防止事后改计划配结果；
- `dsn_database` **只记库名**，绝不记口令；
- `worktree_dirty=true` 时，hermetic 腿的 `pass` 一律降为 `inconclusive`
  （工作区被改过，绿不可信 —— `tellurion:AGENTS.md` §8「推前的绿要在干净 checkout 里取」）。

## 3. 用例证据最小集

| 项 | 判据 |
|---|---|
| 命令 | 原文可复制，含 `-run` 与 `-tags` |
| 退出码 | 数字，不是「成功」 |
| 结果行 | 至少一条 `--- PASS:` / `--- FAIL:` 或等价的断言输出 |
| 环境相关 | temp-db 附库内原值（`SELECT` 输出）；stack 附状态码与响应体片段 |
| 变更面 | 若 `allow_code_change=true`，附 `patch.diff` 与 `git diff --stat` |

## 4. 三态与证据的对应

| 结论 | 允许的证据形态 |
|---|---|
| `pass` | 退出码 0 + 结果行 + oracle 判据成立的原值 |
| `fail` | 退出码非 0 + 失败断言原文 + 最小复现命令 |
| `inconclusive` | 环境证据（连接失败原文 / 端口占用 / 栈健康检查失败）+ 已完成的用例证据 |

禁止：`inconclusive` 只写一句「环境不行」而没有命令与输出。

## 5. 只追加不覆盖

同一 `run_id` 下重复执行同一用例时，用 `TP-xxx/attempt-2/` 子目录，不覆盖第一次。
报告只引用最后一次，但保留全部 attempt（用于识别 flaky）。

## 6. 证据与仓库的关系

- 临时目录里的证据**不进仓**；
- 进仓的只有：报告摘要（人审单 / `tellurion-docs:docs/reviews/`）与计划文件变更；
- 若某条证据需要长期保留（如真栈状态码 + 库内原值），按 `CORE-TEST-EVIDENCE-VERSIONED`
  的口径进 CI artifact，而不是贴进 markdown。
