#!/usr/bin/env python3
"""Reverse tests: one deliberate defect per scope must yield its exact code.

Usage: python3 tests/reverse.py
Exit 0 only when the positive control and every reverse case pass.
"""

import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
from datetime import date, timedelta
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
COVERED = set()
SKIPPED = []
_REGISTERED = None


def registered_scopes():
    """verify.py 的注册表——新增 scope 却没反向用例时，这里会红。"""
    text = (ROOT / ".harness/scripts/registry.py").read_text(encoding="utf-8")
    match = re.search(r"SCOPES\s*=\s*\((.*?)\)", text, re.S)
    if not match:
        raise AssertionError("registry.py 里找不到 SCOPES 注册表")
    return set(re.findall(r"\b([a-z][a-z0-9_]*)\b", match.group(1)))


def registered():
    global _REGISTERED
    if _REGISTERED is None:
        _REGISTERED = registered_scopes()
    return _REGISTERED


def skip_unregistered(name, scope):
    """未注册的 scope 没有可执行的断言，样本跑了也证明不了什么。

    比「删掉用例」好：用例留着，注册那天它会真的跑；比「静默通过」好：
    SKIP 会打印出来并进汇总，不会被当成绿灯。
    """
    if scope in registered():
        return False
    SKIPPED.append(name)
    print(f"SKIP {name}: scope={scope} 未注册（存量未清零，注册前先修到 0 违规）")
    return True


def copy_root(tmp):
    """把仓库复制到临时目录（含 .git）。

    `.git` 是**故意**带的：docs scope 的 Verification basis 要在历史里查得到那个 commit，
    baseline 的「只减不增」要拿 HEAD 里的旧账本做比较。不带历史，这两条在副本里永远
    「判不了」，样本测到的就不是断言本身了。
    代价是副本自带本仓库的账：写账本的用例必须自己把既有豁免清干净（见
    baseline_behavior_case），否则样本会多出第二条缺陷。
    """
    target = Path(tmp) / "root"
    shutil.copytree(
        ROOT,
        target,
        ignore=shutil.ignore_patterns("__pycache__", ".ruff_cache", "tests"),
    )
    return target


def edit_json(root, rel, mutate):
    path = root / rel
    data = json.loads(path.read_text(encoding="utf-8"))
    mutate(data)
    path.write_text(json.dumps(data, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


def append_text(root, rel, extra):
    path = root / rel
    path.write_text(path.read_text(encoding="utf-8") + extra, encoding="utf-8")


def replace_text(root, rel, old, new):
    path = root / rel
    text = path.read_text(encoding="utf-8")
    if old not in text:
        raise AssertionError(f"{rel} 里找不到待替换片段：{old!r}")
    path.write_text(text.replace(old, new, 1), encoding="utf-8")


def run_verify(root, scope=None, fix=False, strict=False):
    cmd = [
        sys.executable,
        str(root / ".harness/scripts/verify.py"),
        "--root",
        str(root),
        "--json",
    ]
    if scope:
        cmd.extend(["--scope", scope])
    if strict:
        cmd.append("--strict")
    if fix:
        cmd.append("--fix")
    # 不写字节码：否则 __pycache__ 会让临时仓库变脏，--fix 的前置检查会误拒
    env = dict(os.environ, PYTHONDONTWRITEBYTECODE="1")
    proc = subprocess.run(cmd, check=False, capture_output=True, text=True, env=env)
    if not proc.stdout.strip() and proc.returncode == 2:
        # 前置条件不满足时 verify 只往 stderr 说话，没有 JSON——这是契约的一部分
        return {"findings": [], "summary": {"errors": 0, "warns": 0}, "stderr": proc.stderr}, 2
    try:
        payload = json.loads(proc.stdout)
    except json.JSONDecodeError:
        print("verify output was not JSON", file=sys.stderr)
        print(proc.stdout, file=sys.stderr)
        print(proc.stderr, file=sys.stderr)
        raise
    return payload, proc.returncode


# --- --fix 相关 -------------------------------------------------------------

GUIDE_REL = ".harness/codebase-guide/index.json"
GATE_DELIVERABLE = ".harness/deliverables/artifacts/contract.json"


def pin_evidence_commit(root):
    """把 impl/test 证据的 commit 指到当前 HEAD。

    临时仓库被 git_init 造出一个新提交后，副本里的证据 commit 必然对不上——
    那是**用例自己制造的**第二个缺陷（IMP006/TST007），会让「一个样本只报一条」失效。
    """
    sha = subprocess.run(
        ["git", "-C", str(root), "rev-parse", "HEAD"], capture_output=True, text=True, check=True
    ).stdout.strip()
    for rel in (".harness/deliverables/artifacts/impl.json", ".harness/deliverables/artifacts/test.json"):
        path = root / rel
        if not path.is_file():
            continue
        data = json.loads(path.read_text(encoding="utf-8"))
        data["commit"] = sha
        path.write_text(json.dumps(data, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


def git_init(root):
    """临时仓库自带身份，不依赖全局 git 配置。

    也关掉提交钩子（`core.hooksPath=/dev/null`）：临时副本里装着本仓库的钩子，
    而 `just init` 之后 `git commit` 会真的去跑 `just check` 与提交消息校验——
    那些是**本仓库**的门禁，被它们拦下不是用例要测的东西，反倒会把用例变成环境依赖。
    """
    ident = [
        "-c", "user.name=reverse", "-c", "user.email=reverse@example.invalid",
        "-c", "core.hooksPath=/dev/null",
    ]
    for step in (["init", "-q", "-b", "main"], ["add", "-A"], ["commit", "-q", "-m", "base"]):
        subprocess.run(["git", *ident, *step], cwd=root, check=True, capture_output=True)
    # 证据跟到新 HEAD：副本里的证据 commit 必然对不上，不修它就是用例自造的第二个缺陷。
    # deliverables/ 在本仓库是 gitignore 的，改它不会让工作区变脏，所以不用补提交。
    pin_evidence_commit(root)


def worktree_case(name, status, code, severity, expect_rc):
    """树与看板对不上：done 却留着树（WT001，ERROR）/ todo 却先开了树（WT002，WARN）。

    先 git_init 再建树：没有 git 时 scope 记 not_applicable（判不了就说判不了），
    那样测到的是「判不了」这条分支，而不是「树与看板矛盾」这一条。

    两条都测：只测 WT001 时，WT002 那个分支改坏了没有任何东西会响——覆盖闸数的是
    「这个 scope 有没有用例」，不是「每个 code 有没有用例」，缺的那条只能靠自己补。
    """
    COVERED.add("worktree")
    with tempfile.TemporaryDirectory(prefix="gh-wt-") as tmp:
        root = copy_root(tmp)
        git_init(root)
        edit_json(
            root,
            ".harness/tasks/board.json",
            lambda data: data["tasks"][0].update({"status": status}),
        )
        board = json.loads((root / ".harness/tasks/board.json").read_text(encoding="utf-8"))
        tid = board["tasks"][0]["id"]
        tree = Path(tmp) / "wt" / tid
        subprocess.run(
            ["git", "-C", str(root), "worktree", "add", "-q", "-b", f"task/{tid}", str(tree)],
            check=True,
            capture_output=True,
        )
        payload, rc = run_verify(root, "worktree")
        hits = {f["code"] for f in payload["findings"] if f["severity"] == severity}
        if rc != expect_rc or code not in hits:
            raise AssertionError(f"{name}: 期望 {code} {severity}，实际 rc={rc} codes={sorted(hits)}")
        print(f"PASS {name}: {code}")


def mutate_guide(root):
    """把索引清空：GUIDE001 必报，且能被 --fix 复原成正确内容。"""
    edit_json(root, GUIDE_REL, lambda data: data.update({"entries": []}))


def guide_entries(root):
    return len(json.loads((root / GUIDE_REL).read_text(encoding="utf-8"))["entries"])


def resync_derived(root):
    """把两份派生数据（代码索引 + INDEX.md）同步回现场状态。

    样本必须只有一个缺陷：改文件会让派生索引漂移，那等于给样本加第二条 ERROR，
    「唯一 ERROR」的判据随之失效。INDEX 的输入含 config/registry/声明账本，
    所以改 config.json 的样本光同步代码索引不够。
    """
    for script in ("gen_guide.py", "gen_index.py"):
        subprocess.run(
            [sys.executable, str(root / ".harness/scripts" / script), str(root)],
            check=True,
            capture_output=True,
        )


def codes_of(payload):
    return [finding["code"] for finding in payload["findings"]]


def check_guide_regenerated():
    """--fix 之后 GUIDE001 必须消失，且索引真的被重新生成了（不是只把报错藏掉）。"""

    def check(root, payload):
        if "GUIDE001" in codes_of(payload):
            raise AssertionError(f"GUIDE001 仍在：{codes_of(payload)}")
        if guide_entries(root) == 0:
            raise AssertionError("索引没被重新生成（entries 仍为空）")

    return check


def check_still_broken(code, rel):
    """非派生类 ERROR 必须原样留着，且不许脚本替人补文件。"""

    def check(root, payload):
        if code not in codes_of(payload):
            raise AssertionError(f"期望 {code} 仍报，实际 {codes_of(payload)}")
        if (root / rel).exists():
            raise AssertionError(f"{rel} 被自动创建了：这不是派生数据，不该由脚本代劳")

    return check


def check_guide_matches_head():
    """前置条件不满足时一个字都不许改：索引必须还等于 HEAD 里的版本。"""

    def check(root, payload):
        proc = subprocess.run(
            ["git", "-C", str(root), "diff", "--quiet", "HEAD", "--", GUIDE_REL],
            check=False,
            capture_output=True,
            text=True,
        )
        if proc.returncode != 0:
            raise AssertionError("索引被改动了：前置条件不满足时不该动手")

    return check


def check_guide_untouched():
    """非 git 场景下没法用 git 比对，改看内容：mutate_guide 把 entries 清空了。"""

    def check(root, payload):
        if guide_entries(root) != 0:
            raise AssertionError("索引被改动了：前置条件不满足时不该动手")

    return check


def fix_case(name, setup, expect_rc, check):
    with tempfile.TemporaryDirectory(prefix="go-fix-") as tmp:
        root = copy_root(tmp)
        setup(root)
        payload, rc = run_verify(root, fix=True)
        if rc != expect_rc:
            raise AssertionError(f"{name}: 期望退出码 {expect_rc}，实际 {rc}；findings={codes_of(payload)}")
        try:
            check(root, payload)
        except AssertionError as exc:
            raise AssertionError(f"{name}: {exc}") from None
        print(f"PASS {name}: exit {rc}")


def positive_control():
    payload, rc = run_verify(ROOT)
    errors = payload["summary"]["errors"]
    if errors != 0 or rc != 0:
        raise AssertionError(f"positive control failed: {errors} ERROR, exit {rc}")
    print(f"PASS positive control: 0 ERROR ({payload['summary']['warns']} example WARN)")


def stage_scope_case(name, scope_name, expected_code):
    """flow.json 里写一个未注册 scope，AGENTS.md 也照着写——仍必须报错。"""
    COVERED.add("gates")
    with tempfile.TemporaryDirectory(prefix="go-stage-scope-") as tmp:
        root = copy_root(tmp)
        edit_json(root, ".harness/workflow/flow.json",
                  lambda data: data["stages"][0]["scopes"].append(scope_name))
        append_text(root, "AGENTS.md", f"\n- `scope={scope_name}`\n")
        resync_derived(root)
        payload, rc = run_verify(root, "gates")
        errors = {f["code"] for f in payload["findings"] if f["severity"] == "ERROR"}
        if rc == 0 or errors != {expected_code}:
            raise AssertionError(f"{name}: 期望唯一 ERROR {expected_code}，实际 {sorted(errors)}，rc={rc}")
        print(f"PASS {name}: {expected_code}")


def reverse_case(name, scope, expected_code, mutate, resync=True):
    if skip_unregistered(name, scope):
        return
    COVERED.add(scope)
    with tempfile.TemporaryDirectory(prefix=f"go-{scope}-") as tmp:
        root = copy_root(tmp)
        mutate(root)
        if resync:
            resync_derived(root)
        payload, rc = run_verify(root, scope)
        findings = payload["findings"]
        errors = {finding["code"] for finding in findings if finding["severity"] == "ERROR"}
        if not errors or rc == 0:
            raise AssertionError(f"{name}: expected an ERROR, got {sorted(errors)}")
        if expected_code not in errors:
            raise AssertionError(f"{name}: expected {expected_code}, got {sorted(errors)}")
        # 一件缺陷只该产出一个 ERROR：多出来的说明样本被污染了，判据随之失效
        if errors != {expected_code}:
            raise AssertionError(f"{name}: 期望唯一的 ERROR 是 {expected_code}，实际 {sorted(errors)}")
        if any(finding["scope"] != scope for finding in findings):
            raise AssertionError(f"{name}: findings leaked outside scope {scope}")
        print(f"PASS {name}: {expected_code}")


# 探针会连证据文件一起复制，而这些 WARN 完全由取证时的机器负载决定：
# TST003 在每核负载 > 0.7 时把超标 benchmark 降级为 WARN。它出现与否跟被测规则
# 无关，因此不参与「唯一 WARN」的判定——否则测试结果取决于跑测试的机器忙不忙。
LOAD_DEPENDENT_WARNS = {"TST003"}


def warn_case(name, scope, expected_code, mutate):
    """WARN 级断言的反向测试：期望 0 ERROR，且该 code 以 WARN 出现。"""
    if skip_unregistered(name, scope):
        return
    COVERED.add(scope)
    with tempfile.TemporaryDirectory(prefix=f"go-{scope}-warn-") as tmp:
        root = copy_root(tmp)
        mutate(root)
        resync_derived(root)
        payload, rc = run_verify(root, scope)
        findings = payload["findings"]
        warns = {finding["code"] for finding in findings if finding["severity"] == "WARN"}
        if rc != 0 or payload["summary"]["errors"] != 0:
            raise AssertionError(f"{name}: 期望 0 ERROR，实际 {payload['summary']['errors']}")
        relevant = warns - LOAD_DEPENDENT_WARNS
        if relevant != {expected_code}:
            raise AssertionError(
                f"{name}: 期望唯一的 WARN 是 {expected_code}（忽略负载相关的 "
                f"{sorted(LOAD_DEPENDENT_WARNS)}），实际 {sorted(warns)}"
            )
        print(f"PASS {name}: {expected_code} (WARN)")


def clean_case(name, scope, mutate):
    """误报守卫：写得像违规、其实是字面量 —— 期望这一域 0 ERROR。

    正对照证明「合规样本全绿」，这里证明「合规样本不会因为长得像而被判红」。
    两者不是同一条：字面量里的 panic( 曾经报 RUNT001，而正对照照样是绿的——
    全绿只能证明跑过的那一类样本，证明不了没被误判的那一类。
    """
    if skip_unregistered(name, scope):
        return
    COVERED.add(scope)
    with tempfile.TemporaryDirectory(prefix=f"go-{scope}-clean-") as tmp:
        root = copy_root(tmp)
        mutate(root)
        resync_derived(root)
        payload, rc = run_verify(root, scope)
        errors = {finding["code"] for finding in payload["findings"] if finding["severity"] == "ERROR"}
        if errors or rc != 0:
            raise AssertionError(f"{name}: 合规写法被判成违规 {sorted(errors)}，exit {rc}")
        print(f"PASS {name}: 0 ERROR")


# --- 派生索引、技能对账、证据分档 ------------------------------------------

INDEX_REL = ".harness/INDEX.md"
DECLARED_REL = ".harness/workflow/skills.declared.yaml"
CONFIG_REL = ".harness/config.json"


def mutate_index(root):
    """手改派生索引：GATE010 必报，且 --fix 能重新生成回正确内容。"""
    append_text(root, INDEX_REL, "\n<!-- 手改：派生数据不该有人动 -->\n")


def check_index_regenerated():
    """--fix 之后 GATE010 必须消失。verify 判的是「与现场重算逐字节相同」，
    它不再报就是重算与磁盘已经一致——不需要样本再算一遍第二份口径。"""

    def check(root, payload):
        if "GATE010" in codes_of(payload):
            raise AssertionError(f"GATE010 仍在：{codes_of(payload)}")

    return check


def warn_contains_case(name, scope, expected_code, mutate):
    """WARN 档样本：要求这条 WARN 出现且 0 ERROR，不要求 WARN 集合相等。

    gates 域常驻 EXAMPLE001 那几条占位 WARN，拿集合相等会把占位算成样本的第二个缺陷；
    而「一条缺陷只出一个 ERROR」在两边都照旧——ERROR 仍然必须是空集。
    """
    if skip_unregistered(name, scope):
        return
    COVERED.add(scope)
    with tempfile.TemporaryDirectory(prefix=f"go-{scope}-warnany-") as tmp:
        root = copy_root(tmp)
        mutate(root)
        resync_derived(root)
        payload, rc = run_verify(root, scope)
        warns = {finding["code"] for finding in payload["findings"] if finding["severity"] == "WARN"}
        if rc != 0 or payload["summary"]["errors"] != 0:
            raise AssertionError(f"{name}: 期望 0 ERROR，实际 {payload['summary']['errors']}")
        if expected_code not in warns:
            raise AssertionError(f"{name}: 期望 {expected_code} 以 WARN 出现，实际 {sorted(warns)}")
        print(f"PASS {name}: {expected_code} (WARN)")


def evidence_tier_case(name, scope, expected_code, rel):
    """证据文件缺失的两档判定：默认 WARN（环境未就绪），`--strict` 升 ERROR（交付门）。

    这条样本测的是**分档**本身。两档都必须由同一个缺陷产生：默认档出 ERROR，说明环境问题
    被记成了实债；strict 档不出 ERROR，说明交付门是空的——两种情况都只有测了才知道。
    """
    if skip_unregistered(name, scope):
        return
    COVERED.add(scope)
    with tempfile.TemporaryDirectory(prefix=f"go-{scope}-tier-") as tmp:
        root = copy_root(tmp)
        git_init(root)
        (root / rel).unlink()
        payload, rc = run_verify(root, scope)
        warns = {finding["code"] for finding in payload["findings"] if finding["severity"] == "WARN"}
        if rc != 0 or payload["summary"]["errors"] != 0 or expected_code not in warns:
            raise AssertionError(
                f"{name}: 默认档期望 0 ERROR + {expected_code} WARN，"
                f"实际 {payload['summary']['errors']} ERROR / warns={sorted(warns)} / rc={rc}"
            )
        payload, rc = run_verify(root, scope, strict=True)
        errors = {finding["code"] for finding in payload["findings"] if finding["severity"] == "ERROR"}
        if errors != {expected_code} or rc != 1:
            raise AssertionError(
                f"{name}: --strict 期望唯一 ERROR {expected_code}，实际 {sorted(errors)}，rc={rc}"
            )
        print(f"PASS {name}: {expected_code} (默认 WARN / strict ERROR)")


def break_verification_basis(root):
    """把 Verification basis 的 commit 换成一个不在历史里的 sha。

    不硬写原文那行：基线每次刷新都会改它，写死等于让样本依赖某一次的日期。
    """
    path = root / "ARCHITECTURE.md"
    text = path.read_text(encoding="utf-8")
    new, n = re.subn(
        r"(\*\*Verification basis:\*\*\s*`)[0-9a-fA-F]{7,40}(`)",
        r"\1deadbeef\2",
        text,
        count=1,
    )
    if n != 1:
        raise AssertionError("ARCHITECTURE.md 里没有可替换的 Verification basis：DOC102 样本已经失效")
    path.write_text(new, encoding="utf-8")


# --- baseline 账本 ---------------------------------------------------------

LEDGER_REL = ".harness/baseline.txt"
ACCEPTED_REL = ".harness/accepted.json"


def write_text(root, rel, body):
    path = root / rel
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(body, encoding="utf-8")


# --- 探针夹具 -----------------------------------------------------------------
#
# 模板版本里夹具是仓库自带的一棵 `sample/` 假模块。移植到真实仓库后那棵树不存在，
# 于是 selftest 一进 layout 用例就 FileNotFoundError，后面所有用例（含已注册 scope 的）
# 一条都没跑——而「全绿」和「根本没跑」长得一模一样。
# 现在的口径：夹具在临时副本里现造，位置固定在 `internal/revprobe/`。探针只存在于
# 临时副本；除被测的那一条缺陷外，它必须对其他断言干净。

PROBE_DIR = "internal/revprobe"


def probe_go(root, body, name="probe.go"):
    """在临时副本里造一个探针包文件，返回它的相对路径。"""
    rel = f"{PROBE_DIR}/{name}"
    write_text(root, rel, body)
    return rel


def probe_pkg(body, pkg="revprobe"):
    """探针包的最小骨架：包注释 + package 子句。"""
    return f"// Package {pkg} exists only inside reverse-test temp copies.\npackage {pkg}\n\n{body}"


def add_cross_package_dup(root):
    """另一个包也有 Order 类型、receiver 名不同——不是同一个类型，不该报 LAY008。

    判据按 (包目录, 类型名) 聚合，这条守的就是那个「包目录」半边：只按类型名聚合时，
    两套 receiver 约定会被拼成一处矛盾，产出假阳性。
    """
    body = (
        "// Order is a distinct type in another package.\n"
        "type Order struct{}\n\n"
        "// Touch is a method with its own receiver name.\n"
        "func (x Order) Touch() {}\n"
    )
    write_text(root, "internal/revprobe/order.go", probe_pkg(body))
    write_text(root, "internal/revprobeother/order.go", probe_pkg(body, pkg="revprobeother"))


def ledger_line(scope, path, fingerprint, count):
    return f"{scope}\t{path}\t{fingerprint}\t{count}\n"


LEDGER_PREFIX = re.compile(r"^(?:新欠|基线内)（账本 \d+ 条）：")


def ledger_fingerprint(code, message):
    """与 scopes/baseline.py 同一条规则：code + 消息里数字抹成 #。

    测试里再写一遍是有意的：这是**契约**，不是实现细节。规则改了而这里没改，
    降级/新欠的判定就会静默漂——那时应该让这里红，而不是让断言悄悄跟着实现走。

    先剥掉 baseline 自己加的「新欠（账本 N 条）：」前缀：指纹算的是原始消息，
    带前缀去算出来的键永远对不上，账本内也就永远不会降级。
    """
    raw = LEDGER_PREFIX.sub("", message or "")
    return f"{code}:{''.join('#' if ch.isdigit() else ch for ch in raw)}"


def baseline_solo_case(name, scope, rel, code):
    """单查 baseline 不许编造建议：上游没跑时必须说「判不了」。

    它读的是其它 scope 已经报出来的 findings。`--scope baseline` 时上游是空集，
    「账本比现状多」会被算成正数——BASE014 于是把「上游没跑」误报成
    「老账已修掉一部分，可以刷新账本」。那是一条假建议，而刷新方式是手改文件。
    """
    COVERED.add("baseline")
    with tempfile.TemporaryDirectory(prefix="baseline-solo-") as tmp:
        root = copy_root(tmp)
        write_text(root, LEDGER_REL, ledger_line(scope, rel, f"{code}:x", 1))
        payload, _rc = run_verify(root, "baseline")
        codes = codes_of(payload)
        if "BASE014" in codes:
            raise AssertionError(
                f"{name}: 上游没跑却报 BASE014（假建议：老账已修掉一部分）。单查 baseline 时发现集恒为空，判定无从谈起"
            )
        na = payload["summary"].get("not_applicable") or []
        if not any(str(item).startswith("baseline") for item in na):
            raise AssertionError(f"{name}: 单查 baseline 应记 not_applicable，实际 {na}")
        print(f"PASS {name}: 判不了，不冒充通过")


def notes_case(name, expected_code, setup):
    """notes scope 的反向测试：一篇笔记一个缺陷，期望恰好报那个 code。"""
    COVERED.add("notes")
    with tempfile.TemporaryDirectory(prefix="notes-") as tmp:
        root = copy_root(tmp)
        setup(root)
        resync_derived(root)
        payload, rc = run_verify(root, "notes")
        codes = {f["code"] for f in payload["findings"] if f["severity"] == "ERROR"}
        if rc != 1 or codes != {expected_code}:
            raise AssertionError(f"{name}: 期望唯一 ERROR {expected_code}，实际 {sorted(codes)}，rc={rc}")
        print(f"PASS {name}: {expected_code}")


def baseline_error_case(name, expected_code, setup):
    """账本本身出错（格式 / 过期 / 只减不增）：只跑 baseline scope，期望唯一 ERROR。"""
    COVERED.add("baseline")
    with tempfile.TemporaryDirectory(prefix="go-base-") as tmp:
        root = copy_root(tmp)
        setup(root)
        payload, rc = run_verify(root, "baseline")
        codes = {finding["code"] for finding in payload["findings"] if finding["severity"] == "ERROR"}
        if rc != 1 or codes != {expected_code}:
            raise AssertionError(f"{name}: 期望唯一的 ERROR 是 {expected_code}，实际 {sorted(codes)}，rc={rc}")
        print(f"PASS {name}: {expected_code}")


def baseline_behavior_case(name, defect_setup, scope, rel, code):
    """账本内 → 降级 WARN；账本外 → 仍是 ERROR 且前缀「新欠」。"""
    COVERED.add(scope)
    with tempfile.TemporaryDirectory(prefix="go-base-behavior-") as tmp:
        root = copy_root(tmp)
        # 副本带着本仓库的账：accepted.json 里有 1 条既有豁免（llmtest 的 TST001）。
        # 本用例要写 1 条账本，总数会从 1 涨到 2，BASE013「只减不增」替样本多报一条 ERROR。
        # 清豁免会换回那条 TST001，所以顺手补上它缺的 _test.go：样本只测
        # 「账本内降级 / 账本外新欠」，其余欠账必须先清干净。
        write_text(root, ACCEPTED_REL, "[]\n")
        write_text(root, "internal/llm/llmtest/fake_test.go", "package llmtest\n")
        defect_setup(root)
        resync_derived(root)
        payload, rc = run_verify(root)
        hits = [f for f in payload["findings"] if f["severity"] == "ERROR" and f["code"] == code]
        if len(hits) != 1:
            raise AssertionError(f"{name}: 样本不干净，期望 1 条 {code}，实际 {len(hits)}")
        fingerprint = ledger_fingerprint(code, hits[0]["message"])

        write_text(root, LEDGER_REL, ledger_line(scope, rel, fingerprint, 1))
        payload, rc = run_verify(root)
        if rc != 0 or payload["summary"]["errors"] != 0:
            raise AssertionError(f"{name}: 账本内仍报 ERROR {payload['summary']['errors']} 条")
        kept = [f for f in payload["findings"] if f["code"] == code]
        if not kept or kept[0]["severity"] != "WARN" or not kept[0]["message"].startswith("基线内"):
            raise AssertionError(f"{name}: 账本内应降级为 WARN 且前缀「基线内」，实际 {kept}")

        write_text(root, LEDGER_REL, ledger_line(scope, rel, f"{code}:不存在的旧账", 1))
        payload, rc = run_verify(root)
        debt = [f for f in payload["findings"] if f["code"] == code and f["severity"] == "ERROR"]
        if rc != 1 or len(debt) != 1 or not debt[0]["message"].startswith("新欠"):
            raise AssertionError(f"{name}: 账本外应保持 ERROR 且前缀「新欠」，实际 {debt}")
        print(f"PASS {name}: 基线内 WARN / 新欠 ERROR")


def baseline_monotonic_case(name, scope, rel, code):
    """只减不增：旧账本已提交（total=1），涨到 2 必须 ERROR。没有 git 的场景另测。"""
    COVERED.add("baseline")
    with tempfile.TemporaryDirectory(prefix="go-base-mono-") as tmp:
        root = copy_root(tmp)
        line = ledger_line(scope, rel, f"{code}:旧账", 1)
        write_text(root, LEDGER_REL, line)
        git_init(root)
        write_text(root, LEDGER_REL, line + ledger_line(scope, rel, f"{code}:又一条", 1))
        payload, rc = run_verify(root, "baseline")
        codes = {f["code"] for f in payload["findings"] if f["severity"] == "ERROR"}
        if rc != 1 or codes != {"BASE013"}:
            raise AssertionError(f"{name}: 期望唯一 ERROR BASE013，实际 {sorted(codes)}，rc={rc}")
        print(f"PASS {name}: BASE013")


def main():
    positive_control()

    stage_scope_case("gates: stage.scopes 必须是已注册 scope", "ghost", "GATE001")
    reverse_case(
        "gates: AGENTS.md 规则编号必须连续",
        "gates",
        "GATE002",
        lambda root: replace_text(root, "AGENTS.md", "10. 库代码", "库代码"),
    )
    reverse_case(
        "gates: required field 为 null 不当作已填",
        "gates",
        "GATE003",
        lambda root: edit_json(
            root,
            ".harness/deliverables/gates/01-contract.json",
            lambda data: data.update({"owner": None}),
        ),
    )

    # conf：键名拼错必须报，不能静默忽略（静默忽略 = 整条扫描被关掉）
    reverse_case(
        "conf: 拼错的配置键不会被静默忽略",
        "conf",
        "CONF001",
        lambda root: edit_json(root, ".harness/config.json", lambda data: data.update({"go_srcx": "typo"})),
    )

    reverse_case(
        "gates: reject blocks later stages",
        "gates",
        "GATE004",
        lambda root: edit_json(
            root,
            ".harness/deliverables/gates/03-impl.json",
            lambda data: data.update(
                {
                    "result": "reject",
                    "rework": [{"issue": "go vet 报错", "action": "修", "rerun_stages": ["impl"]}],
                }
            ),
        ),
    )
    reverse_case(
        "gates: lefthook 多声明一个没有实现的 hook",
        "gates",
        "GATE008",
        lambda root: append_text(
            root,
            "lefthook.yml",
            "\npre-push:\n  jobs:\n    - name: x\n      run: sh .harness/git-hooks/pre-push\n",
        ),
    )
    reverse_case(
        "gates: 钩子没有执行位（git 会静默跳过）",
        "gates",
        "GATE008",
        lambda root: os.chmod(root / ".harness/git-hooks/commit-msg", 0o644),
    )
    reverse_case(
        "gates: lefthook 内联检查（第二份定义）",
        "gates",
        "GATE008",
        lambda root: replace_text(
            root,
            "lefthook.yml",
            "run: sh .harness/git-hooks/pre-commit",
            "run: go vet ./...",
        ),
    )
    reverse_case(
        "gates: 规范表引用不存在的断言代码",
        "gates",
        "GATE009",
        lambda root: append_text(
            root,
            ".harness/specs/standards.md",
            "\n| 假规范 | 假的 | `TST999` | 本项目 |\n",
        ),
    )
    reverse_case(
        "contract: interface without error codes",
        "contract",
        "CTR002",
        lambda root: edit_json(
            root,
            ".harness/deliverables/artifacts/contract.json",
            lambda data: data["interfaces"][0].update({"errors": []}),
        ),
    )
    reverse_case(
        "design: package dependency cycle",
        "design",
        "DES002",
        lambda root: edit_json(
            root,
            ".harness/deliverables/artifacts/design.json",
            lambda data: [
                pkg.update({"deps": ["internal/httpapi"]})
                for pkg in data["packages"]
                if pkg["name"] == "internal/order"
            ],
        ),
    )
    reverse_case(
        "docs: 文档点名的仓库路径不存在",
        "docs",
        "DOC101",
        lambda root: append_text(
            root,
            "ARCHITECTURE.md",
            "\n`internal/revprobe_missing` 是反向测试造的悬空引用：磁盘上没有这个包。\n",
        ),
    )
    reverse_case(
        "docs: 自称 current 却没有在历史里找得到的依据",
        "docs",
        "DOC102",
        break_verification_basis,
    )
    reverse_case(
        "layout: main.go too large",
        "layout",
        "LAY004",
        lambda root: append_text(
            root,
            "cmd/thooh/main.go",
            "".join(f"\n// pad {i}" for i in range(1000)) + "\n",
        ),
    )
    reverse_case(
        "layout: 导出符号缺 doc 注释",
        "layout",
        "LAY006",
        lambda root: probe_go(root, probe_pkg("func Undocumented() {}\n")),
    )
    reverse_case(
        "runtime: panic in library code",
        "runtime",
        "RUNT001",
        lambda root: probe_go(
            root,
            probe_pkg('// Boom panics on purpose.\nfunc Boom() {\n\tpanic("boom")\n}\n'),
        ),
    )
    reverse_case(
        "runtime: fmt.Errorf 丢掉错误链",
        "runtime",
        "RUNT003",
        lambda root: probe_go(
            root,
            probe_pkg(
                'import "fmt"\n\n'
                "// Wrap loses the chain.\n"
                'func Wrap(err error) error { return fmt.Errorf("read: %v", err) }\n'
            ),
        ),
    )
    reverse_case(
        "runtime: if err != nil 后直接 return nil",
        "runtime",
        "RUNT004",
        lambda root: probe_go(
            root,
            probe_pkg(
                'import "errors"\n\n'
                "// Swallow hides a local failure.\n"
                "func Swallow() error {\n"
                '\terr := errors.New("boom")\n'
                "\tif err != nil {\n"
                "\t\treturn nil\n"
                "\t}\n"
                "\treturn nil\n"
                "}\n"
            ),
        ),
    )
    # 误报守卫：code_lines 保留字面量原文（RUNT008 要读它），所以「禁调用」类
    # 断言必须自己抹掉字面量。下面几条都不该报——它们只是文案。
    clean_case(
        "runtime: 字面量里的 panic( / log.Fatal( / context.Background() 不是调用",
        "runtime",
        lambda root: probe_go(
            root,
            probe_pkg(
                'var _ = "库代码不许 panic( 见规范"\n'
                'var _ = "log.Fatal( 也不许"\n'
                'var _ = "context.Background() 不是调用"\n'
                'var _ = "time.Sleep( 只是文案"\n'
            ),
        ),
    )
    clean_case(
        "runtime: 外层结构体的 err 字段不是被包装的错误",
        "runtime",
        lambda root: probe_go(
            root,
            probe_pkg(
                'import "fmt"\n\n'
                "type box struct{ err error }\n\n"
                "// Notice formats a message; it wraps nothing.\n"
                'func Notice(name string) box { return box{err: fmt.Errorf("%s is unavailable", name)} }\n'
            ),
        ),
    )
    clean_case(
        "runtime: 回调入参 err 跳过一项不是吞错",
        "runtime",
        lambda root: probe_go(
            root,
            probe_pkg(
                'import (\n\t"io/fs"\n\t"path/filepath"\n)\n\n'
                "// Collect walks root, skipping entries it cannot read.\n"
                "func Collect(root string) ([]string, error) {\n"
                "\tvar out []string\n"
                "\terr := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {\n"
                "\t\tif err != nil {\n"
                "\t\t\treturn nil\n"
                "\t\t}\n"
                "\t\tout = append(out, path)\n"
                "\t\treturn nil\n"
                "\t})\n"
                "\treturn out, err\n"
                "}\n"
            ),
        ),
    )
    clean_case(
        "impl: 字面量里的 TODO 不是待办",
        "impl",
        lambda root: probe_go(root, probe_pkg('var _ = "TODO 这种写法本来就不行"\n')),
    )
    reverse_case(
        "impl: trailing whitespace",
        "impl",
        "IMP002",
        lambda root: probe_go(root, probe_pkg("var x = 1 // pad \n")),
    )
    reverse_case(
        "test: package without test file",
        "test",
        "TST001",
        lambda root: probe_go(root, probe_pkg("")),
    )
    warn_case(
        "test: t.Skip 没有给出理由",
        "test",
        "TST005",
        lambda root: probe_go(
            root,
            probe_pkg('import "testing"\n\nfunc TestSkip(t *testing.T) { t.Skip() }\n'),
            name="probe_test.go",
        ),
    )
    clean_case(
        "test: 带理由的 t.Skip 不算静默跳过",
        "test",
        lambda root: probe_go(
            root,
            probe_pkg('import "testing"\n\nfunc TestSkip(t *testing.T) { t.Skip("needs network") }\n'),
            name="probe_test.go",
        ),
    )
    reverse_case(
        "review: author self-approves",
        "review",
        "REV002",
        lambda root: edit_json(
            root,
            ".harness/deliverables/artifacts/review.json",
            lambda data: data["mrs"][0].update({"approvals": ["dev-a", "dev-b", "dev-c"]}),
        ),
    )
    reverse_case(
        "release: smoke test not green",
        "release",
        "REL003",
        lambda root: edit_json(
            root,
            ".harness/deliverables/artifacts/release.json",
            lambda data: data["smoke"].update({"passed": 10}),
        ),
    )

    reverse_case(
        "state: task points at unknown stage",
        "gates",
        "GATE007",
        lambda root: edit_json(
            root,
            ".harness/tasks/board.json",
            lambda data: data["tasks"][0].update({"stage": "not-a-stage"}),
        ),
    )
    reverse_case(
        "state: codebase guide edited by hand",
        "gates",
        "GUIDE001",
        lambda root: edit_json(
            root,
            ".harness/codebase-guide/index.json",
            lambda data: data["entries"].pop(0),
        ),
        resync=False,  # 这一例测的就是索引被改坏，不能同步
    )

    # --- 风格类断言（来源：CodeReviewComments / Uber Go Style Guide / project-layout）---

    clean_case(
        "layout: 同名类型跨包不合并 receiver",
        "layout",
        add_cross_package_dup,
    )
    reverse_case(
        "layout: receiver named this",
        "layout",
        "LAY008",
        lambda root: probe_go(
            root,
            probe_pkg(
                "// Thing is a probe type used by reverse tests.\n"
                "type Thing struct{}\n\n"
                "// Touch is a probe method used by reverse tests.\n"
                "func (this *Thing) Touch() {}\n"
            ),
        ),
    )
    reverse_case(
        "layout: mixed receiver types",
        "layout",
        "LAY009",
        lambda root: probe_go(
            root,
            probe_pkg(
                "// Thing is a probe type used by reverse tests.\n"
                "type Thing struct{}\n\n"
                "// Touch is a probe method used by reverse tests.\n"
                "func (t *Thing) Touch() {}\n\n"
                "// Size is a probe method used by reverse tests.\n"
                "func (t Thing) Size() int { return 0 }\n"
            ),
        ),
    )
    reverse_case(
        "layout: package comment detached by blank line",
        "layout",
        "LAY010",
        lambda root: probe_go(
            root,
            "// Package revprobe exists only inside reverse-test temp copies.\n\npackage revprobe\n",
        ),
    )
    reverse_case(
        "layout: src directory",
        "layout",
        "LAY011",
        lambda root: (root / "src").mkdir(),
    )
    warn_case(
        "layout: doc comment without closing period",
        "layout",
        "LAY012",
        lambda root: probe_go(
            root,
            probe_pkg("// Note is a note without a closing period\nfunc Note() {}\n"),
        ),
    )
    reverse_case(
        "runtime: error string capitalized",
        "runtime",
        "RUNT008",
        lambda root: probe_go(
            root,
            probe_pkg(
                'import "fmt"\n\n'
                "// Bad returns a capitalized error.\n"
                'func Bad() error { return fmt.Errorf("Bad thing") }\n'
            ),
        ),
    )
    reverse_case(
        "runtime: error variable without Err prefix",
        "runtime",
        "RUNT009",
        lambda root: probe_go(
            root,
            probe_pkg(
                'import "errors"\n\n'
                "// NotFound is a probe error variable.\n"
                'var NotFound = errors.New("not found")\n'
            ),
        ),
    )
    reverse_case(
        "runtime: init() in library code",
        "runtime",
        "RUNT010",
        lambda root: probe_go(root, probe_pkg("func init() {}\n")),
    )
    reverse_case(
        "impl: 证据 commit 不是当前 HEAD",
        "impl",
        "IMP006",
        lambda root: (
            git_init(root),
            edit_json(
                root,
                ".harness/deliverables/artifacts/impl.json",
                lambda data: data.update({"example": False, "commit": "deadbeef"}),
            ),
        ),
    )
    reverse_case(
        "test: 证据 commit 不是当前 HEAD",
        "test",
        "TST007",
        lambda root: (
            # 先把基线里的老账补上：`internal/llm/llmtest` 缺 _test.go 是账本内的一条，
            # 单查 `--scope test` 时 baseline scope 不跑，降级不会发生。留着它就是第二个
            # ERROR，样本就不干净了（一条缺陷只该产出一个 ERROR）。
            write_text(root, "internal/llm/llmtest/fake_test.go", "package llmtest\n"),
            git_init(root),
            edit_json(
                root,
                ".harness/deliverables/artifacts/test.json",
                lambda data: data.update({"example": False, "commit": "deadbeef"}),
            ),
        ),
    )
    reverse_case(
        "impl: stdlib and third-party in one import group",
        "impl",
        "IMP005",
        lambda root: probe_go(
            root,
            probe_pkg(
                "import (\n"
                '\t"example.com/revprobe/internal/thing"\n'
                '\t"time"\n'
                ")\n\n"
                "var _ = time.Second\n"
                "var _ = thing.Value\n"
            ),
        ),
    )
    evidence_tier_case(
        "impl: 证据还没生成（环境未就绪，不是新欠）",
        "impl",
        "IMP007",
        ".harness/deliverables/artifacts/impl.json",
    )
    evidence_tier_case(
        "test: 证据还没生成（环境未就绪，不是新欠）",
        "test",
        "TST008",
        ".harness/deliverables/artifacts/test.json",
    )

    # --- --fix：只修派生数据；不越界、不猜、没有回滚点就不动手 ---

    fix_case(
        "fix: 派生数据自动修好（GUIDE001，目标文件脏也能修）",
        lambda root: (git_init(root), mutate_guide(root)),
        0,
        check_guide_regenerated(),
    )
    fix_case(
        "fix: 派生索引自动修好（GATE010，手改的 INDEX 重新生成）",
        lambda root: (git_init(root), mutate_index(root)),
        0,
        check_index_regenerated(),
    )
    fix_case(
        "fix: 不越界（GATE006 不代劳补文件）",
        lambda root: ((root / GATE_DELIVERABLE).unlink(), git_init(root)),
        1,
        check_still_broken("GATE006", GATE_DELIVERABLE),
    )
    fix_case(
        "fix: 无关文件脏时拒绝动手",
        lambda root: (
            git_init(root),
            (root / "scratch.txt").write_text("wip\n", encoding="utf-8"),
        ),
        2,
        check_guide_matches_head(),
    )
    fix_case(
        "fix: 非 git 仓库拒绝动手",
        mutate_guide,
        2,
        check_guide_untouched(),
    )

    # --- baseline：账本自己也要被守 -----------------------------------------
    baseline_error_case(
        "baseline: 账本不是四列",
        "BASE011",
        lambda root: write_text(root, LEDGER_REL, "runtime\tinternal/order/service.go\tRUNT001:x\n"),
    )
    baseline_error_case(
        "baseline: accepted 缺负责人与复查日期",
        "BASE011",
        lambda root: write_text(
            root,
            ACCEPTED_REL,
            json.dumps(
                [
                    {
                        "scope": "conf",
                        "path": ".harness/config.json",
                        "fingerprint": "CONF001:x",
                        "count": 1,
                        "reason": "赶工",
                    }
                ],
                ensure_ascii=False,
            ),
        ),
    )
    baseline_error_case(
        "baseline: accepted 的 reason/owner 不能为 null",
        "BASE011",
        lambda root: write_text(
            root,
            ACCEPTED_REL,
            json.dumps(
                [
                    {
                        "scope": "conf",
                        "path": ".harness/config.json",
                        "fingerprint": "CONF001:x",
                        "count": 1,
                        "reason": None,
                        "owner": None,
                        "review_by": "2099-01-01",
                    }
                ],
                ensure_ascii=False,
            ),
        ),
    )
    baseline_error_case(
        "baseline: accepted 已过复查日期",
        "BASE012",
        lambda root: write_text(
            root,
            ACCEPTED_REL,
            json.dumps(
                [
                    {
                        "scope": "conf",
                        "path": ".harness/config.json",
                        "fingerprint": "CONF001:x",
                        "count": 1,
                        "reason": "赶工",
                        "owner": "reverse",
                        "review_by": "2020-01-01",
                    }
                ],
                ensure_ascii=False,
            ),
        ),
    )
    baseline_behavior_case(
        "baseline: 账本内降级 / 账本外新欠",
        lambda root: edit_json(root, ".harness/config.json", lambda data: data.update({"go_srcx": "typo"})),
        "conf",
        ".harness/config.json",
        "CONF001",
    )
    reverse_case(
        "gates: 只有反思工单能写 stage='-'",
        "gates",
        "GATE007",
        lambda root: edit_json(
            root,
            ".harness/tasks/board.json",
            lambda d: d["tasks"].append(
                {
                    "id": "T-999",
                    "title": "手写工单却把 stage 写成 -",
                    "owner": "dev-a",
                    "stage": "-",
                    "status": "todo",
                    "updated": "2026-10-26",
                    "origin": "manual",
                }
            ),
        ),
    )
    # 派生数据先同步（副本缺 tests/ 会让代码索引漂移），再把 INDEX 手改坏：
    # 那正是被测的缺陷，不能再同步回去。
    reverse_case(
        "gates: 手改派生索引",
        "gates",
        "GATE010",
        lambda root: (resync_derived(root), mutate_index(root)),
        resync=False,
    )
    reverse_case(
        "gates: rules_version 不是日期（没有日期就没有保质期）",
        "gates",
        "GATE011",
        lambda root: edit_json(root, CONFIG_REL, lambda d: d.update({"rules_version": "2026-10"})),
    )
    reverse_case(
        "gates: 规则集超过保质期上限",
        "gates",
        "GATE011",
        lambda root: edit_json(
            root,
            CONFIG_REL,
            lambda d: d.update(
                {"rules_version": (date.today() - timedelta(days=120)).isoformat()}
            ),
        ),
    )
    warn_contains_case(
        "gates: 规则集进入 WARN 窗口（限时而非禁止）",
        "gates",
        "GATE011",
        lambda root: edit_json(
            root,
            CONFIG_REL,
            lambda d: d.update({"rules_version": (date.today() - timedelta(days=70)).isoformat()}),
        ),
    )
    reverse_case(
        "gates: 声明了技能却没装机（block 写法）",
        "gates",
        "SKL001",
        lambda root: replace_text(root, DECLARED_REL, "declared: []", "declared:\n- revprobe-flow"),
    )
    reverse_case(
        "gates: 声明了技能却没装机（flow 写法）",
        "gates",
        "SKL001",
        lambda root: replace_text(root, DECLARED_REL, "declared: []", "declared: [revprobe-flow]"),
    )
    reverse_case(
        "gates: 声明账本键名拼错（对账会恒真）",
        "gates",
        "SKL001",
        lambda root: replace_text(root, DECLARED_REL, "declared: []", "declare: []"),
    )
    reverse_case(
        "gates: 装了技能却没挂号（多一个也报）",
        "gates",
        "SKL002",
        lambda root: write_text(
            root,
            "skills/revprobe-flow/SKILL.md",
            "---\nname: revprobe-flow\ndescription: 反向测试用的占位流程\n---\n\n只在临时副本里存在。\n",
        ),
    )
    # 边界（EVIDENCE 常量）也要有反例：证据文件缺失归 impl/test scope 判，
    # GATE006 不许再报一条——同一条缺失两套口径，交付门就不知道该信谁。
    clean_case(
        "gates: 证据文件缺失不由 GATE006 重复报",
        "gates",
        lambda root: (root / ".harness/deliverables/artifacts/impl.json").unlink(),
    )
    notes_case(
        "notes: 孤儿笔记（没人链进来）",
        "NTS001",
        lambda root: write_text(
            root,
            ".harness/specs/notes/proposed/2026-01-01-orphan.md",
            "---\ntitle: 没人引用的决策\ndate: 2026-01-01\nstatus: proposed\n"
            "scope: internal.order\nsummary: 写了但没有任何文档链进来\n---\n\n"
            "## 不显然之处\n\n这条只在当前文件里存在。\n",
        ),
    )
    notes_case(
        "notes: 状态与目录不一致",
        "NTS002",
        lambda root: (
            write_text(
                root,
                ".harness/specs/notes/implemented/2026-01-02-misplaced.md",
                "---\ntitle: 位置与字段对不上\ndate: 2026-01-02\nstatus: proposed\n"
                "scope: internal.order\nsummary: 目录说已落地，字段说还没拍\n---\n\n"
                "## 不显然之处\n\n状态是位置，字段只是投影。\n",
            ),
            write_text(
                root,
                ".harness/memory/decisions.md",
                "# 决策记录（全仓级）\n\n"
                "- 2026-01-02 位置与字段对不上（见 .harness/specs/notes/implemented/2026-01-02-misplaced.md）\n",
            ),
        ),
    )
    baseline_monotonic_case("baseline: 总数上升即 ERROR", "conf", ".harness/config.json", "CONF001")
    baseline_solo_case("baseline: 单查不许编造「可以刷新账本」", "conf", ".harness/config.json", "CONF001")
    worktree_case("worktree: 任务已结束却还留着树", "done", "WT001", "ERROR", 1)
    worktree_case("worktree: 树开了任务还是 todo", "todo", "WT002", "WARN", 0)

    registered = registered_scopes()
    missing = sorted(registered - COVERED)
    if missing:
        raise AssertionError(f"这些注册 scope 没有反向用例：{missing}（新增 scope 必须同批加一条）")
    if re.search(r"[\"']sample/", Path(__file__).read_text(encoding="utf-8")):
        raise AssertionError(
            "反向用例仍指向模板的 sample/ 假模块：移植后那棵树不存在，用例会在 mutate 阶段崩，"
            "而崩掉的位置之后的用例一条都不会跑。夹具请用 probe_go() 在临时副本里现造"
        )
    print(f"PASS scope coverage: {len(COVERED)}/{len(registered)}")
    if SKIPPED:
        print(f"SKIP {len(SKIPPED)} 条：scope 未注册，无断言可跑（不是通过）")
        for item in SKIPPED:
            print(f"       - {item}")

    print("ALL REVERSE TESTS PASSED")


if __name__ == "__main__":
    try:
        main()
    except AssertionError as exc:
        print(f"FAIL: {exc}", file=sys.stderr)
        sys.exit(1)
