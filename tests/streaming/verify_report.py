#!/usr/bin/env python3
"""校验报告里 P2/P3 清单的字段完整性（定位 / 复现 / 不修理由）。

为什么需要它：成功标准 3 要求「P2/P3 输出成带证据与定位的清单（文件:行 + 复现
命令），未修的部分明确写出为何不修」。此前我每次都是跑一段内联 python 断言，然后
在 commit message 里写「自审脚本确认无缺项」——仓库里却没有这个脚本，审计无法核验。

现在它是一条命令，也接在 just selftest 里。

用法：
    python3 tests/streaming/verify_report.py
退出码：0 全部达标；1 有缺项（逐条指出缺哪个字段）。
"""

import re
import sys
from pathlib import Path

REPORT = Path(__file__).resolve().parents[2] / "docs" / "streaming-test-report.md"

# 每个条目至少要有的三样东西。
LOCATION = re.compile(r"(?:[A-Za-z0-9_./-]+\.(?:go|py|sh|md|json):\d+|justfile:\d+)")
REPRO = re.compile(r"复现|go test|scenarios\.sh|just fix|just selftest")
REASON = re.compile(r"为什么不修")


def sections(text):
    """切出 P2 / P3 两节正文。"""
    out = {}
    for name, start, end in (
        ("P2", r"## P2（可用但应改）", r"## P3（记录，暂不处理）"),
        ("P3", r"## P3（记录，暂不处理）", r"## 门禁结果"),
    ):
        m = re.search(start + r"(.*?)" + end, text, re.S)
        out[name] = m.group(1) if m else ""
    return out


def entries(block):
    """按 ### 标题切出条目：(标题, 正文)。"""
    parts = re.split(r"^### ", block, flags=re.M)[1:]
    for part in parts:
        title, _, body = part.partition("\n")
        yield title.strip(), body


def main():
    text = REPORT.read_text(encoding="utf-8")
    failures = 0
    total = 0
    for name, block in sections(text).items():
        for title, body in entries(block):
            total += 1
            missing = []
            if not LOCATION.search(body):
                missing.append("文件:行")
            if not REPRO.search(body):
                missing.append("复现命令")
            if not REASON.search(body):
                missing.append("不修理由")
            if missing:
                failures += 1
                print(f"FAIL {name} {title[:40]}: 缺 {', '.join(missing)}")
            else:
                print(f"PASS {name} {title[:40]}")
    print()
    if total == 0:
        print("FAIL 报告里没找到 P2/P3 条目")
        return 1
    if failures:
        print(f"{failures}/{total} 条不达标")
        return 1
    print(f"全部 {total} 条 P2/P3 均含 文件:行 + 复现命令 + 不修理由")
    return 0


if __name__ == "__main__":
    sys.exit(main())
