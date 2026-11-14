# 决策记录（全仓级）

只放 `scope: *` 的决策。模块级决策进 `.harness/specs/`，用 `scope` 字段标归属。
每条带 `written_by` / `version` / `supersedes` / `status`。作废不删。

## D-1 harness 契约六问（bootstrap 批次）

- 决策：
  1. 记忆放 `.harness/memory/`（decisions.md + lessons.md），docs/ 只留人读的教程与规格。
  2. 覆盖模型：只写根 `AGENTS.md` 一份；子目录入口仅在规则真有差异时创建。
  3. git 入库：`.harness/` 的 config / scripts / workflow / specs / memory / baseline /
     accepted / stack-templates 入库；`deliverables/`（门记录与证据）与 `memory/trace/` 不入库。
  4. 脚本权限：仅派生数据可 `--fix`（索引重生成、gofmt 类机械格式化）；写证据、选版本、
     补理由一律只报告。
  5. 存量欠账：零基线——首版 `baseline.txt` 为空；仓库当前无存量违规（gofmt/vet/test 全绿），
     无需记账豁免。
  6. 分期：一次做完（阶段 0–5 单批），批次内按影响面从小到大排序、每类单独提交。
- 为什么：使用者逐条确认（2026-10-29 会话）；第 2、6 问按保守默认记录。
- written_by: session 2026-10-29 / version: 1 / supersedes: — / status: active

## D-2 宿主加载实测（Qoder Desktop）

- 实测：仓库根建 `harness-probe/AGENTS.md`（标记 `PROBE-MARKER-7f3a-QODER-2026-10-29`），
  主会话从仓库根启动。结果两面：
  - 主会话在子代理触达 `harness-probe/` 后收到了该目录 AGENTS.md 的上下文注入（标记进了）；
  - 派生的子代理从仓库根启动时只注入根 AGENTS.md，未预注入子目录文件。
- 结论：宿主按「cwd 及祖先 + 会话触达的目录」解析 AGENTS.md，子目录入口不是死规则；
  但「少而广」原则仍成立——本仓库各目录硬规则无真实差异，故只写根一份。
- written_by: session 2026-10-29 / version: 1 / supersedes: — / status: active

## D-3 收编 CI 命令为本地门径

- 决策：`verify` 的 Go 工具链检查（build / test -race / vet / gofmt / golangci-lint）
  收编 `.github/workflows/ci.yml` 的同名命令，不另造检查；全量测试与 lint 登记为慢
  scope，pre-commit 默认跳过并明说跳过，强入口 `just check-test`。
- 为什么：CI 已在跑同一套命令，本地提前到提交前报；攒批进 pre-commit 会逼人用
  --no-verify，比没有门禁更坏。
- written_by: session 2026-10-29 / version: 1 / supersedes: — / status: active

## D-4 模板选型：go-dev-harness 裁剪

- 决策：以 `harness-bootstrap/templates/go-dev-harness` 为基底，只保留 bootstrap 即可
  守住的 scope；contract / release 等业务流 scope 写进断言表标 TODO，不在 verify 声明。
- 为什么：声明即承诺——上线起没执行过的 scope 比不标更坏。Thooh 当前最需要的是文档
  三边对账（已实测漂移过一次）与提交前回归，不是发布流程。
- written_by: session 2026-10-29 / version: 1 / supersedes: — / status: active

## D-5 go-dev-harness 的 stage 模型适配 Thooh

- 决策：保留模板六阶段（contract/design/impl/test/review/release），语义映射为 Thooh 的
  任务流：接任务→定契约、方案→设计、编码→实现、验证→测试、评审→评审、发版→release
  （GitHub tag + release.yml 已存在，语义成立）。
- 为什么：模板调度器与 gates scope 读 `flow.json` 为唯一事实源，改阶段名只改数据不改
  代码；Thooh 确有 tag 发布与 release workflow，六阶段无虚设。
- written_by: session 2026-10-29 / version: 1 / supersedes: — / status: active

## D-6 阈值按实测校准（影响面 ratchet）

- 决策：`main_max_lines` 80 → 800；`max_file_lines` 保持 400（WARN 级，现状 model.go 1438
  行等 5 个文件报警但不拦）。
- 为什么：模板假设「cmd 只装配、装配下沉 internal/」；Thooh 的 ARCHITECTURE.md 明确
  composition root 就在 `cmd/thooh`（mission：composition at the CLI boundary），779 行是
  设计事实不是欠账。断言保留 ratchet 作用：越过 800 即 ERROR。
- 代价：800 内膨胀不被机判，靠评审（人判项）。
- written_by: session 2026-10-29 / version: 1 / supersedes: — / status: active

## D-7 分批收紧：未注册的 scope 先记缺口，不注册（回填）

- 决策：`layout` 与 `runtime` 的实现留在 `.harness/scripts/scopes/`，但**不进**
  `registry.SCOPES`——未注册 = verify 不跑 = 入口不得当成已覆盖。注册前提：该域在本仓库
  0 违规，且配一条反向样本；一次只注册一个 scope，注册后立刻 `just check` + `just selftest`。
- 现状（2026-10-29 直接调用 scope 实测，非估算）：layout 158 条（LAY006 导出符号缺 doc 注释
  157、LAY009 receiver 类型混用 1）；runtime 0 条——同日已修到 0 并注册（见下方 version 2）。
- 为什么：一次铺满只会逼人把额度调到刚好不报，门禁从上线那天起就是装饰。未注册不等于删除：
  文件在、判据在；缺口挂在 `INDEX.md` 的 scopes_todo、`specs/standards.md` 的 TODO 列、
  `AGENTS.md` 第 8–11 条标明的真实强度来源，以及看板 T-203 / T-204。
- 回填说明：本条被 `registry.py`、`gen_index.py`、`INDEX.md` 三处引用，原文没落盘；
  内容按三处引用与上面的实测计数重建，未新增未发生的决定。
- version 2（2026-10-29）：`runtime` 已注册。修法：`skills.Defaults()` 改返回 error、
  回调入参 `err` 的 RUNT004 与 `fmt.Errorf` 实参的 RUNT003 收窄误报、`file_picker`/`provider`
  两处文案与吞错、google `part` receiver 统一为指针。反向样本补 2 条正向（RUNT003/RUNT004）
  + 2 条 clean（结构体字段 err、WalkDir 回调）。
- version 3（2026-10-29）：`layout` 也已注册，`scopes_todo` 清空。修法：30 个文件补 157 条
  导出符号 doc 注释（含接口实现方法），LAY009 的 `part` receiver 已在 version 2 统一为指针。
  反向样本补 LAY006 一条。至此 13 个 scope 全部上线。
- written_by: session 2026-10-29（回填） / version: 3 / supersedes: 2 / status: active

## D-8 示例证据（example: true）的处置

- 决策：`.harness/deliverables/` 不入库；`example: true` 是「模板占位，不是证据」的显式标记，
  `verify` normal 模式报 WARN、`--strict` 报 ERROR。`impl.json` / `test.json` 交给
  `just evidence` 跑真实工具链覆盖（它拒绝在示例配置上运行，避免示例被真数据悄悄盖住）；
  `contract.json` / `design.json` / `review.json` / `release.json` 与六份门记录保留占位，
  等第一个真实交付（有接口契约、有 MR、有 tag）时替换——**不拿假数据去掉这条 WARN**。
- 为什么：写证据、选版本、补理由不代劳，脚本代劳等于伪造。留下来的 EXAMPLE001 WARN 是
  可报告的欠账；把它们「清」成绿才是不可报告的。
- 代价：`just check` 常驻几条 EXAMPLE001 WARN（条数随真实证据的替换进度变化，不写死），
  需要人一眼分辨「占位」与「新欠」。
- version 2（2026-10-30）：**入库范围改判**——整目录不入库改成「只有 `impl.json` /
  `test.json` 不入库」（`.gitignore` 逐条点名，不再用目录级忽略）。理由：干净 clone 实测
  15 ERROR（GATE006 缺交付物 + GUIDE001 索引过期），因为门记录与 contract/design/review/release
  四份产物只躺在本地，checkout 出去就没有——「不入库」把证据和门记录一起漏掉了，而门记录是
  流程事实不是工具链证据。改判后同一 clone `just check` = 0 ERROR / 26 WARN（`2dbb63b`），
  `--strict` 仍报约 12 ERROR（示例占位 + 本机未生成证据），交付门口径不变。
  `impl.json` / `test.json` 继续排除：它们的 `commit` 必须等于当前 HEAD（IMP006 / TST007），
  入库即每次提交都过期。缺失改由 `load_evidence` 按「环境未就绪」分档报 WARN + fix 提示
  （IMP007 / TST008），不再由 GATE006 重复判——一个对象两套口径，交付门只认一处。
- written_by: session 2026-10-30 / version: 2 / supersedes: 1 / status: active
