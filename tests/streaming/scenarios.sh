#!/bin/sh
# 流式链路的真机 TUI 场景驱动：用 Rex 开窗口跑 thooh，在指定时刻注入交互，
# 把逐帧抓屏打到 stdout。结论必须来自这个脚本的输出，不能靠回忆。
#
# 用法：tests/streaming/scenarios.sh <scenario>
#   frames    纯流式：抓「思考还在长」的中间帧
#   cancel    流式途中按 esc
#   steer     流式途中发下一条（↩）触发同一 Send 的多轮
#   queue     流式途中 ctrl+↩ 排队，看是否在轮次结束后才启动
#   retry     中途断流（drop-reasoning）→ 必须重试且无残留
#   retry-answer 答案已流出后断流（drop-answer）→ 残片必须被丢弃
#   fallback  网关忽略 stream:true 回整包 JSON
#   tool-turn 纯工具轮次：第 1 次请求只有 reasoning + function_call，没有 text
#
# 依赖：rex（终端复用器）、go、python3。测完自己关窗口与网关，不留孤儿进程。

set -eu

SCENARIO=${1:-frames}
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
PORT=3511
WORK=$(mktemp -d /tmp/thooh-scenario-XXXXXX)
LOG="$WORK/gateway.log"

case "$SCENARIO" in
retry) MODE=drop-reasoning ;;
retry-answer) MODE=drop-answer ;;
fallback) MODE=json-fallback ;;
tool-turn) MODE=tool-turn ;;
*) MODE=normal ;;
esac

cleanup() {
	[ -n "${BLOCK:-}" ] && rex send-key -b "$BLOCK" ctrl+c >/dev/null 2>&1 || true
	[ -n "${GATEWAY_PID:-}" ] && kill "$GATEWAY_PID" 2>/dev/null || true
	sleep 0.3
	rm -rf "$WORK"
}
trap cleanup EXIT INT TERM

cat >"$WORK/thooh.yaml" <<EOF
provider: openai
openai_auth: api_key
openai_base_url: http://127.0.0.1:$PORT/v1
model: fake-sse
features:
  prompt_caching: false
  mcp: false
EOF

python3 "$ROOT/tests/streaming/fake_gateway.py" --port "$PORT" --mode "$MODE" 2>"$LOG" &
GATEWAY_PID=$!
sleep 1

# thooh 从 cwd 读 ./thooh.yaml，所以窗口的工作目录就是这个临时目录。
BLOCK=$(rex run --json --focus=false -- /bin/zsh -lc "cd $WORK && exec thooh" |
	python3 -c 'import json,sys; print(json.load(sys.stdin)["block_ids"][0])')
echo "== scenario=$SCENARIO mode=$MODE block=$BLOCK =="
sleep 3

frame() { # frame <label>
	echo "----- $1 -----"
	rex capture -b "$BLOCK" 2>&1 | grep -v '^[[:space:]]*$'
}

send_line() { # send_line <text>
	rex send -b "$BLOCK" "$1" >/dev/null 2>&1
	rex send-key -b "$BLOCK" enter >/dev/null 2>&1
}

case "$SCENARIO" in
frames)
	send_line '解释一下旁路缓存为什么要防击穿'
	for i in 1 2 3 4; do
		sleep 1.2
		frame "t+$i"
	done
	sleep 4
	frame "final"
	;;
cancel)
	send_line '写一篇 800 字散文，关于秋天的雨，直接写正文'
	sleep 3
	frame "before-esc"
	rex send-key -b "$BLOCK" escape >/dev/null 2>&1
	sleep 2
	frame "after-esc"
	;;
steer)
	send_line '第一条：写长一点'
	sleep 2.5
	frame "before-steer"
	send_line '第二条：改成一句话'
	sleep 6
	frame "after-steer"
	;;
queue)
	send_line '第三条'
	sleep 1.5
	rex send -b "$BLOCK" '排队的第四条' >/dev/null 2>&1
	rex send-key -b "$BLOCK" ctrl+enter >/dev/null 2>&1
	sleep 1.5
	frame "after-queue"
	sleep 6
	frame "final"
	;;
retry | retry-answer)
	send_line '触发重试'
	sleep 8
	frame "final"
	;;
fallback)
	send_line '测试回退路径'
	sleep 4
	frame "final"
	;;
tool-turn)
	# 第 1 次请求只回 reasoning + bash 工具调用；thooh 执行后发第 2 次请求，
	# 那次才给答案。要看的是：工具轮里没有空流式块、没有把 JSON 当答案。
	send_line '跑一下 echo fake-tool-output'
	sleep 4
	frame "tool-turn"
	sleep 5
	frame "final"
	;;
*)
	echo "unknown scenario: $SCENARIO" >&2
	exit 2
	;;
esac

echo "== 网关收到的请求 =="
# 只留本脚本自己的日志行：断流用例会在网关侧留下 Python traceback（我们主动关的
# 连接），那是制造故障的副产物，不该混进证据。
grep '^\[fake_gateway\]' "$LOG" || true
