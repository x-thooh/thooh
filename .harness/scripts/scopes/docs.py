"""docs: 文档说的 ↔ 磁盘有的（三边对账的文档边）。

  DOC100  扫描面为空：当前实现类文档一篇都没找到——扫到 0 个样本和全绿长得一样
  DOC101  文档点名的仓库路径在磁盘上不存在（写了却没有）
  DOC102  自称「Current implementation」的文档没有可解析的 Verification basis，或它的 commit 不在 git 历史里
  DOC103  Verification basis 的日期超过保质期（N 天 WARN、2N 天 ERROR）

为什么要这条：2026-10-29 实测 `ARCHITECTURE.md` 写着 `internal/factory`，而那个包早已改名
`internal/subagent`——5 处引用全是幻觉，没有任何检查会报。规则「文档与实现同步」写在
`AGENTS.md` 里却没人断言，就是这类裂缝。

扫描面只含**当前实现类**文档（三个根文件 + `docs/developer/`）。`docs/` 下的历史设计文档
描述的是被删掉的功能（如 parallel-execution-ui），它们「过期」是正确状态，不参与对账；
把它们也扫，产出的是一批语义正确的误报，而误报会把人训练成不看报告。

DOC102/103 只判自称 current 的文档：判据是文档自己声明的，不是我们替它声明的。
"""

import re
import subprocess
from datetime import date, datetime
from pathlib import Path

from .common import add

NAME = "docs"

ROOT_DOCS = ("AGENTS.md", "ARCHITECTURE.md", "MISSION.md")
DOC_DIRS = ("docs/developer",)

# 只认「带 / 且以仓库顶层目录开头」的反引号片段：basename 与散文里的词不收，
# 否则 `agent` 这种包名同名普通词会被判成路径。
PATH_TOKEN = re.compile(
    r"`((?:internal|cmd|scripts|docs|tests|skills|website|\.harness)/[\w./-]*)`"
)
# 占位符、通配、花括号分组、结尾斜杠、相对上跳：都不是某个具体路径，跳过。
NOT_A_PATH = re.compile(r"[<>*{}?]|\.\.|/$")
# internal/agent.Agent —— 末尾的大写标识符是符号名，剥掉再判目录
TRAILING_SYMBOL = re.compile(r"(\.[A-Z]\w*)+$")
LINE_SUFFIX = re.compile(r":\d+(?:-\d+)?$")
STATUS_CURRENT = re.compile(r"\*\*Status:\*\*\s*Current implementation")
BASIS = re.compile(
    r"\*\*Verification basis:\*\*\s*`([0-9a-fA-F]{7,40})`\s*\(`[^`]+` on (\d{4}-\d{2}-\d{2})\)"
)
BASIS_WARN_DAYS = 90
BASIS_ERROR_DAYS = 180


def _corpus(root):
    files = [root / rel for rel in ROOT_DOCS if (root / rel).is_file()]
    for rel in DOC_DIRS:
        base = root / rel
        if base.is_dir():
            files += sorted(base.rglob("*.md"))
    return files


def run(ctx, findings):
    root = Path(ctx["root"])
    files = _corpus(root)
    if not files:
        add(findings, "ERROR", NAME, "AGENTS.md", 1, "DOC100",
            f"当前实现类文档扫描面为空（查过 {', '.join(ROOT_DOCS)} 与 {', '.join(DOC_DIRS)}/）")
        return
    for path in files:
        rel = path.relative_to(root).as_posix()
        try:
            text = path.read_text(encoding="utf-8")
        except (OSError, UnicodeDecodeError):
            continue
        check_paths(root, rel, text, findings)
        check_basis(root, rel, text, findings)


def check_paths(root, rel, text, findings):
    for line_no, line in enumerate(text.splitlines(), 1):
        for match in PATH_TOKEN.finditer(line):
            token = LINE_SUFFIX.sub("", match.group(1))
            if NOT_A_PATH.search(token):
                continue
            target = TRAILING_SYMBOL.sub("", token)
            if not target or (root / target).exists():
                continue
            add(findings, "ERROR", NAME, rel, line_no, "DOC101",
                f"文档点名的 {match.group(1)!r} 在磁盘上不存在：包已改名/删除而文档没跟着改"
                "（代码先变，文档跟着变——与文档没写是同一件事）")


def check_basis(root, rel, text, findings):
    if not STATUS_CURRENT.search(text):
        return  # 文档没自称现状，就不替它承诺现状
    match = BASIS.search(text)
    line_no = text[: match.start()].count("\n") + 1 if match else 1
    if match is None:
        add(findings, "ERROR", NAME, rel, line_no, "DOC102",
            '自称 Current implementation 却缺 Verification basis，或格式不是'
            ' "`<sha>` (`<ref>` on YYYY-MM-DD)"：读者无法知道它对到哪个提交')
        return
    sha, stated = match.group(1), match.group(2)
    if not commit_exists(root, sha):
        add(findings, "ERROR", NAME, rel, line_no, "DOC102",
            f"Verification basis 的 commit {sha!r} 在 git 历史里找不到：这行是编的")
        return
    age = age_days(stated)
    if age is None:
        add(findings, "ERROR", NAME, rel, line_no, "DOC103",
            f"Verification basis 日期 {stated!r} 不是 ISO 8601：保质期判不了")
    elif age > BASIS_ERROR_DAYS:
        add(findings, "ERROR", NAME, rel, line_no, "DOC103",
            f"现状文档已 {age} 天未对账（>{BASIS_ERROR_DAYS}）：重新核对代码并刷新 basis")
    elif age > BASIS_WARN_DAYS:
        add(findings, "WARN", NAME, rel, line_no, "DOC103",
            f"现状文档已 {age} 天未对账（>{BASIS_WARN_DAYS}）：下次改动时顺手核对")


def commit_exists(root, sha):
    try:
        proc = subprocess.run(
            ["git", "-C", str(root), "cat-file", "-e", f"{sha}^{{commit}}"],
            capture_output=True,
            check=False,
        )
    except OSError:
        return True  # 没有 git 可查时不冒充「commit 是编的」（环境问题不是欠账）
    return proc.returncode == 0


def age_days(stated):
    try:
        parsed = datetime.strptime(stated, "%Y-%m-%d").date()
    except ValueError:
        return None
    return (date.today() - parsed).days
