# 流式链路测试报告

对象：`2784f52 feat(stream): 思考过程与回答边产生边输出` 之后的流式能力。
本文是**测试结论与欠账清单**，不是当前实现说明（实现见
`docs/developer/guides/providers.md` 与 `docs/developer/architecture.md`）。

所有结论都可用仓库内脚本复跑：

```bash
python3 tests/streaming/verify_captures.py   # 核对抓屏是否支撑下面每一条结论
./tests/streaming/scenarios.sh frames|cancel|steer|queue|retry|retry-answer|fallback|tool-turn
python3 tests/evidence_bench.py
go test ./internal/llm/... ./internal/agent/ ./internal/tui/
```

`verify_captures.py` 把下面「覆盖面」每一项结论写成断言（8 个场景 + 2 条块顺序，
共 10 项）：全 PASS 才返回 0，缺哪条标记会直接指出——结论不靠散文，靠一条命令。

它接在 `just selftest` 里，**不在 `just check` 链上**：`just check` 只跑
`.harness/scripts/verify.py`（各 scope 断言），不会调用 `tests/` 下的脚本。要连它
一起跑，用 `just selftest`；交付前两者都应跑。

这个脚本自己也被反向测过（否则一个从不失败的断言等于橡皮图章）：删掉
`captures/steer.txt` 里两行 `[第1次请求]思考` 模拟「轮 1 思考被清空」的回归，脚本
报 `FAIL steer.txt: 缺少标记 ['\[第1次请求\]思考']` 与块顺序 FAIL，退出码 1；
恢复文件后 10 项全 PASS。

## 基线

本轮开工时（HEAD = `2784f52`）`just check` 为 **2 ERROR**：

```text
ERROR impl  .harness/deliverables/artifacts/impl.json:1  IMP006 证据 commit 'cc1ff6695908' 不是当前 HEAD '2784f52edfdd'
ERROR test  .harness/deliverables/artifacts/test.json:1  TST007 证据 commit 'cc1ff6695908' 不是当前 HEAD '2784f52edfdd'
```

交付时 **0 ERROR**；WARN 数随测量时的机器负载浮动（11–16 条），构成见文末
「门禁结果」。其中 10 条 `EXAMPLE001` + 1 条 `IMP003` 是既有账、非本轮引入；
余下的 `TST003` 不属于账，它是「机器忙时基准不可比」的如实标注。

## 覆盖面

### 1. 非流式 provider 不吐 delta

| provider | 证据 | 结论 |
| --- | --- | --- |
| chatcompletions / openrouter | `internal/llm/chatcompletions/client_test.go` `TestCompleteWithoutStreamingNeverCallsOnDelta` | 通过：`OnDelta` 零触发，请求仍能编码 |
| google | `internal/llm/google/client_test.go` `TestCompleteWithoutStreamingNeverCallsOnDelta` | 通过：同上 |
| Codex 订阅（缓冲） | `internal/llm/openai/codex_test.go` `TestCodexCompleteNeverCallsOnDelta` | 通过：即使传入 `OnDelta` 也零触发；`parseCodexStream` 调 `decodeResponsesStream(..., nil)`，整包解析路径不变 |
| 网关忽略 `stream:true` | `internal/llm/openai/stream_test.go` `TestDecodeResponsesStreamAcceptsPlainJSONBody` + `scenarios.sh fallback` | 通过：回退成整包 JSON，答案正常渲染，无残留空块 |

### 2. 流式期间的交互

`scenarios.sh` 用 Rex 开窗口跑真 TUI，逐帧抓屏；`fake_gateway.py` 放慢
delta（0.6s/片）以留出交互窗口。下表每一行的原始输出都落在
`tests/streaming/captures/<场景>.txt`，可直接打开核对（含网关收到的请求序列）。

**抓屏取自哪个二进制**：全部八张图由 `d236cbf` 的 `thooh` 生成，每张首屏都带
`d236cbf` 版本行。`verify_captures.py` 会校验八张图同源、且该提交到 HEAD 之间没有
非测试 `.go` 改动，否则直接 FAIL（以前只发 WARN，所以漂移过）。

这批图的来历（初版 + 五次重跑，共 6 次出图），按时间顺序记在这里，免得再被当成「拿旧图当证据」：
1. 初版 `2784f52-dirty`（P1-1/P1-2 修复之前），被审计指出后作废；
2. 第 1 次重跑：`caebc4c`；
3. 第 2 次重跑：`236d2a6` 修了 P1-3（`events.go` 变了），按 `54522f2`；
4. 第 3 次重跑：`6c660fa` 改了 provider 的 `DeltaReset` 时机；
5. 第 4 次重跑：`fb5bde6` 修了 P1-4（答案与思考交错时答案渲染两遍）；
6. 第 5 次重跑：`d236cbf`（P1-5 之后再无 Go 改动，但为消除「抓屏版本 vs HEAD」的
   歧义，直接按 HEAD 重跑一次）。

注意：上面列的是**历史提交**，当前八张图的版本行一律是 `d236cbf`。两者不要混看。

**不要用「二进制等价」去省这一步**——P1-3 正是这么漏掉的；而且 provider 层改动
同样会改变抓屏行为（P2-1 的修复就体现在 steer 场景里）。

| 场景 | 命令 | 观察到的现象 | 结论 |
| --- | --- | --- | --- |
| 思考边产生边显示 | `scenarios.sh frames` | `t+1` 无思考块 → `t+2` 出现 `思考-甲乙丙` 且 spinner 仍 `· 2s` → `t+3` 切到答案并 `● ready` | 通过 |
| 流式中 esc 取消 | `scenarios.sh cancel` | `before-esc` 有思考块 + `· 3s`；`after-esc` 保留已流出内容 + `· turn canceled` + `● ready` | 通过：已流出文本保留，不卡死。**但抓屏只拍到 `after-esc` 一帧**，证明不了「取消后的答案在下一轮之后仍在」——这由 `TestCancelledTurnPartialAnswerSurvivesTheNextTurn` 守住（P1-5 修复前 FAIL） |
| 流式中 ↩ steer | `scenarios.sh steer` | `· steering current turn`。块序（`captures/steer.txt`，`d236cbf`）：`[第1次请求]思考` → `· steering current turn` → `[第1次请求]答案` → `[第2次请求]思考` → `[第2次请求]答案`，两份答案都在，轮 1 思考留在原位 | 通过（早先会清空轮 1 思考，已由 P2-1 / `6c660fa` 修复） |
| 流式中 ctrl+↩ queue | `scenarios.sh queue` | `· queued next: 排队的第四条` → 轮次结束才 `· starting queued follow-up` → 第二轮开始 | 通过 |
| 纯工具轮次（有 reasoning 无 text） | `scenarios.sh tool-turn` | 第 1 次请求只回 reasoning + `function_call`（`response.completed.output` 里没有任何 message/text）。修复后的抓屏（`captures/tool-turn.txt`）块序为：`先看目录-甲乙`（轮 1 思考）→ `· Ran echo fake-tool-output <1s` → `[第2次请求]思考` → 答案，末尾 `✓ Done · 1 tool · 6s`。**没有空流式块、没有把工具 JSON 当答案**，且轮 1 思考留在工具回执之前（P1-2 修复前它会被轮 2 覆盖/错位） | 通过 |
| 重试 DeltaReset | `scenarios.sh retry` | 网关 `request#1` 吐 3 个 reasoning delta 后断流 → `request#2`；视图只有 `[第2次请求]思考` | 通过：第 1 轮残留被丢弃 |
| 答案已流出后断流 | `scenarios.sh retry-answer` | `request#1` 吐 2 reasoning + 1 answer delta 后断流 → `request#2`；视图无「第一次尝试-答案残片」 | 通过：残片同样被丢弃 |
| 长会话刷新成本 | `BenchmarkStreamRefreshLargeTranscript` | 400 块 0.52ms / 2000 块 2.28ms / 10000 块 11.3ms（6MB/次分配） | 见 P2-2 |

## P1（阻断使用 / 数据错 / 渲染错误）

流式链路发现 **5 条 P1（4 条渲染错误 + 1 条数据错）**，已修复并推送：

| 编号 | 缺陷 | 修复 | 守卫（红→绿证据） |
| --- | --- | --- | --- |
| P1-5 | **取消/失败轮次的答案被下一轮静默删除**（数据错）。`fb5bde6` 把 `dropStreamText` 改成扫描删除**所有** `muted=false` 的 streamBlock，分不清「本轮答案片段」与「上一轮 esc 取消后残留的答案」，而后者是那段文字的唯一副本 | `c0c7232`：`finishStream` 先把本轮答案块**封存**成 `textBlock`，下一轮的 `dropStreamText` 只能扫到本轮的 streamBlock | `TestCancelledTurnPartialAnswerSurvivesTheNextTurn`：在父提交 `bd387e6` 上实测 FAIL（`turn 1's partial answer rendered 0 times, want exactly 1`），修后 PASS |
| P1-4 | **答案与思考交错时答案渲染两遍**（渲染错误）。一个响应里可交错 text → reasoning → text；`dropStreamText` 只断一个指针，kind 切换让后半段答案新开块并把指针移走，前半段答案块留在转录里 | `fb5bde6`：`dropStreamText` 改为扫描删除所有 `muted=false` 的 streamBlock（该修法后被 P1-5 修正为「先封存再扫」） | `TestInterleavedAnswerAndReasoningRendersAnswerOnce`：在父提交 `8e37078` 上实测 FAIL（`stale answer fragments left behind: [FIRST]`），修后 PASS |
| P1-2 | **同一 Send 内第二轮思考画在工具回执上方**（乱序）。轮与轮之间不发 `EventDone`，`streamReasoning` 仍指着上一轮的块，而 reset 原地清空后新文本又被填回旧位置 | `6fca276`：`appendStreamText` 只在目标块仍是最新块时才复用，`resetStream` 遇到非最新块只断开指针 | 红→绿（在 `6fca276` 的父提交 `f29c127` 上跑新测试）：`--- FAIL: TestReasoningAfterToolCallKeepsChronologicalOrder / block order = [round two tool], want [round one tool round two]`，同批次 `TestAppendStreamTextStartsNewBlockWhenTargetIsStale` 也 FAIL；换成 `6fca276` 的 `events.go` 后两者转 PASS |
| P1-3 | 同一指针被重定向后，**先前被清空的块成为孤儿**：思考块是最新块 → reset 原地清空并保留指针 → 追加别的块 → 下一个 reasoning delta 把同一指针指向新块。两个指针都不再指向那个空块，`finishStream` 只查指针就漏掉它，渲染成一行空白 | `236d2a6`：`finishStream` 先断开指针，再扫描整个转录删除空 `streamBlock`（非空的一律保留） | 红→绿（在 `236d2a6` 的父提交 `4a57963` 上跑新测试）：`--- FAIL: TestOrphanedEmptyReasoningBlockIsSwept / block[0] is an orphaned empty streamBlock: renders as a blank line`；换成 `236d2a6` 的 `events.go` 后 PASS。上一版 `TestResetThenAppendLeavesNoOrphanEmptyBlock` 测的是 `streamText` 另一条指针，属假通过——这条走的正是同一指针 |
| P1-1 | 重试后无思考文本时留下**空流式块**，渲染成整行空白混在答案上方。`resetStream` 只在原地清空文本、不删块，而 provider 每次尝试开头都发 `DeltaReset`，所以「第一次尝试有思考、重试后直接给答案」这个序列必然触发 | `9387100`：`finishStream` 收尾时丢掉空流式块，非空的一律保留 | 红→绿（在 `9387100` 的父提交 `4c07fad` 上跑新测试）：`--- FAIL: TestEmptyReasoningBlockIsDroppedWhenTheTurnEnds / block[0] is an empty streamBlock: renders as a blank line`；换成 `9387100` 的 `events.go` 后 PASS。先用探针确认现象（`block[0] = &streamBlock{text:"", muted:true}`，render 出 80 空格持色行） |

发现方式值得记一笔：这条**不是**设计时想到的，是返工期间写探针主动去找的——原先
「流式链路未发现 P1」的结论因此作废。覆盖面上的七项交互全部通过，但「通过」不等于
「没有别的序列能触发」，所以又对三个边界各跑了一次探针：

| 边界 | 探针 | 结果 |
| --- | --- | --- |
| 失败轮次保留已流出文本 | reasoning + answer 各流一半后直接 `finishStream` | 通过：两块都保留（`想了一半` / `答了一半`） |
| 只有思考、答案块为空 | 思考 → reset → 只流答案 → `finishStream` | 通过：被清空的思考块被丢弃，只剩答案块 |
| 跨轮指针残留 | 第一轮 reasoning → done → finishStream → 第二轮 reasoning → done | 通过：`streamReasoning=false`、两块独立（`第一轮` / `第二轮`），未写进旧块 |

另有两条**交付门禁缺陷**，不满足目标对 P1 的定义（不阻断用户使用 thooh、不产生数据
错、不是渲染错误），单独编号，不与 P1 混算：

| 编号 | 缺陷 | 修复 | 守卫（红→绿证据） |
| --- | --- | --- | --- |
| G1（门禁） | `internal/tui/model.go` 插字段后字段对齐被打乱，`gofmt -l` 报错，`just evidence` 直接失败、证据无法生成 | `859e02a`（纯空白） | `just evidence` 的 gofmt 门禁：修前 exit 1，修后 exit 0 |
| G2（门禁） | `TST003` 用「单次采样 vs 上次单次采样」比 20%，测的是机器负载：同一二进制连跑 ChatSystem 1375/1550/1707ns；父提交 `cc1ff66` 在同样命令下同样摆到 3587ns | `e65d0a3`（`-p 1` 串行 + `-count 3` 取最小值，阈值不动） | `3bb09dc` 的 `tests/evidence_bench.py`：把 `parse_bench` 退回旧语义 → 用例 1 报 `got 1707 want 1375`；恢复 → 全绿 |

## P2（可用但应改）

### P2-1（已修）同一 Send 内多请求曾会清空前一轮思考

- 位置：`internal/llm/openai/client.go:134`、`internal/llm/anthropic/client.go:256`
  在重试闭包里发 `DeltaReset`；消费端 `internal/tui/events.go:341` `resetStream`。
- 原现象：`./tests/streaming/scenarios.sh steer` 输出里只有 `[第2次请求]思考`，
  `[第1次请求]思考` 消失。
- 真正原因（此前判断错了两轮）：两个 provider 在 `retry.Do` 的**每一次**尝试开头都
  无条件发 `DeltaReset`，包括首次尝试。而 reset 的语义是「重试会从头重播」——首次
  尝试没有旧内容可丢，它这一发等于把**同一 Send 里上一轮**的思考清掉，因为那个块
  此刻仍是最新块，正好命中 `resetStream` 的「原地清空」分支。
- 修法：`6c660fa` 改为只在 `attempt > 0` 时发。`openai` 与 `anthropic` 同步修。
  早先那版只在 TUI 侧加「块必须是最新块才复用」的守卫，只能治乱序（P1-2），治不了
  清空——因为 steer 只流出思考、还没有答案时，那个块确实是最新块。
- 复现与验证：`scenarios.sh steer`（抓屏 `captures/steer.txt`，`d236cbf`）块序为
  `[第1次请求]思考` → `· steering current turn` → `[第1次请求]答案` →
  `[第2次请求]思考` → `[第2次请求]答案`；provider 层由
  `TestComplete_EmitsResetOnlyOnRetry`（503 后重试，reset 恰好 1 次）与
  `TestComplete_NoResetWhenFirstAttemptSucceeds`（首发成功，reset 0 次）钉住。
- 为什么不修（已修完，不再动）：修复方式是「只在 attempt > 0 时发 reset」，代价是
  provider 层多一个计数器；不改 TUI 侧语义，因为 reset 的「原地清空」对真正的重试
  仍是必需的。更彻底的方案是给 DeltaReset 带上「是否同一请求」的语义，但那要动
  provider→agent→TUI 三层契约，收益不抵风险。

### P2-2 长会话下每个 delta 重绘整个转录

- 位置：`internal/tui/layout.go:102` `refreshViewport` 是 O(块数)；`internal/agent/delta.go:13`
  `streamChunkBytes = 64`，即每 64 字节一次重绘。
- 量化（**一次 delta 的完整路径**，即 `appendStreamText`：块查找 → 失效缓存 → 重绘）：
  100 块 0.30ms、1000 块 1.40ms、**5000 块 6.0ms**（3.0MB/次分配）。
  5000 块时单次 delta 占 60fps 帧预算（16.7ms）的 36%；1 万块约 12ms，逼近整帧。
- 窄口径（只测 `refreshViewport` 一个函数，不含 delta 路径的其余开销，回答不了
  「每 delta 重绘耗时」）：400 块 0.52ms、2000 块 2.43ms、10000 块 12.4ms
  （`-benchtime 20x` 实测，20 次取单次）。
  三个点分别由 `BenchmarkRefresh_400Blocks`、`BenchmarkRefresh_2000Blocks`、
  `BenchmarkStreamRefreshLargeTranscript` 给出。
- 复现：
  ```bash
  # delta 完整路径（100 / 1000 / 5000 块）
  go test ./internal/tui -run '^$' -bench 'StreamDelta_' -benchtime 30x
  # 窄口径 refresh（400 / 2000 / 10000 块）
  go test ./internal/tui -run '^$' -bench 'Refresh_400Blocks|Refresh_2000Blocks|StreamRefreshLargeTranscript' -benchtime 20x
  ```
- 为什么不修：`m.rendered` 已缓存各块渲染结果，剩余成本是每帧拼接整段字符串 +
  `SetContent`。可行优化是增量追加（只拼新增尾部），但那要求 viewport 支持 append
  语义、且滚动锚点要重算，属于渲染层重构。
- 判断依据（不再笼统说「无感」）：100 块 0.30ms 确实无感；1000 块 1.40ms 仍在预算内
  （8%）；**5000 块 6.0ms 已占 36%**，此时连续 delta 会出现可感知的发涩。本轮的取舍
  是「先把数字量出来并留成基准」，因为优化要动渲染层；等真实会话真的过千块再改，
  届时用 `-bench StreamDelta_` 验证收益。

### P2-3（已过期）同一响应内「答案→再思考」的块顺序

- 位置：`internal/tui/events.go:271` `appendStreamText`。
- 原先的现象：块按 kind **首次出现**排，真机 gpt-5 回答里出现过 `## 思考` 落在
  muted 思考块内部（reasoning summary 中途转 answer 又转回 reasoning）。
- 现状（本条已不成立）：`appendStreamText` 的「块必须是最新块才复用」守卫（P1-2）
  使每次 kind 切换都新开一块，块序因此回到时间序。实测 text→reasoning→text 得到
  `block[0] false "A"` / `block[1] true "R"` / `block[2] false "B"`。
- 复现命令（落库测试，不再是回忆）：
  ```bash
  go test ./internal/tui -run TestInterleavedAnswerAndReasoningRendersAnswerOnce -v
  ```
  该用例同时守住 P1-4：最终答案块到达时，所有答案流式块都必须被清掉（否则答案渲染两遍）。
- 为什么不修：已无需修——原现象被 P1-2/P1-4 的修复顺带消除，本条留作历史记录。

## P3（记录，暂不处理）

### P3-1 google 适配器把思考部分当作不透明数据回放，界面上看不到

- 位置：`internal/llm/google/convert.go:246` `preservedPart`；`internal/llm/google/client_convert_test.go:108`
  `TestComplete_DoesNotExposeThoughtParts` 明确断言 thought part 不进内容。
- 复现：`go test ./internal/llm/google -run TestComplete_DoesNotExposeThoughtParts -v`
  —— 用例喂入 `"thought": true` 的 part，断言返回内容里只有 `raw` + `answer`，没有思考文本。
- 为什么不修：这是**刻意的既有设计**（thought part 必须原样回放给 Gemini，但不应作为
  答案显示）。要显示得新增 `DeltaReasoning` 的 google 实现，而 google 适配器是非流式
  传输，需要改传输层——在 out of scope 内。

### P3-2 Codex 订阅路径整包缓冲，思考要等生成完才出现

- 位置：`internal/llm/openai/codex.go:132` `retry.ReadAllIdle` 把整个 SSE 读进内存后才
  `parseCodexStream`。
- 复现：`go test ./internal/llm/openai -run TestCodexCompleteNeverCallsOnDelta -v`
  —— 该用例断言 Codex 路径即使传入 `OnDelta` 也一次不触发，即「整包缓冲、无法边流边显示」。
- 为什么不修：改成边读边发 delta 要重写 `retry` 的失败重试契约（现在重试以「整包 body」
  为单位），属于传输层改动，out of scope。

### P3-3 `chatcompletions` / `google` 仍只有 spinner

- 位置：`internal/llm/chatcompletions/client.go:33`、`internal/llm/google/client.go:52`
  两处 `Complete` 都是整包请求/响应，从不调用 `req.OnDelta`。
- 复现：`go test ./internal/llm/chatcompletions ./internal/llm/google -run OnDelta -v`
  —— 两条用例断言传入 `OnDelta` 后调用次数为 0。
- 同 P3-1/P3-2 的根因：没有流式传输。目标已把「重写这两家传输层」划出范围。
- 为什么不修：要显示思考必须先把两家适配器改成 SSE 增量解析（含重试契约重写），
  属于传输层改动，被目标边界明确排除；本轮只做「证明当前确实不吐 delta」的守卫测试。

### P3-4 `just fix` 在「新增文件后索引不一致」时无法自愈

- 位置：`justfile:136` `fix` → `.harness/scripts/verify.py --fix` 要求工作区干净，
  而新增文件正是导致 `GUIDE001` 的原因，形成先有鸡先有蛋。
- 复现：新增任意 `.go`/`.py` 文件后跑 `just fix` → 退出码 2「工作区不干净」。
- 为什么不修：绕过办法是直接跑 `python3 .harness/scripts/gen_guide.py`（本轮就是这么
  做的）。要修得让 `--fix` 对「索引类派生文件」放宽干净度检查，属于 harness 行为变更，
  与本目标无关。

## 门禁结果

```text
$ just check          → 0 ERROR, WARN 数随机器负载浮动（见下）
$ go test -race ./... → 27 个包全 ok，0 失败
$ just selftest       → exit 0（reverse 全 PASS、13 条 commit 校验、3 条 benchmark 自检）
$ just evidence       → race pass，case 数与覆盖率每次提交都会变，实测 84.1%（阈值见 config.json）
```

WARN 构成固定为三块，其中只有第三块会浮动：

| 类别 | 条数 | 说明 |
| --- | --- | --- |
| `EXAMPLE001` | 10 | 既有：`.harness/deliverables/` 里门记录与 artifact 仍是示例数据 |
| `IMP003` | 1 | 既有：`internal/mcp/mcp_test.go` 超 400 行 |
| `TST003` | 0–5 | **完全随测量时机器负载浮动**，空闲机上应为 0；每核负载 > 0.7 时按「基准不可比」降级为 WARN |

实测波动范围：同一台机器上依次量到过 5、4、2、1 条。第三块的条数不该被写死进
文档（写死必然和下一次取证对不上），也不该被当成「本轮新增的账」——它反映的是取证
时机器有多忙。要看真实性能趋势，得在空闲机上重跑 `just evidence`。

### benchmark 为什么不判退化

本轮取证时本机负载为 **每核 1.23**（load 17.29 / 14 核、13 个用户登录、19 天未重启），
4 条 benchmark 全部超基线 20%。证据表明这与代码无关：

| 观察 | 数字 |
| --- | --- |
| `BenchmarkRegistrySpecs`（本轮完全没碰的包）满载 12 次采样 | 最小值 2549 / 2917，基线 2375 |
| 同一基准换成父提交 `cc1ff66` 全套命令 | 同样摆到 3587ns |
| `BenchmarkChatSystem` 收紧 `-benchtime 200x` | 672–901ns（基线 1329，远低于基线） |

即：绝对值同时受**测量协议**和**机器负载**支配。原先的证据只记绝对值、不记这两者，
于是门禁只能把负载判成退化。已改为同时记录 `load_avg` / `cpu_count` /
`bench_protocol`，每核负载 > 0.7 时 `TST003` 降级为 WARN 并写明「满载机器上基准
不可比，空闲机重跑 just evidence 再判」——**不算通过，也不冤枉代码**，20% 阈值不变。

因此本轮不主张「benchmark 无退化」，只主张「benchmark 的退化判定在当前机器上无效，
已在证据里如实标注」。要得到干净的对比数字，需在空闲机器上重跑 `just evidence`。
