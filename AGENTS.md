<!-- agents: scope=. parent= -->
# AGENTS.md

本文件是地图，不是手册。**阶段、顺序、门记录、交付物的唯一事实源是
`.harness/workflow/flow.json`**——本文件不抄阶段表。流程正文在
`.harness/workflow/README.md`，Go 规范与规则↔断言对照在 `.harness/specs/standards.md`，
状态在 `.harness/{deliverables,tasks,memory}/`。产品使命与取舍见 `MISSION.md`。

## 命令

```bash
just build            # go build（版本注入）
just test             # go test ./...
just race             # go test -race ./...（CI 同款）
just check            # verify 全量；0 ERROR 才可交付（pre-commit 自动跑）
just check-json       # 原始 JSON 输出
just check-strict     # 示例数据按 ERROR 判：交付前跑这条
just check-test       # 慢 scope 强入口：check + race + vet + lint
just fix              # 只修派生数据（代码索引 + INDEX.md），修完自动重跑
just evidence         # 跑真实工具链，写 impl.json / test.json（带 commit 与 at）
just selftest         # 反向测试：每个注册 scope 至少一条违规样本 + 提交消息检查
just init             # 装钩子：core.hooksPath → .harness/git-hooks（一次）
just round            # 行为级环比：HEAD~1 与本轮的 ERROR 计数
just retro            # 复盘事实底板：先有数字，再写复盘
just retro-check      # 复盘三栏与工单表校验
```

提交消息按 Conventional Commits 1.0.0：`<type>[(scope)][!]: <描述>`，type ∈
feat/fix/docs/style/refactor/perf/test/build/ci/chore/revert。由 `commit-msg` 钩子判。

`--fix` 只动派生数据——重新生成一遍就能复原的东西。写证据、选版本、补理由一律不修：
脚本代劳等于伪造。

## 阶段路由

阶段列表、顺序、门记录文件名、每阶段交付物：读 `.harness/workflow/flow.json`。
结果状态机：`.harness/workflow/transitions.json`；门记录必填字段与账本位置：
`.harness/workflow/contract.json`。

已注册 scope（`just check` 真的会跑）：`scope=gates` `scope=conf` `scope=contract`
`scope=design` `scope=docs` `scope=impl` `scope=test` `scope=review` `scope=release`
`scope=notes` `scope=worktree` `scope=runtime` `scope=layout`；跨阶段 `scope=baseline`。
没有未上线的 scope 了：`scopes_todo` 为空。

## 硬规则

每条规则要么有 scope 断言，要么标「无断言」并写强度来源。

1. 不得跳阶：前序阶段为 `reject` 或缺失时，后续不得为 `pass`/`conditional`。`scope=gates`
2. 门记录字段取自 `workflow/contract.json`；`stage` 与 `process_version` 必须与
   `flow.json` 一致；`flow.json` 的 scopes 必须是 verify 真注册的 scope；硬规则编号连续。`scope=gates`
3. `pass`/`conditional` 必须有证据；`conditional` 必须有未过期例外。`scope=gates`
4. `flow.json` 声明的每个交付物必须真实存在。`scope=gates`
5. 接口必须声明方法、路径、请求、响应、错误码、幂等性；验收必须可测
   （given_when_then 或 measure）。`scope=contract`
6. NFR 至少覆盖 performance / observability / compatibility，每项有指标或验证方法。`scope=contract`
7. 方案必须写清包职责、依赖无环、每个决策的被否方案、失败模式（检测 + 缓解）。`scope=design`
8. 模块根有 `go.mod` 且 go 版本达标；`replace` 不指本地路径；`cmd/` 下只准 `package main`；
   导出符号 doc 注释以名字开头；同一类型不混用指针/值 receiver；`main.go` 不超
   `main_max_lines`。`scope=layout`
9. 接口方法数不超 `max_interface_methods`。`scope=layout`
10. 库代码（非 `package main`）不许 `panic`、`log.Fatal`、`os.Exit`，不许自造
    `context.Background()`。`scope=runtime`
11. 包装错误必须 `%w`；`if err != nil` 后直接 `return nil` 视为吞错（回调入参 `err`
    返回 `nil` 是「跳过这一项」，不算）；错误串不大写开头、不带结尾标点。`scope=runtime`
12. `build`/`vet`/`lint` 证据必须 `pass` 且 `commit` = 当前 HEAD；源码不许 CRLF、
    行尾空白、空格缩进；标准库 import 在前。`scope=impl`
13. 每个非 main 包必须有 `_test.go`；覆盖率与 `-race` 按 `config.json`。`scope=test`
14. MR 行数与评审人数按 `config.json`；作者不得自批；意见必须闭环。`scope=review`
15. 发布：`tag` 必须是 `v<version>`；回滚三要素齐全。`scope=release`
16. `tasks/board.json` 的 `stage`/`status` 必须在枚举内；`memory/lessons.md` 每条有
    现象/根因/断言三段；`codebase-guide/index.json` 由脚本生成，人手改即 ERROR。`scope=gates`
17. 钩子只有一份实现：`.harness/git-hooks/` 脚本必须有执行位。`scope=gates`
18. 提交消息符合 Conventional Commits。`scope=gates`
19. 基线与豁免：老账记 `.harness/baseline.txt`（四列，**首版为空**），豁免记
    `.harness/accepted.json`（理由+负责人+复查日期）；两者总数只减不增；豁免过期即 ERROR。`scope=baseline`
20. 决策笔记：`specs/notes/{proposed,implemented,rejected}/` 每篇必须被文档引用，
    且 `status:` 与所在目录一致（换状态用 `git mv`）。`scope=notes`
21. 证据时效：`impl.json`/`test.json` 的 `at` 必须 ISO 8601、`commit` = 当前 HEAD。`scope=impl`
22. 一个任务一棵树：`just task-new TASK=ID` / `just task-done TASK=ID`；`done` 不许留树。`scope=worktree`
23. 当前实现类文档（`AGENTS.md` `ARCHITECTURE.md` `MISSION.md` `docs/developer/`）点名的仓库
    路径必须真实存在；自称 Current implementation 的文档必须有可解析的 Verification basis，
    90 天 WARN、180 天 ERROR。`scope=docs`
24. discovery 块 `.harness/INDEX.md` 由 `.harness/scripts/gen_index.py` 生成，与现场重算的字节
    不一致即 ERROR（手改即漂移）；`config.json` 的 `rules_version` 满 60 天 WARN、90 天 ERROR；
    `skills/` ↔ `.harness/workflow/skills.declared.yaml` 双向对账，多一个少一个都是 ERROR。`scope=gates`

## 人判项（无断言）

机器判不了的，由 owner 在门记录签字；强度来源是人工评审与 mission 文档：

- 需求是否真实解决用户问题（MISSION.md 优先级 1–5 的取舍）。
- 方案取舍是否站得住；是否违背 non-goals（不加托管平台 / 插件运行时 / 遥测）。
- 代码可读性；核心循环是否保持 policy-free（`internal/agent` 不认配置、会话、UI、厂商）。
- 文档漂移的语义判断（`scope=docs` 只机检路径与 basis 形状，「说对了吗」是人判）。

## 目录地图

```text
AGENTS.md                本文件（地图）          MISSION.md      使命、优先级、non-goals
ARCHITECTURE.md          系统现状（自称 Current，受 scope=docs 对账）
justfile                 统一命令入口（含 harness 命令）
cmd/thooh/                 composition root（装配与产品策略只在这）
internal/                agent 核心循环 / llm provider / tools / approval / tui / subagent +
                         config session skills projectctx workflow compact auth atomicfile logx profile workspace
                         mcp MCP 客户端（决策笔记 specs/notes/proposed/mcp-client.md）
docs/                    developer/ 现状文档；design/ 与 parallel-* 历史设计（不对账）
website/                 Astro 文档站（独立项目，不进二进制）
scripts/                 performance.sh / sandbox.sh
skills/                  可安装流程（声明账本 .harness/workflow/skills.declared.yaml，尚未启用）
tests/                   harness 反向测试（reverse.py / commit_msg.py）
.harness/                工程层：workflow specs scripts git-hooks tasks memory codebase-guide
                         stack-templates deliverables + config.json baseline.txt accepted.json INDEX.md
.github/workflows/       CI（规则 8/13 的实际载体）
```

## 开工四步

1. 读 `MISSION.md` 与本文件；改动涉及行为时读对应 `docs/developer/*.md`。
2. 确认 `git status` 干净（本轮计划内改动除外）。
3. 跑 `just check` 记录改前基准（错误计数原样记下）。
4. 一次一类改动；每步落痕进 `tasks/board.json` 或 `memory/`。

## 证据规则

结论 = 命令 + 退出码 + 完整输出。「修好了」不算结论。

## 评审与复盘

- 一轮 = 一次提交：`just round` 拿 `HEAD~1` 检出到临时树跑同一批断言，与本轮比 ERROR 计数。
  计数上升就是本轮新加的欠，说不出原因不许交付。
- `just retro` 先算数字底板（verify 计数 / 反向用例数 / 环比），复盘正文只许写在数字上；
  `just retro-check` 判形状：拦到 / 工单 / 复检三栏齐不齐、整轮没拦到的规则有没有给结论。
- 门记录与证据目前仍是模板示例（`EXAMPLE001` WARN 逐条点名）。**真实交付前跑
  `just check-strict`**：示例数据在 strict 下是 ERROR——「看起来做完了」与「做完了」的差别就在这。

## 维护本文件

- 新增硬规则：同批在 `scopes/` 加断言并注册进 `registry.py`，或在「人判项/强度来源」写明；不许只写规则。
- 上线 TODO 的 scope：先修到 0 违规再注册（一次一个 scope，加完立刻 `just check` + 反向样本）。
- 改阈值：先改 `.harness/config.json`，再改本文件与 `.harness/specs/standards.md`，跑 `just check`。
- 改阶段/产物：先改 `flow.json`，再改门记录与对应 scope。
- 改索引：跑 `just fix`，不手改 `codebase-guide/index.json` 与 `INDEX.md`（两者都是派生物，手改即 ERROR）。
- 本文件行数硬上限 150，由 `scope=gates` 断言。
