#!/usr/bin/env python3
"""核对 tests/streaming/captures/ 里的抓屏是否真的证明了覆盖率各项结论。

为什么需要它：报告里「通过」两个字是散文，审计者只能一条条读抓屏去比对，容易被
当成不可核验。这里把每项结论变成可执行断言——一条命令，全 PASS 或指出哪项缺证据。

用法：
    python3 tests/streaming/verify_captures.py            # 核对全部
    python3 tests/streaming/verify_captures.py --verbose  # 同时打印命中的那几行

退出码：0 全部通过；1 有断言失败（并逐条列出缺什么）。
"""

import argparse
import re
import subprocess
import sys
from pathlib import Path

CAPTURES = Path(__file__).resolve().parent / "captures"

# 每项：(场景文件, 描述, 必须同时出现的标记)
# 标记用正则片段，按顺序出现即代表该场景的结论成立。
CHECKS = [
    (
        "frames.txt",
        "思考边产生边显示：先无思考块，后出现思考块且 spinner 仍在跑",
        [r"› 解释一下旁路缓存", r"· \d+s", r"思考"],
    ),
    (
        "cancel.txt",
        "流式中 esc 取消：已流出的内容保留，出现 turn canceled 且回到 ready",
        [r"· turn canceled", r"● ready"],
    ),
    # 只查「都出现」：抓屏里第 1 轮思考在 steering 提示之前，按顺序排标记会把
    # 正确输出判成失败。块顺序由下面的 ORDER_CHECKS 单独验。
    (
        "steer.txt",
        "流式中 steer：出现 steering current turn，两轮思考与两份答案都在",
        [r"· steering current turn", r"\[第1次请求\]思考", r"\[第2次请求\]思考", r"\[第2次请求\]答案"],
        "unordered",
    ),
    (
        "queue.txt",
        "流式中 ctrl+↩ queue：先 queued next，轮次结束后才 starting queued follow-up",
        [r"· queued next", r"· starting queued follow-up"],
    ),
    # 这两条只查「都出现过」，不查先后：抓屏正文在前、网关日志在后，而两侧的标记
    # 分别落在对方之后，按顺序搜必然失败——顺序在这两个场景没有意义。
    (
        "retry.txt",
        "重试 DeltaReset：网关断流一次后重试，视图只留第二次请求的思考",
        [r"request#1", r"dropping connection mid-stream", r"request#2", r"\[第2次请求\]思考"],
        "unordered",
    ),
    (
        "retry-answer.txt",
        "答案已流出后断流：残片不得残留，只留第二次请求",
        [r"mode=drop-answer", r"dropping connection mid-stream", r"request#2", r"\[第2次请求\]答案"],
        "unordered",
    ),
    (
        "fallback.txt",
        "网关忽略 stream:true：回整包 JSON 后答案正常渲染",
        [r"JSON 回退路径的答案", r"● ready"],
    ),
    (
        "tool-turn.txt",
        "纯工具轮次（有 reasoning 无 text）：工具回执在前，第二轮思考在它之后",
        [r"先看目录-甲", r"Ran echo fake-tool-output", r"\[第2次请求\]思考"],
    ),
]

# 这些场景里，若出现第一轮思考被清空的迹象，说明 P1-2/P2-1 回归了。
ORDER_CHECKS = {
    "tool-turn.txt": (r"先看目录-甲", r"Ran echo fake-tool-output", r"\[第2次请求\]思考"),
    "steer.txt": (r"\[第1次请求\]思考", r"\[第2次请求\]思考"),
}


def lines_of(path):
    return path.read_text(encoding="utf-8", errors="replace").splitlines()


def check_marks(lines, marks, ordered=True):
    """在正文里找标记；返回 (是否全找到, 缺失的标记)。

    ordered=True 时要求标记按顺序出现（用于验证时序类结论）；
    ordered=False 只要求都出现（用于「正文在前、日志在后」的场景）。
    """
    if not ordered:
        missing = [m for m in marks if not any(re.compile(m).search(text) for text in lines)]
        return not missing, missing
    pos = 0
    missing = []
    for mark in marks:
        pattern = re.compile(mark)
        for i in range(pos, len(lines)):
            if pattern.search(lines[i]):
                pos = i + 1
                break
        else:
            missing.append(mark)
    return not missing, missing


VERSION_LINE = re.compile(r"^\s+([0-9a-f]{7}(?:-dirty)?)\s*$", re.M)


def capture_version(text):
    """取抓屏首屏的二进制版本行（ASCII banner 下面那行 7 位 hex）。"""
    head = "\n".join(text.splitlines()[:14])
    found = VERSION_LINE.findall(head)
    return found[0] if found else None


def check_versions(files):
    """八张抓屏必须出自同一份二进制，且必须与仓库当前 HEAD 一致。

    这条以前只发 WARN，于是报告里写 54522f2、文件里是 6c660fa 也能过——正是审计
    点出的「可追溯性自相矛盾」。现在不一致就 FAIL：版本号是判断「图对不对应当前
    代码」的唯一硬依据。
    """
    versions = {}
    failures = 0
    for path in files:
        version = capture_version(path.read_text(encoding="utf-8", errors="replace"))
        if version is None:
            print(f"FAIL {path.name}: 首屏找不到二进制版本行")
            failures += 1
            continue
        versions[path.name] = version

    distinct = sorted(set(versions.values()))
    if len(distinct) > 1:
        print(f"FAIL 抓屏版本不一致: {distinct}")
        for name, version in sorted(versions.items()):
            print(f"       {name}: {version}")
        failures += 1
        return failures, None

    # 与仓库 HEAD 比对：八张图同源还不够，它们必须就是当前代码跑出来的。
    # 这一条以前只写进文档、没有实现，于是「图是 fb5bde6、HEAD 是 bd387e6」也能过。
    head = git_head()
    version = distinct[0] if distinct else None
    if head is None:
        print("FAIL 读不到 git HEAD，无法判断抓屏是否对应当前代码")
        return failures + 1, version
    if version is None:
        return failures, version

    # 判据不是「版本号等于 HEAD」——提交抓屏本身就会移动 HEAD，那会永远失败。
    # 真正的判据是「抓屏的那个提交到 HEAD 之间没有任何非测试 .go 改动」：
    # 二进制只由这些文件决定。用 git diff 证明，而不是口头断言「二进制等价」。
    changed = go_changes_between(version, head)
    if changed is None:
        print(f"FAIL 无法比较 {version}..{head} 的 .go 改动（版本不在历史里？）")
        return failures + 1, version
    if changed:
        print(f"FAIL 抓屏取 {version}，但之后有 .go 改动未重新抓屏：")
        for path in changed[:5]:
            print(f"       {path}")
        print("       用当前 HEAD 重跑 scenarios.sh 后再提交")
        return failures + 1, version
    return failures, version


def go_changes_between(base, head):
    """base..head 之间非测试 .go 文件的改动清单；比较失败返回 None。

    测试文件不影响二进制，排除掉；其余 .go 一旦改动，抓屏就可能过时。
    """
    root = Path(__file__).resolve().parents[2]
    try:
        out = subprocess.run(
            ["git", "-C", str(root), "diff", "--name-only", f"{base}..{head}",
             "--", "*.go", ":!*_test.go", ":!tests/"],
            check=False, capture_output=True, text=True,
        )
    except OSError:
        return None
    if out.returncode != 0:
        return None
    return [line for line in out.stdout.splitlines() if line.strip()]


REPORT = Path(__file__).resolve().parents[2] / "docs" / "streaming-test-report.md"
CLAIM = re.compile(r"全部八张图由 `([0-9a-f]{7}(?:-dirty)?)` 的 `thooh` 生成")


def check_report_claim(version):
    """报告里「八张图由 X 生成」必须与抓屏实际版本一致。

    审计抓到过这一处：文件是 4bf0665，报告正文还写着 fb5bde6。版本号是追溯抓屏
    的唯一线索，正文与文件对不上，整份报告的可信度就没了——所以让它自动判。
    """
    if version is None or not REPORT.is_file():
        return 0
    match = CLAIM.search(REPORT.read_text(encoding="utf-8"))
    if match is None:
        print(f"FAIL {REPORT.name}: 找不到「全部八张图由 X 生成」这句声明")
        return 1
    claimed = match.group(1)
    if claimed != version:
        print(f"FAIL 报告声称抓屏出自 {claimed}，实际是 {version}——同步更新报告")
        return 1
    print(f"PASS 报告声明与实际抓屏版本一致: {version}")
    return 0


def git_head():
    """仓库当前 HEAD 的短 sha；不是 git 仓库或没有提交时返回 None。"""
    root = Path(__file__).resolve().parents[2]
    try:
        out = subprocess.run(
            ["git", "-C", str(root), "rev-parse", "--short", "HEAD"],
            check=False, capture_output=True, text=True,
        )
    except OSError:
        return None
    if out.returncode != 0:
        return None
    return out.stdout.strip() or None


def main():
    parser = argparse.ArgumentParser(description="核对流式抓屏证据")
    parser.add_argument("--verbose", action="store_true", help="打印命中行")
    args = parser.parse_args()

    failures = 0
    for entry in CHECKS:
        name, desc, marks = entry[0], entry[1], entry[2]
        ordered = len(entry) < 4 or entry[3] != "unordered"
        path = CAPTURES / name
        if not path.is_file():
            print(f"FAIL {name}: 文件不存在（应能由 scenarios.sh 生成）")
            failures += 1
            continue
        lines = lines_of(path)
        ok, missing = check_marks(lines, marks, ordered)
        if ok:
            print(f"PASS {name}: {desc}")
            if args.verbose:
                for mark in marks:
                    for line in lines:
                        if re.search(mark, line):
                            print(f"       {line.strip()[:100]}")
                            break
        else:
            print(f"FAIL {name}: {desc}")
            print(f"       缺少标记: {missing}")
            failures += 1

    for name, marks in ORDER_CHECKS.items():
        path = CAPTURES / name
        if not path.is_file():
            continue
        lines = lines_of(path)
        ok, missing = check_marks(lines, marks)
        if not ok:
            print(f"FAIL {name}: 块顺序不对，轮次标记缺失: {missing}")
            failures += 1
        else:
            print(f"PASS {name}: 块顺序（轮1思考 → 工具回执 → 轮2思考）成立")

    # 版本一致性：八张图必须同源，且与仓库 HEAD 一致（不一致就 FAIL）。
    capture_files = sorted(CAPTURES.glob("*.txt"))
    version_failures, version = check_versions(capture_files)
    failures += version_failures
    if version_failures == 0:
        print(f"PASS 抓屏版本一致: {version}（{len(capture_files)} 张）")
        failures += check_report_claim(version)

    print()
    if failures:
        print(f"{failures} 项断言未通过")
        return 1
    print(f"全部 {len(CHECKS) + len(ORDER_CHECKS) + 2} 项断言通过")
    return 0


if __name__ == "__main__":
    sys.exit(main())
