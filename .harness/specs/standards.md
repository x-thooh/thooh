# Go 工程规范（可机检部分）

每条规范对应一个 scope 代码；改规范必须同批改断言，否则这条规范会静默失效。
「来源」列写的是这条规范的权威出处——**没有出处的规范就是个人偏好，得标「本项目」并给理由**。

| 标记 | 出处 |
| --- | --- |
| `EG` | [Effective Go](https://go.dev/doc/effective_go) |
| `CR` | [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments) |
| `UB` | [Uber Go Style Guide](https://github.com/uber-go/guide/blob/master/style.md) |
| `PL` | [golang-standards/project-layout](https://github.com/golang-standards/project-layout) |
| `CC` | [Conventional Commits 1.0.0](https://www.conventionalcommits.org/en/v1.0.0/) |
| `GL` | [golangci-lint 配置](https://golangci-lint.run/docs/configuration/file/) |
| `LH` | [lefthook 配置](https://lefthook.dev/configuration/) |

## 模块与包边界

| 规范 | 判据 | 代码 | 来源 |
| --- | --- | --- | --- |
| 模块根有 `go.mod`，`go` 版本不低于阈值 | `go_version_min` | `LAY001` `LAY002` | `PL` + 本项目阈值 |
| 不许 `replace` 指向本地路径 | `=> ./`、`=> ../` | `LAY003` | 本项目：本地路径让构建不可复现 |
| 入口只在 `cmd/<服务>/main.go`，只做装配 | 行数 ≤ `main_max_lines` | `LAY004` | `PL`（cmd）+ 本项目阈值 |
| 业务代码不进 `cmd/` | `cmd/` 下必须 `package main` | `LAY005` | `PL` |
| 导出符号有 doc 注释，首行以符号名开头 | 紧邻 `// Name ...` | `LAY006` | `CR` Doc Comments / `EG` |
| doc 注释以句号结尾 | 末行 `.` 或 `。` | `LAY012`（WARN） | `CR` Comment Sentences |
| 接口小 | 方法数 ≤ `max_interface_methods` | `LAY007`（WARN） | `CR` Interfaces + 本项目阈值 |
| receiver 不用 `this`/`self`/`me`，同类型一个名字 | `func (c *T)` 聚合后判 | `LAY008` | `CR` Receiver Names |
| 同一类型不混用指针/值 receiver | 按类型聚合 | `LAY009` | `CR` Receiver Type |
| 包注释紧贴 `package` 子句 | 中间无空行 | `LAY010` | `CR` Package Comments |
| 不要 `src/` 目录 | 存在即报 | `LAY011` | `PL` Directories You Shouldn't Have |

包边界怎么定：**按变化原因分，不按技术层分**。`internal/order` 变是因为业务规则变；
`internal/httpapi` 变是因为协议变。两者混在一起时，协议改动会牵动业务测试。

## 错误处理

| 规范 | 判据 | 代码 | 来源 |
| --- | --- | --- | --- |
| 库代码不 `panic` | 非 main 包出现 `panic(` | `RUNT001` | `UB` Don't Panic |
| 库代码不退出进程 | `log.Fatal(`、`os.Exit(` | `RUNT002` | `UB` Exit in Main |
| 包装保留错误链 | `fmt.Errorf` 带 err 必须带 `%w` | `RUNT003` | `UB` Errors |
| 不吞错 | `if err != nil { return nil }` | `RUNT004` | 本项目：`CR` Indent Error Flow 只管缩进，不管吞 |
| 错误串不大写开头、不带结尾标点 | 首词全大写（HTTP/URL）放行 | `RUNT008` | `CR` Error Strings |
| 包级错误变量用 `Err`/`err` 前缀 | `var ErrFoo = errors.New` | `RUNT009` | `UB` Error Naming |
| 自定义错误类型以 `Error` 结尾 | `func (e *X) Error() string` | `RUNT009` | `UB` Error Naming |
| 库代码不写 `func init()` | 非 main 包 | `RUNT010` | `UB` Avoid `init()` |
| 可判定的错误用 sentinel | `errors.New` + `errors.Is` | 人判 | `UB` Error Naming |

判定链：**能 `errors.Is` 判的才是契约，字符串匹配不是**。对外错误码在 `httpapi` 层映射，
不要让 HTTP 状态码渗进 `internal/order`。

`RUNT008` 的理由是错误串会被拼进别的消息：`log.Printf("Reading %s: %v", name, err)`
不该在句中冒出大写。`RUNT010` 的理由是 `init()` 的执行顺序由包依赖图决定，
测试没法重排它——显式构造函数可以。

## 并发与 context

| 规范 | 判据 | 代码 | 来源 |
| --- | --- | --- | --- |
| 库代码不自造 context | `context.Background()` / `TODO()` | `RUNT005` | `CR` Contexts |
| goroutine 有收敛路径 | 同文件有 WaitGroup/errgroup/channel | `RUNT007`（WARN） | 本项目 |
| 不用 Sleep 当同步 | `time.Sleep(` | `RUNT006`（WARN） | 本项目 |
| `ctx` 作首参并透传 | 人工核对 | 人判 | `CR` Contexts |

`context.Background()` 只允许出现在 `main` 和测试里。库函数拿到 ctx 就往下传，
不要在中途换成 Background——那会让超时和取消在最需要的地方失效。

判定口径：`RUNT001`/`RUNT002`/`RUNT005`/`RUNT006`/`IMP004` 比对的是**剥掉注释、
又把字面量内容抹掉**之后的那一行——`var _ = "库代码不许 panic(见规范"` 是文案，不是调用。
`RUNT008` 反过来要读字面量原文，它判的正是文案本身。两种口径不能混用：混用的后果是
合规代码被判红，而正对照（合规样本）照样绿。守这条的是 `tests/reverse.py` 的 `clean_case`。

`RUNT003` 只看 `fmt.Errorf(...)` 自己的实参：整行里的 `err` 可能是外层结构体字段
（`errorBlock{err: fmt.Errorf("...", cmd)}`），那不是被包装的错误。
`RUNT004` 只判函数自己产生的 `err`：`err` 是回调入参时（`filepath.WalkDir` 的 visitor），
返回 `nil` 是文档写明的「跳过这一项」，不是把本地操作的失败丢掉。

## 测试

| 规范 | 判据 | 代码 | 来源 |
| --- | --- | --- | --- |
| 每个非 main 包有测试 | 目录内有 `_test.go` | `TST001` | 本项目 |
| 覆盖率达标 | `coverage.total_min` / `core_min` | `TST002` | 本项目阈值 |
| 并发安全 | `go test -race` = pass | `TST004` | `EG`（`-race` 是标准做法） |
| 性能不退化 | benchmark 超基线 20% | `TST003` | 本项目阈值 |
| 不静默跳过 | `t.Skip()` / `t.SkipNow()` 无参数 | `TST005`（WARN） | 本项目 |
| 测试不用 Sleep | `time.Sleep(` | `TST006`（WARN） | 本项目 |
| 证据对应当前提交 | `test.json` 的 `commit` = 当前 HEAD | `TST007` | 本项目 |
| 证据缺失按环境未就绪分档 | `test.json` 不存在：默认 WARN、`--strict` ERROR | `TST008` | 本项目 + gate-rollout §3 |

覆盖率统计范围由 `config.json` 的 `coverage.include` 决定（本例 `["internal"]`）；`cmd/` 只做装配，
计入总数会把「入口薄」这条规则变成惩罚。`coverage.core_packages` 指定承载业务规则的包
（本例 `["internal/agent", "internal/llm"]`），`core` 是这些包的加权平均，不是全仓平均。

表驱动测试的判据是「失败时能一眼看出是哪个 case」：`t.Run(tc.name, ...)` + `t.Fatalf` 带输入与期望。

## 源码卫生

| 规范 | 判据 | 代码 | 来源 |
| --- | --- | --- | --- |
| 构建/静态检查通过 | `build`/`vet`/`lint` = pass | `IMP001` | 本项目 + `GL` |
| 缩进用 tab、行尾无空白、LF | 逐行扫描 | `IMP002` | `EG` Formatting（gofmt） |
| import 分组：标准库单独第一组 | 首段带点即第三方 | `IMP005` | `CR` Imports |
| 单文件不过长 | `max_file_lines` | `IMP003`（WARN） | 本项目 |
| TODO 有主 | `TODO(name):` | `IMP004`（WARN） | 本项目 |
| 证据对应当前提交 | `impl.json` 的 `commit` = 当前 HEAD | `IMP006` | 本项目 |
| 证据缺失按环境未就绪分档 | `impl.json` 不存在：默认 WARN、`--strict` ERROR | `IMP007` | 本项目 + gate-rollout §3 |

`IMP005` 只判路径形状：`github.com/x/y` 首段带点 ⇒ 第三方，`net/http` 不带点 ⇒ 标准库。
`goimports` 会替你排，但它没被跑过的时候总得有人看出来。

## 提交消息（Conventional Commits 1.0.0）

由 `.harness/scripts/check_commit.py` 判，挂在 `commit-msg` 钩子上；条文号对应 `CC` 原文。

| 规范 | 条文 | 代码 |
| --- | --- | --- |
| `type[(scope)][!]: 描述` | #1 | `CM001` |
| type 必须是已知 noun（allowlist） | #2 #14 | `CM002` |
| description 与 body 之间空一行 | #6 | `CM003` |
| `BREAKING CHANGE` 全大写 | #12 #16 | `CM004` |
| 首行 ≤ 72 字 | 本项目（git 惯例） | `CM005` |

不判的：描述写得好不好、body 讲清没讲清——那是人的事，机器判不了就别假装判。

## 流程与状态层断言

上一节判 Go 代码，这一节判 harness 自己：流程文件、门记录、账本、派生索引。规则出处是
`.harness/workflow/flow.json`（阶段唯一事实源）与 `contract.json`（字段唯一事实源），
阈值在 `.harness/config.json`。逐个点名，不写「GATE001–011」这种范围——范围是免责声明，
中间那条断了没人报。

### 配置与契约（`conf` / `contract`）

| 规范 | 判据 | 代码 |
| --- | --- | --- |
| 根配置读得动 | `config.json` 缺失或不是 JSON：阈值判不了，不按通过处理 | `CFG001` |
| 配置键必须被认识 | 未知键即 ERROR：静默忽略等于把一整条扫描关掉 | `CONF001` |
| `go_src` 指向真实模块根 | 该目录下找不到 `go.mod` 即 ERROR | `CONF002` |
| 契约三块齐全 | `interfaces` / `acceptance` / `nfr` 缺任一块 | `CTR001` |
| 接口声明六要素 | `method` 在枚举内、`path`、`request`、`response`、`errors` 非空、`idempotent` | `CTR002` |
| 验收可测 | 每条有 `id`，且带 `given_when_then` 或 `measure` | `CTR003` |
| NFR 覆盖三类 | performance / observability / compatibility 每项有指标或验证方法 | `CTR004` |

### 方案（`design`）

| 规范 | 判据 | 代码 |
| --- | --- | --- |
| 包职责写明 | `packages` 条目是对象、有 `name` 与 `responsibility`、不重复声明 | `DES001` |
| 依赖不越界、无环 | 每条依赖必须指向已声明的包；检出环即 ERROR | `DES002` |
| 每个决策写被否方案 | `decisions` 非空，条目有 `rejected` | `DES003` |
| 失败模式可检测 | `failure_modes` 非空，条目有检测手段与缓解措施 | `DES004` |

### 门记录与状态（`gates`）

| 规范 | 判据 | 代码 |
| --- | --- | --- |
| `flow.json` 自洽 | 有 `version` 与 `stages`；id 与 gate 文件名不重复；`order` 是 1..N 连续；声明的 scope 已在 verify 注册 | `GATE001` |
| 入口是地图 | `AGENTS.md` 存在、每条规则带 `scope=` 指针、已注册 scope 全被路由、目录地图与相对链接指向真实路径、硬规则编号连续、行数不超上限 | `GATE002` |
| 门记录字段来自契约 | 必填字段取自 `contract.json`；`stage` 与 `process_version` 对齐 `flow.json`；`result` 在枚举内 | `GATE003` |
| 不许跳阶；例外要盖章 | 前序为 `reject` 或缺失时后续不得 `pass`/`conditional`；`exceptions` 条目形状合法 | `GATE004` |
| 结论要有证据 | `pass`/`conditional` 必须带证据；`conditional` 必须有未过期例外 | `GATE003` |
| 账本可追 | `changes.json` / `exceptions.json` 是数组且 id 不重复；契约变更的 `notified` 至少含上下游两方 | `GATE005` |
| 声明的交付物必须存在 | `flow.json` 里某阶段写了文件而磁盘上没有；`impl.json` / `test.json` 除外，它们的缺失归 `IMP007` / `TST008` | `GATE006` |
| 看板与教训 | task 的 `origin`/`status` 在枚举内、`updated` 是 YYYY-MM-DD、`stage` 在 `flow.json` 内（只有 `origin=reflect` 允许 `-`）；`memory/lessons.md` 存在 | `GATE007` |
| 钩子只有一份实现 | `git-hooks/` 存在、有脚本、每个脚本有执行位；`lefthook.yml` 的 job 只许委托给脚本，且与钩子一一对应 | `GATE008` |
| 规范表不许写空头断言 | `.harness/specs/standards.md` 存在；表里引用的 code 必须有 scope 真的产出它 | `GATE009` |
| 派生索引不许手改 | `.harness/INDEX.md` 与现场重算的字节不一致（或生成器导不进来） | `GATE010` |
| 规则集有保质期 | `rules_version` 是 YYYY-MM-DD；满 60 天 WARN、90 天 ERROR | `GATE011` |
| 代码索引与磁盘一致 | `codebase-guide/index.json` 缺失、解析失败或与磁盘不符 | `GUIDE001` |
| 技能双向对账（声明侧） | `skills.declared.yaml` 必须有 `declared:` 键（缺键会让对账恒真）；声明了但 `skills/<名>/SKILL.md` 不存在 | `SKL001` |
| 技能双向对账（磁盘侧） | `skills/` 下有目录却没写进声明账本；或目录里没有 `SKILL.md` | `SKL002` |

### 文档、笔记、评审、发布、账本（`docs` / `notes` / `review` / `release` / `baseline`）

| 规范 | 判据 | 代码 | 来源 |
| --- | --- | --- | --- |
| 扫描面不许为空 | 当前实现类文档一篇都没找到——扫到 0 个样本和全绿长得一样 | `DOC100` | 本项目（坑 #11） |
| 文档点名的路径要真实 | `AGENTS.md` / `ARCHITECTURE.md` / `MISSION.md` / `docs/developer/` 里的仓库路径在磁盘上不存在 | `DOC101` | 本项目 |
| 自称 current 就要有依据 | 没有可解析的 Verification basis，或其 `commit` 不在 git 历史里 | `DOC102` | 本项目 |
| 文档时效 | Verification basis 满 90 天 WARN、180 天 ERROR | `DOC103` | 本项目（限时而非禁止） |
| 笔记可读得到 | 文件读不动，或没有任何文档引用它（孤儿笔记） | `NTS001` | 本项目 |
| 状态是位置 | 头五行缺 `status:`，或 `status:` 与所在目录不一致 | `NTS002` | 本项目 |
| 评审要有对象与字段 | `mrs` 非空、条目有 `id`/`author`/`approvals`/`comments`；行数与 `oversize_approved` 一致 | `REV001` | 本项目 |
| 作者不得自批 | `author` 出现在 `approvals` 里 | `REV002` | 本项目 |
| 评审人数与签字 | 评审人数低于 `review.min_reviewers`，或评审人未签字 | `REV003` | 本项目阈值 |
| 意见必须闭环 | 没有意见（WARN），或条目形状不对、`status` 未 closed | `REV004` | 本项目 |
| 发布标记与环境 | `tag` = `v<version>`；`env` 在枚举内 | `REL001` | 本项目 |
| 回滚三要素 | `rollback` 有 `trigger` / `command` / `owner` | `REL002` | 本项目 |
| 冒烟要全绿 | `smoke` 有 total 与 passed；用例数不低于 `release.smoke_min_total`；未全绿不许放量 | `REL003` | 本项目阈值 |
| 观察窗达标 | 窗口不小于 `observe_min_window_min`；错误率与 p99 不超阈值 | `REL004` | 本项目阈值 |
| 放量显式声明 | `gray` 存在，`percent` ∈ (0, 100]，`duration_min` 为正 | `REL005` | 本项目 |
| 账本四列 | `baseline.txt` 每行「域<TAB>路径<TAB>指纹<TAB>条数」；豁免必须有 reason + owner + review_by（YYYY-MM-DD） | `BASE011` | 本项目 |
| 豁免有保质期 | `review_by` 过期未续或未移除 | `BASE012` | 本项目 |
| 总数只减不增 | 账本条数比 HEAD 里的旧账多；没有旧账可比记 WARN 不冒充通过 | `BASE013` | 本项目 |
| 账本比现状多 | 老账已修掉一部分：提示刷新，并要先把前后条数记进 `memory/decisions.md` | `BASE014` | 本项目 |
| 一个任务一棵树 | `done` 却留着树（WT001）；树开了但任务还是 `todo`（WT002） | `WT001` `WT002` | 本项目 |

`GATE009` 判的是「文档 → 代码」一个方向：表里写了个不存在的 code 会报，表里漏写一条真实存在的
code 不会。所以这张表的完整性是人判项——改断言时同批改表，与 AGENTS.md「维护本文件」同一条纪律。

## 工具层：各管一件事

**重叠是故意的，代替是不允许的。** 同一件事在两层各判一次，比「以为有人在判」安全。

| 层 | 入口 | 依赖 | 判什么 |
| --- | --- | --- | --- |
| 词法层 | `just check` → `verify.py` | 只要 `python3` | 文件形状、JSON 契约、正则可见的调用与字面量 |
| 交付层 | `just check-strict` → `verify.py --strict` | 只要 `python3` | 同上，但示例数据与缺失的工具链证据按 ERROR 处理 |
| 构建与测试层 | `just evidence` → `build/vet/test -race/cover/bench` + `golangci-lint` | Go 工具链 + golangci-lint | 编译、静态检查、并发安全、覆盖率、benchmark；全部 exit 0 才写 `impl.json` / `test.json` |
| 类型层 | `just lint` → `golangci-lint` | Go 工具链 + golangci-lint | 需要类型信息的：`errcheck` `unused` `unparam` `errorlint` `revive` |
| 钩子层 | `just init` | git | 什么时候跑 |
| 消息层 | `commit-msg` → `check_commit.py` | 只要 `python3` | `CC` 的条文 |

分工的关键一条：`IMP001` / `TST002` / `TST004` 要求证据里写 `pass`——**verify.py 只判「写了 pass」，
`just evidence` 跑真实命令产证据**。前者零依赖，任何机器（含 CI 的 gate job，不装 Go）都能跑；
后者要工具链，跑在 sample job 里。证据带 `commit`，`IMP006` / `TST007` 在 verify 侧校验它等于
当前 HEAD：改了代码不重跑，证据就过期。

`IMP007` / `TST008` 是这条分工的背面：证据文件本身不入库（它绑定生成时的 HEAD，入库即每次提交都过期），
所以干净 clone 里它必然缺。缺文件在默认模式只报一条 WARN 并附 `just evidence` 提示，`--strict` 才升
ERROR——环境未就绪不记成欠账，否则没装工具链的机器天天红，而天天红训练出来的是 `--no-verify`。

改 `.golangci.yml` 的启用项或阈值，同批改这一节——否则这张表就是过期的说明书。

钩子只有一份实现（`.harness/git-hooks/`）。`lefthook.yml` 是可选的调度层，每条 job 都只是
`sh .harness/git-hooks/<hook>`，不内联任何检查：在 YAML 里再抄一遍命令，等于给门禁开第二份定义，
改一处就漂一处。两套只装一套——`core.hooksPath` 一旦设置，git 就只看那个目录，lefthook 写进
`.git/hooks/` 的转发脚本永远不会被调用（`GATE008` 守这一条，也守钩子文件的执行位：
没有执行位 git 会静默跳过，装了但没跑比没装更危险）。

## 读过但没采纳的

有出处的规范不等于都该抄。以下是读过之后决定不采纳的，理由写在这儿，免得下次重新讨论：

| 出处 | 内容 | 为什么不采纳 |
| --- | --- | --- |
| `universal-dev-standards` | 每份标准配一套 `.ai.yaml` 机器可读版（141 份） | 两套格式要靠 hash 同步，同步本身就是新的漂移源。本模板用「一份规范 + 一条断言」，断言跑起来就是机器可读版 |
| `universal-dev-standards` | 「注册式偏离」：未登记的偏离报错，登记过的带理由与跟踪号告警，**条目开始一致也是错** | 前两条已实现（`exceptions.json` + `oversize_approved`）。第三条暂不实现：现在没有会「自动一致」的例外，加了就是空断言 |
| `lefthook` | `remotes` / `extends`：从远端拉共享钩子配置 | 钩子实现只在 `git-hooks/` 一处。从远端拉配置 = 引入第二个事实源 |
| `golangci-lint` | 自定义 linter 插件 | 要编译插件，`verify.py` 保持零依赖这条就破了 |

## 为什么这些能机检、那些不能

机检只认**词法可见的形状**：调用了什么、返回了什么、文件里有没有某行。判不了的是
「这个抽象是否合理」「这个错误码语义对不对」——所以后者进 `AGENTS.md` 的「人判项」，
由门记录签字，而不是假装有断言。
