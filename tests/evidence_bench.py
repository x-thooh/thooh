#!/usr/bin/env python3
"""evidence.py 的 benchmark 解析自检。

回归背景：`go test -bench` 的单次采样在满载机器上不可复现（同一二进制连跑三次
ChatSystem 1375/1550/1707ns），而 TST003 拿「本次样本 / 上次样本」比 20%。所以
parse_bench 必须保留 `-count` 多次采样里的最小值；修之前它保留的是最后一条，
门禁于是把噪声判成退化。

用法：python3 tests/evidence_bench.py   （`just selftest` 会跑）
"""

import importlib.util
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def load_evidence():
    path = ROOT / ".harness" / "scripts" / "evidence.py"
    spec = importlib.util.spec_from_file_location("evidence", path)
    if spec is None or spec.loader is None:
        raise RuntimeError(f"无法加载 {path}")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


CASES = [
    (
        "同一次运行的三条采样取最小值，不是最后一条",
        "\n".join([
            "BenchmarkChatSystem-14   879082   1375 ns/op   1900 prompt_bytes",
            "BenchmarkChatSystem-14   909609   1550 ns/op   1900 prompt_bytes",
            "BenchmarkChatSystem-14   658902   1707 ns/op   1900 prompt_bytes",
        ]),
        {"BenchmarkChatSystem": 1375.0},
    ),
    (
        "不同 GOMAXPROCS 后缀归一到同一个名字，跨后缀取最小值",
        "\n".join([
            "BenchmarkRegistrySpecs-8    455230   2602 ns/op",
            "BenchmarkRegistrySpecs-14   482331   2361 ns/op",
        ]),
        {"BenchmarkRegistrySpecs": 2361.0},
    ),
    (
        "没有 ns/op 的行（进度、ok 行）不能被当成样本",
        "ok  github.com/x-thooh/thooh/internal/tui  1.234s\n"
        "BenchmarkWorkflowRender-14   1000   162465 ns/op",
        {"BenchmarkWorkflowRender": 162465.0},
    ),
]


def main():
    parse_bench = load_evidence().parse_bench
    failures = 0
    for name, output, want in CASES:
        got = parse_bench(output)
        if got != want:
            failures += 1
            print(f"FAIL {name}: got {got!r} want {want!r}", file=sys.stderr)
        else:
            print(f"ok   {name}")
    if failures:
        print(f"{failures} 条 benchmark 解析自检未通过", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
