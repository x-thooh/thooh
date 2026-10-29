# Harness index

> 本文件由 `scripts/gen_index.py` 生成，**禁手改**；手改即 GATE010。
> 下一步做什么看 `.harness/tasks/board.json`；这里只回答「哪些断言真的在跑、哪些还没人守」。

```yaml
# 不声明 conformance 级别：只借「声明即承诺」，不取累计分级
rules_version: 2026-10-29
scopes_live: [baseline, conf, contract, design, docs, gates, impl, layout, notes, release, review, runtime, test, worktree]
scopes_todo: []
skills_declared: []
unanchored_rules: 1
```

## scopes_todo 是什么

`scopes/` 里已有实现、但**没注册进 verify** 的域。未注册 = 不会跑 = 不许在入口当成已覆盖；
它们对应的规则在 `AGENTS.md` 里写明真实强度来源（CI 与人工评审）。注册的前提：先修到 0 违规，
并补一条反向样本。取舍见 `memory/decisions.md` D-7。

## 声明侧（人手维护）

skills_declared 的来源是 `.harness/workflow/skills.declared.yaml`；磁盘侧是 `skills/`。两侧对账由 `scope=gates`
判（SKL001 多声明 / SKL002 少装机）。

  （空）
