#!/usr/bin/env python3
"""假 Responses 网关：给流式链路做可控故障注入。

为什么需要它：真实网关不会在流中途断线，也不会忽略 stream:true，而这两条
正是 DeltaReset 与回退路径的唯一验证手段。脚本必须落库，否则结论不可复现。

用法：
    python3 tests/streaming/fake_gateway.py --port 3501 --mode normal
    python3 tests/streaming/fake_gateway.py --port 3501 --mode drop-reasoning
    python3 tests/streaming/fake_gateway.py --port 3501 --mode drop-answer
    python3 tests/streaming/fake_gateway.py --port 3501 --mode json-fallback

模式：
    normal          每次都正常流：reasoning → answer → completed
    drop-reasoning  第 1 次请求吐 3 个 reasoning delta 后断连接（无终止事件）
    drop-answer     第 1 次请求吐 2 个 reasoning + 1 个 answer delta 后断连接
    json-fallback   无视 stream:true，直接回一个普通 JSON 响应体
    tool-turn       第 1 次请求只吐 reasoning + 一个 function_call（无任何 text），
                    逼出「纯工具轮次」；第 2 次请求再吐 reasoning + answer

服务端日志写到 stderr，一行一个请求，便于核对「客户端到底重试了几次」。
"""

import argparse
import contextlib
import json
import sys
import time
from http.server import BaseHTTPRequestHandler, HTTPServer

# 每次 delta 之间的间隔。放慢是为了让「流式进行中」这个窗口足够宽，
# 从而能在途中按 esc / 发 steer，而不是让整段在一帧里跑完。
DELTA_GAP = 0.6


def sse(event_type, **fields):
    fields["type"] = event_type
    return ("data: " + json.dumps(fields) + "\n\n").encode()


def completed_event(answer):
    return sse(
        "response.completed",
        response={
            "status": "completed",
            "output": [
                {
                    "type": "message",
                    "role": "assistant",
                    "content": [{"type": "output_text", "text": answer}],
                }
            ],
            "usage": {"input_tokens": 10, "output_tokens": 5},
        },
    )


class Gateway(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    mode = "normal"
    attempts = 0

    def do_POST(self):
        length = int(self.headers.get("content-length") or 0)
        body = json.loads(self.rfile.read(length) or b"{}")
        Gateway.attempts += 1
        attempt = Gateway.attempts
        sys.stderr.write(
            f"[fake_gateway] request#{attempt} mode={Gateway.mode} "
            f"stream={body.get('stream')} path={self.path}\n"
        )
        sys.stderr.flush()

        if Gateway.mode == "json-fallback":
            self._json_response()
            return
        self._stream(attempt)

    def _json_response(self):
        payload = json.dumps(
            {
                "status": "completed",
                "output": [
                    {
                        "type": "message",
                        "role": "assistant",
                        "content": [
                            {
                                "type": "output_text",
                                "text": "JSON 回退路径的答案：网关忽略了 stream:true。",
                            }
                        ],
                    }
                ],
                "usage": {"input_tokens": 5, "output_tokens": 9},
            }
        ).encode()
        self.send_response(200)
        self.send_header("content-type", "application/json")
        self.send_header("content-length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    def _tool_turn(self):
        """只给 reasoning + 一个工具调用，不给任何 answer text。

        这一轮必须让 TUI 出现「有思考、无答案」的中间态：流式块不能是空的，
        也不能把工具调用的 JSON 当成答案画出来。
        """
        for chunk in ["先看目录-甲", "先看目录-乙"]:
            self._write(sse("response.reasoning_summary_text.delta", delta=chunk))

        call = {
            "type": "function_call",
            "call_id": "call_fake_1",
            "name": "bash",
            "arguments": json.dumps({"command": "echo fake-tool-output"}),
        }
        self._write(sse("response.output_item.done", item=call))
        self._write(
            sse(
                "response.completed",
                response={
                    "status": "completed",
                    "output": [call],
                    "usage": {"input_tokens": 10, "output_tokens": 3},
                },
            )
        )
        self.close_connection = True

    def _stream(self, attempt):
        self.send_response(200)
        self.send_header("content-type", "text/event-stream")
        self.send_header("cache-control", "no-cache")
        self.send_header("connection", "close")
        self.end_headers()

        if Gateway.mode == "tool-turn" and attempt == 1:
            self._tool_turn()
            return

        drop_first = Gateway.mode in ("drop-reasoning", "drop-answer") and attempt == 1
        tag = f"[第{attempt}次请求]"

        reasoning = (
            ["第一次尝试-甲", "第一次尝试-乙", "第一次尝试-丙"]
            if drop_first
            else [f"{tag}思考-甲", "乙", "丙"]
        )
        for chunk in reasoning:
            self._write(sse("response.reasoning_summary_text.delta", delta=chunk))

        if drop_first and Gateway.mode == "drop-answer":
            # 关键用例：答案文本已经流出后才断线，重试必须把这块残片丢掉，
            # 否则界面上会同时留下「第一次尝试-答案残片」和重试后的完整答案。
            self._write(sse("response.output_text.delta", delta="第一次尝试-答案残片"))

        if drop_first:
            sys.stderr.write(
                f"[fake_gateway] dropping connection mid-stream (attempt {attempt})\n"
            )
            sys.stderr.flush()
            self.close_connection = True
            with contextlib.suppress(OSError):
                self.wfile.close()
            return

        answer = f"{tag}答案：好。"
        for chunk in [f"{tag}答", "案：好。"]:
            self._write(sse("response.output_text.delta", delta=chunk))
        self._write(completed_event(answer))
        self.close_connection = True

    def _write(self, data):
        self.wfile.write(data)
        self.wfile.flush()
        time.sleep(DELTA_GAP)

    def log_message(self, format, *args):  # noqa: A002 - 签名由基类固定
        pass

    def finish(self):
        # 断流用例里我们已经关掉了 wfile，基类随后还会 flush 一次并抛 ValueError。
        # 那是脚本自己制造的断线，不是被测行为，别让它盖住抓屏证据。
        with contextlib.suppress(OSError, ValueError):
            super().finish()


def main():
    parser = argparse.ArgumentParser(description="假 Responses 网关（流式故障注入）")
    parser.add_argument("--port", type=int, default=3501)
    parser.add_argument(
        "--mode",
        default="normal",
        choices=[
            "normal",
            "drop-reasoning",
            "drop-answer",
            "json-fallback",
            "tool-turn",
        ],
    )
    args = parser.parse_args()
    Gateway.mode = args.mode
    sys.stderr.write(f"[fake_gateway] listening on 127.0.0.1:{args.port} mode={args.mode}\n")
    sys.stderr.flush()
    HTTPServer(("127.0.0.1", args.port), Gateway).serve_forever()


if __name__ == "__main__":
    main()
