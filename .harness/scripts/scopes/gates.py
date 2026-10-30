"""gates: 入口形状 + 流程契约（workflow/*.json）+ 门记录 + 账本 + 状态层 + discovery 块。

阶段不再写死在本文件里：`workflow/flow.json` 是唯一事实源，
`transitions.json` 定义结果状态机，`contract.json` 定义门记录必填字段与账本位置。

本文件还管两件「入口说了但没人核」的事：INDEX.md 的派生一致性（GATE010）、
规则集保质期（GATE011）、可安装流程的声明 ↔ 磁盘双向对账（SKL001/SKL002）。
"""
import datetime
import json
import os
import re
from pathlib import Path

from .common import (
    add,
    as_dict,
    as_list,
    build_guide,
    check_fields,
    check_lessons,
    load_json,
    parse_date,
    text,
    validate_change,
    validate_exception,
    warn_example,
)

NAME = "gates"
HARNESS = ".harness"
FLOW = f"{HARNESS}/workflow/flow.json"
TRANSITIONS = f"{HARNESS}/workflow/transitions.json"
CONTRACT = f"{HARNESS}/workflow/contract.json"
BOARD = f"{HARNESS}/tasks/board.json"
LESSONS = f"{HARNESS}/memory/lessons.md"
GUIDE = f"{HARNESS}/codebase-guide/index.json"
ORIGINS = ("manual", "reflect")
TASK_STATUS = ("todo", "doing", "blocked", "done")
AGENTS_MAX_LINES = 150
HOOKS_DIR = f"{HARNESS}/git-hooks"
LEFTHOOK = "lefthook.yml"
# lefthook 顶层键里哪些是 git hook。其余（min_version / skip_output / extends / remotes / output）
# 是配置项，不参与比对——不筛就会把配置项当成「多出来的 hook」误报。
GIT_HOOKS = {
    "applypatch-msg", "pre-applypatch", "post-applypatch", "pre-commit",
    "pre-merge-commit", "prepare-commit-msg", "commit-msg", "post-commit",
    "pre-rebase", "post-checkout", "post-merge", "pre-push", "pre-receive",
    "update", "post-receive", "post-update", "reference-transaction",
    "push-to-checkout", "pre-auto-gc", "post-rewrite", "sendemail-validate",
    "post-index-change",
}
TOP_KEY = re.compile(r"^([a-z][a-z0-9-]*):\s*$")
SPECS = f"{HARNESS}/specs/standards.md"
# 规范表里提到的断言代码；代码里的定义形如 add(..., "GATE001", ...) 或 ("CM001", ...)
CODE_IN_DOC = re.compile(r"\b([A-Z]{3,5}\d{3})\b")
CODE_LITERAL = re.compile(r"[\"']([A-Z]{3,5}\d{3})[\"']")
INDEX = f"{HARNESS}/INDEX.md"
DECLARED = f"{HARNESS}/workflow/skills.declared.yaml"
SKILLS_DIR = "skills"
CONFIG = f"{HARNESS}/config.json"
# 规则集保质期：满 60 天提醒复核（WARN），满 90 天没重新确认就是 ERROR。
# 分两档而不是到点就拦，是因为「旧」不等于「错」——拦下的代价是逼人只改日期不改内容。
RULES_WARN_DAYS = 60
RULES_ERROR_DAYS = 90
# 工具链证据（`just evidence` 生成，绑定生成时的 HEAD）不入库：入库即每次提交都过期。
# 它们的「在不在」由 impl / test scope 按环境未就绪分档判（IMP007 / TST008），这里不重复判——
# 同一条缺失一会儿 WARN 一会儿 ERROR，等于给一个对象两套口径，而交付门（--strict）只认一处。
EVIDENCE = (f"{HARNESS}/deliverables/artifacts/impl.json", f"{HARNESS}/deliverables/artifacts/test.json")


def run(ctx, findings):
    root = Path(ctx["root"])
    # 这三条与 flow.json 无关，放在前面：流程契约坏了也不该顺带把 discovery 块一起免检。
    check_index(root, findings)
    check_skills(root, findings)
    check_rules_version(root, findings)
    flow = load_json(root, FLOW, NAME, findings, "GATE001")
    transitions = load_json(root, TRANSITIONS, NAME, findings, "GATE001")
    contract = load_json(root, CONTRACT, NAME, findings, "GATE001")
    if not isinstance(flow, dict) or not isinstance(transitions, dict) or not isinstance(contract, dict):
        return

    stages = check_flow(flow, findings)
    if not stages:
        return
    check_stage_scopes(stages, ctx.get("registry"), findings)
    check_agents(root, stages, findings)
    check_hooks(root, findings)
    check_specs(root, findings)

    version = flow.get("version")
    gate_fields = [f for f in as_list(contract.get("gate_fields")) if isinstance(f, str)]
    if not gate_fields:
        add(findings, "ERROR", NAME, CONTRACT, 1, "GATE001", "contract.json 缺 gate_fields")

    records = {}
    for stage in stages:
        rel = f"{HARNESS}/deliverables/gates/{stage['gate']}"
        data = load_json(root, rel, NAME, findings, "GATE001")
        if data is None:
            continue
        warn_example(data, rel, NAME, findings, ctx["strict"])
        records[stage["id"]] = data
        check_gate(data, rel, stage, version, gate_fields, transitions, findings)
        check_deliverable(root, stage, findings)

    check_order(stages, records, transitions, findings)
    check_ledgers(root, contract, findings)
    check_state(root, [s["id"] for s in stages], findings)


def check_flow(flow, findings):
    version = flow.get("version")
    if not text(version):
        add(findings, "ERROR", NAME, FLOW, 1, "GATE001", "flow.json 缺 version")
    stages = [s for s in as_list(flow.get("stages")) if isinstance(s, dict)]
    if not stages:
        add(findings, "ERROR", NAME, FLOW, 1, "GATE001", "flow.json 的 stages 为空")
        return []
    seen_ids, seen_gates = set(), set()
    for stage in stages:
        check_fields(stage, ("id", "order", "name", "gate", "deliverable", "scopes"),
                     NAME, FLOW, findings, "GATE001", "stage.")
        sid = stage.get("id")
        if sid in seen_ids:
            add(findings, "ERROR", NAME, FLOW, 1, "GATE001", f"stage id 重复: {sid!r}")
        seen_ids.add(sid)
        if stage.get("gate") in seen_gates:
            add(findings, "ERROR", NAME, FLOW, 1, "GATE001", f"gate 文件重复: {stage.get('gate')!r}")
        seen_gates.add(stage.get("gate"))
    orders = []
    for s in stages:
        order = s.get("order")
        if isinstance(order, int):
            orders.append(order)
    orders.sort()
    if orders != list(range(1, len(stages) + 1)):
        add(findings, "ERROR", NAME, FLOW, 1, "GATE001",
            f"stage.order 必须是 1..{len(stages)} 的连续整数，实际 {orders}")
    return sorted(stages, key=lambda s: s.get("order", 0))


def check_stage_scopes(stages, registry, findings):
    """flow.json 的 stage.scopes 必须是 verify.py 真注册的 scope。

    只在 AGENTS.md 写 `scope=ghost` 不算数：入口声明了、调度器没执行，
    就是「声明即承诺」的假绿灯。
    """
    if not registry:
        return
    known = set(registry)
    for stage in stages:
        for scope in as_list(stage.get("scopes")):
            if scope not in known:
                add(findings, "ERROR", NAME, FLOW, 1, "GATE001",
                    f"stage {stage.get('id')!r} 声明了未注册的 scope {scope!r}："
                    f"verify.py 不会执行它。已注册：{', '.join(sorted(known))}")


def check_agents(root, stages, findings):
    path = root / "AGENTS.md"
    rel = "AGENTS.md"
    if not path.is_file():
        add(findings, "ERROR", NAME, rel, 1, "GATE002", "缺少 AGENTS.md")
        return
    content = path.read_text(encoding="utf-8")
    lines = content.splitlines()
    if len(lines) > AGENTS_MAX_LINES:
        add(findings, "ERROR", NAME, rel, 1, "GATE002",
            f"AGENTS.md 超过 {AGENTS_MAX_LINES} 行（{len(lines)}）")
    for token in ("<!-- agents: scope=. parent= -->", "阶段路由", "scope=", "just check", "人判项"):
        if token not in content:
            add(findings, "ERROR", NAME, rel, 1, "GATE002", f"AGENTS.md 缺少 {token!r}")
    scope_tokens = ["gates"]
    for stage in stages:
        for scope in as_list(stage.get("scopes")):
            if scope not in scope_tokens:
                scope_tokens.append(scope)
    for scope in scope_tokens:
        if f"scope={scope}" not in content:
            add(findings, "ERROR", NAME, rel, 1, "GATE002", f"AGENTS.md 未路由 scope={scope}")
    for required in (
        FLOW,
        f"{HARNESS}/workflow/README.md",
        f"{HARNESS}/scripts/verify.py",
        CONFIG,
    ):
        if not (root / required).is_file():
            add(findings, "ERROR", NAME, rel, 1, "GATE002", f"目录地图指向的 {required} 不存在")
    for idx, line in enumerate(lines, 1):
        for target in re.findall(r"\[[^\]]*\]\(([^)\s]+)\)", line):
            if target.startswith(("http://", "https://", "mailto:", "#")):
                continue
            rel_target = target.split("#", 1)[0].split("?", 1)[0]
            if rel_target and not (root / rel_target).exists():
                add(findings, "ERROR", NAME, rel, idx, "GATE002",
                    f"AGENTS.md 相对链接指向不存在的文件: {target}")
    check_rule_numbers(content, rel, findings)


def check_rule_numbers(content, rel, findings):
    """硬规则编号必须连续：删掉一条却留着 18→20 是肉眼可见的断裂。"""
    start = re.search(r"^##\s+硬规则\s*$", content, re.M)
    if not start:
        return
    tail = content[start.end():]
    nxt = re.search(r"^##\s+", tail, re.M)
    body = tail[:nxt.start()] if nxt else tail
    nums = [int(n) for n in re.findall(r"^(\d+)\.\s", body, re.M)]
    if nums != list(range(1, len(nums) + 1)):
        add(findings, "ERROR", NAME, rel, 1, "GATE002",
            f"硬规则编号不连续：{nums}，期望 1..{len(nums)}——删/并规则时把编号一起改")


def check_hooks(root, findings):
    """GATE008：钩子只有一份实现，且它真的会被 git 调用。

    lefthook 只决定「什么时候跑」，跑什么一律在 `.harness/git-hooks/` 里。
    两套钩子并存时，只要有一边多一个 hook，那个 hook 就只在装了它的机器上生效——
    漂了没人发现，因为「我这儿是绿的」。

    另一条更隐蔽：钩子文件没有执行位时 git 直接跳过，不报错。
    装了、看着在、实际没跑，比没装更危险。
    """
    hooks_dir = root / HOOKS_DIR
    if not hooks_dir.is_dir():
        add(findings, "ERROR", NAME, HOOKS_DIR, 0, "GATE008",
            f"缺 {HOOKS_DIR}/：提交门禁没有载体，just init 也无处可指")
        return

    native = {p.name for p in hooks_dir.iterdir() if p.is_file() and not p.name.startswith(".")}
    if not native:
        add(findings, "ERROR", NAME, HOOKS_DIR, 0, "GATE008",
            f"{HOOKS_DIR}/ 里没有任何钩子脚本：门禁只剩 just check 这一道，靠人记得跑")
    for name in sorted(native):
        path = hooks_dir / name
        if os.name != "nt" and not os.access(path, os.X_OK):
            add(findings, "ERROR", NAME, f"{HOOKS_DIR}/{name}", 0, "GATE008",
                "钩子没有执行位：git 会静默跳过它（装了但没跑）。chmod +x 修")

    config = root / LEFTHOOK
    if not config.is_file():
        return  # 只有一套钩子，不存在漂移
    declared = set()
    for idx, line in enumerate(config.read_text(encoding="utf-8").splitlines(), 1):
        stripped = line.strip()
        if not stripped or stripped.startswith("#"):
            continue
        top = TOP_KEY.match(line)
        if top and top.group(1) in GIT_HOOKS:
            declared.add(top.group(1))
        if stripped.startswith("run:") and f"{HOOKS_DIR}/" not in stripped:
            add(findings, "ERROR", NAME, LEFTHOOK, idx, "GATE008",
                "job 必须委托给 .harness/git-hooks/ 的脚本：在 YAML 里内联检查，"
                "等于给门禁开第二份定义，改一处就漂一处")
    for hook in sorted(native - declared):
        add(findings, "ERROR", NAME, LEFTHOOK, 1, "GATE008",
            f"{HOOKS_DIR}/{hook} 没有对应的 lefthook hook：用 lefthook 的人不会跑它")
    for hook in sorted(declared - native):
        add(findings, "ERROR", NAME, LEFTHOOK, 1, "GATE008",
            f"lefthook 声明了 {hook}，但 {HOOKS_DIR}/ 下没有同名脚本：这条钩子无实现")


def check_specs(root, findings):
    """GATE009：规范表引用的断言代码必须真的存在。

    `specs/standards.md` 是「哪条规范由谁判」的唯一对照。往里写一个不存在的代码，
    读的人会以为有断言在管——这比不写更糟，因为它看起来有人负责。
    只判这一个方向：表里有、代码里没有。反方向（代码有、表里没写）是文档覆盖问题，
    不是谎报，见本文件末尾的说明。
    """
    doc = root / SPECS
    if not doc.is_file():
        add(findings, "ERROR", NAME, SPECS, 0, "GATE009",
            f"缺 {SPECS}：规范没有对照表，规则散在 AGENTS.md 和人的记忆里")
        return
    emitted = set()
    scripts = root / HARNESS / "scripts"
    for path in sorted(scripts.rglob("*.py")):
        emitted.update(CODE_LITERAL.findall(path.read_text(encoding="utf-8")))
    for idx, line in enumerate(doc.read_text(encoding="utf-8").splitlines(), 1):
        for code in CODE_IN_DOC.findall(line):
            if code not in emitted:
                add(findings, "ERROR", NAME, SPECS, idx, "GATE009",
                    f"规范表引用了 {code}，但没有任何 scope 产出这个代码："
                    "写了个不存在的断言，等于宣称有人管")


def check_gate(data, rel, stage, version, gate_fields, transitions, findings):
    check_fields(data, tuple(gate_fields), NAME, rel, findings, "GATE003")
    if data.get("stage") != stage["id"]:
        add(findings, "ERROR", NAME, rel, 1, "GATE003",
            f"stage 应为 {stage['id']!r}，实际 {data.get('stage')!r}")
    if data.get("process_version") != version:
        add(findings, "ERROR", NAME, rel, 1, "GATE003",
            f"process_version 与 workflow/flow.json 不一致（{data.get('process_version')!r} != {version!r}）")
    if parse_date(data.get("date")) is None:
        add(findings, "ERROR", NAME, rel, 1, "GATE003", "date 不是 YYYY-MM-DD")
    result = data.get("result")
    allowed = [r for r in as_list(transitions.get("results")) if isinstance(r, str)]
    if result not in allowed:
        add(findings, "ERROR", NAME, rel, 1, "GATE003",
            f"result 必须是 {allowed}，实际 {result!r}")
        return
    requires = as_dict(transitions.get("requires")).get(result) or []
    for key in requires:
        if not as_list(data.get(key)):
            add(findings, "ERROR", NAME, rel, 1, "GATE003", f"{result} 必须有 {key}")
    for exc in as_list(data.get("exceptions")):
        if not isinstance(exc, dict):
            add(findings, "ERROR", NAME, rel, 1, "GATE004", "exceptions 的条目必须是对象")
            continue
        validate_exception(exc, NAME, rel, findings, "GATE004")


def check_deliverable(root, stage, findings):
    rel = f"{HARNESS}/deliverables/{stage['deliverable']}"
    if rel in EVIDENCE:
        return
    if not (root / rel).is_file():
        add(findings, "ERROR", NAME, rel, 1, "GATE006",
            f"阶段 {stage['id']} 声明了交付物 {stage['deliverable']}，但文件不存在")


def check_order(stages, records, transitions, findings):
    blocking = [r for r in as_list(transitions.get("blocking")) if isinstance(r, str)]
    blocked = False
    for stage in stages:
        data = records.get(stage["id"])
        if data is None:
            blocked = True
            continue
        result = data.get("result")
        if blocked and result not in blocking:
            add(findings, "ERROR", NAME, f"{HARNESS}/deliverables/gates/{stage['gate']}", 1, "GATE004",
                f"前序阶段未通过，{stage['id']} 不能为 {result}")
        if result in blocking:
            blocked = True


def check_ledgers(root, contract, findings):
    ledgers = as_dict(contract.get("ledgers"))
    changes_rel = f"{HARNESS}/{ledgers.get('changes', 'deliverables/ledgers/changes.json')}"
    exceptions_rel = f"{HARNESS}/{ledgers.get('exceptions', 'deliverables/ledgers/exceptions.json')}"
    changes = load_json(root, changes_rel, NAME, findings, "GATE005")
    if isinstance(changes, list):
        seen = set()
        for change in changes:
            if not isinstance(change, dict):
                add(findings, "ERROR", NAME, changes_rel, 1, "GATE005", "change 条目必须是对象")
                continue
            cid = change.get("id")
            if cid in seen:
                add(findings, "ERROR", NAME, changes_rel, 1, "GATE005", f"change id 重复: {cid!r}")
            seen.add(cid)
            validate_change(change, NAME, changes_rel, findings, "GATE005")
            if change.get("type") == "contract" and len(as_list(change.get("notified"))) < 2:
                add(findings, "ERROR", NAME, changes_rel, 1, "GATE005",
                    f"change {cid!r} 是契约变更，notified 至少要有上下游两方")
    elif changes is not None:
        add(findings, "ERROR", NAME, changes_rel, 1, "GATE005", "changes.json 必须是数组")

    exceptions = load_json(root, exceptions_rel, NAME, findings, "GATE005")
    if isinstance(exceptions, list):
        seen = set()
        for exc in exceptions:
            if not isinstance(exc, dict):
                add(findings, "ERROR", NAME, exceptions_rel, 1, "GATE005", "exception 条目必须是对象")
                continue
            eid = exc.get("id")
            if eid in seen:
                add(findings, "ERROR", NAME, exceptions_rel, 1, "GATE005", f"exception id 重复: {eid!r}")
            seen.add(eid)
            validate_exception(exc, NAME, exceptions_rel, findings, "GATE005")
    elif exceptions is not None:
        add(findings, "ERROR", NAME, exceptions_rel, 1, "GATE005", "exceptions.json 必须是数组")


def check_state(root, stage_ids, findings):
    board = load_json(root, BOARD, NAME, findings, "GATE007")
    if isinstance(board, dict):
        tasks = as_list(board.get("tasks"))
        if not tasks:
            add(findings, "ERROR", NAME, BOARD, 1, "GATE007", "tasks 为空：看板至少要有在做的任务")
        seen = set()
        for task in tasks:
            if not isinstance(task, dict):
                add(findings, "ERROR", NAME, BOARD, 1, "GATE007", "task 条目必须是对象")
                continue
            check_fields(task, ("id", "title", "owner", "stage", "status", "updated"),
                         NAME, BOARD, findings, "GATE007", "task.")
            tid = task.get("id")
            if tid in seen:
                add(findings, "ERROR", NAME, BOARD, 1, "GATE007", f"task id 重复: {tid!r}")
            seen.add(tid)
            origin = task.get("origin", "manual")
            if origin not in ORIGINS:
                add(findings, "ERROR", NAME, BOARD, 1, "GATE007",
                    f"task {tid!r} 的 origin {origin!r} 必须是 {list(ORIGINS)}")
            elif origin == "reflect":
                # 反思产出的工单往往不属任何阶段，用 "-" 明示「没绑阶段」。
                if not str(task.get("origin_ref", "")).strip():
                    add(findings, "ERROR", NAME, BOARD, 1, "GATE007",
                        f"task {tid!r} 是反思工单，必须带 origin_ref（指出它补哪个缺口）")
            elif task.get("stage") not in stage_ids:
                add(findings, "ERROR", NAME, BOARD, 1, "GATE007",
                    f"task {tid!r} 的 stage {task.get('stage')!r} 不在 flow.json 里。"
                    "只有 origin=reflect 的工单才允许 stage='-'")
            if task.get("status") not in TASK_STATUS:
                add(findings, "ERROR", NAME, BOARD, 1, "GATE007",
                    f"task {tid!r} 的 status 必须是 {list(TASK_STATUS)}")
            if parse_date(task.get("updated")) is None:
                add(findings, "ERROR", NAME, BOARD, 1, "GATE007", f"task {tid!r} 的 updated 不是 YYYY-MM-DD")

    lessons = root / LESSONS
    if not lessons.is_file():
        add(findings, "ERROR", NAME, LESSONS, 1, "GATE007", "缺 memory/lessons.md")
    else:
        check_lessons(lessons.read_text(encoding="utf-8"), NAME, LESSONS, findings, "GATE007")

    guide_path = root / GUIDE
    if not guide_path.is_file():
        add(findings, "ERROR", NAME, GUIDE, 1, "GUIDE001",
            "缺 codebase-guide/index.json；跑 python3 .harness/scripts/gen_guide.py 生成")
        return
    try:
        current = json.loads(guide_path.read_text(encoding="utf-8"))
    except json.JSONDecodeError as exc:
        add(findings, "ERROR", NAME, GUIDE, 1, "GUIDE001", f"index.json 解析失败: {exc}")
        return
    if current != build_guide(root):
        add(findings, "ERROR", NAME, GUIDE, 1, "GUIDE001",
            "索引与磁盘不一致（人手改过或忘了重新生成）：跑 gen_guide.py")


def check_index(root, findings):
    """GATE010：INDEX.md 必须等于现场重算的字节。

    只判「存在」或「比上次新」都不算——派生产物的断言形式只有一种：重算一遍，逐字节比。
    手改 INDEX 写一句「哪条规则没人守」，这句话就再也判不回来了，而它恰好是别人据此
    决定要不要补断言的依据。
    """
    try:
        import gen_index
    except ImportError as exc:
        add(findings, "ERROR", NAME, INDEX, 1, "GATE010",
            f"gen_index.py 导不进来（{exc}）：索引新鲜度判不了，不按通过处理")
        return
    try:
        expected = gen_index.render(root)
    except Exception as exc:  # 渲染失败要说出来，静默跳过等于给索引发绿灯
        add(findings, "ERROR", NAME, INDEX, 1, "GATE010", f"重算 INDEX 失败（{exc}）：判不了，不按通过处理")
        return
    path = root / INDEX
    if not path.is_file():
        add(findings, "ERROR", NAME, INDEX, 1, "GATE010",
            f"缺 {INDEX}：跑 python3 .harness/scripts/gen_index.py")
        return
    if path.read_text(encoding="utf-8") != expected:
        add(findings, "ERROR", NAME, INDEX, 1, "GATE010",
            "INDEX.md 与现场重算的字节不一致（手改过，或改了 scopes/registry 忘了重新生成）："
            "跑 python3 .harness/scripts/gen_index.py，或 just fix")


def check_rules_version(root, findings):
    """GATE011：规则集保质期。旧不等于错，但「没人再看它」必须报出来。

    日期人住在 config.json，不取 today：取 today 的派生索引天天漂移，幂等就没了。
    """
    config = load_json(root, CONFIG, NAME, findings, "GATE011")
    if config is None:
        return
    raw = as_dict(config).get("rules_version")
    confirmed = parse_date(raw)
    if confirmed is None:
        add(findings, "ERROR", NAME, CONFIG, 1, "GATE011",
            f"rules_version = {raw!r} 不是 YYYY-MM-DD：没有日期就没有保质期，这条规则集永远不过期")
        return
    age = (datetime.date.today() - confirmed).days
    if age > RULES_ERROR_DAYS:
        add(findings, "ERROR", NAME, CONFIG, 1, "GATE011",
            f"规则集自 {raw} 起 {age} 天没重新确认（上限 {RULES_ERROR_DAYS}）："
            "复核 .harness/specs/standards.md 与 AGENTS.md 是否仍与代码一致，"
            "再把 rules_version 改成今天")
    elif age > RULES_WARN_DAYS:
        add(findings, "WARN", NAME, CONFIG, 1, "GATE011",
            f"规则集已 {age} 天没重新确认，{RULES_ERROR_DAYS - age} 天后转 ERROR")


def check_skills(root, findings):
    """可安装流程的声明 ↔ 磁盘双向对账。

    两个方向、两个 code，按侧分：声明侧坏 = SKL001（写了名字却没装机），
    磁盘侧坏 = SKL002（装了却没在账本挂号，或目录里根本没有 SKILL.md）。
    合成一个 code 就分不出「谁欠谁」，而这两个的修法相反。

    磁盘侧口径是 `skills/<名>/SKILL.md` 存在，不是 `skills/<名>/` 存在：只建目录没装
    SKILL.md 时宿主不会加载它，按目录算会给一条假绿灯。

    账本文件不存在 = 本仓库没有可安装流程（布局表里 skills/ 是「按需」），两侧皆空，
    没有可对账的东西；这不是通过，也不是欠账，所以什么也不报。
    """
    declared_path = root / DECLARED
    if not declared_path.is_file():
        return
    try:
        import gen_index
    except ImportError as exc:
        add(findings, "ERROR", NAME, DECLARED, 1, "SKL001",
            f"读声明账本要靠 gen_index.py，它导不进来（{exc}）：对账判不了，不按通过处理")
        return
    declared = gen_index.declared_skills(root)
    if "declared:" not in declared_path.read_text(encoding="utf-8"):
        add(findings, "ERROR", NAME, DECLARED, 1, "SKL001",
            f"{DECLARED} 里没有 declared: 键：键名拼错时账本会被读成「一个都没声明」，"
            "于是双向对账恒真——看起来有人守，实际什么都没有")
        return
    skills_dir = root / SKILLS_DIR
    installed = set()
    if skills_dir.is_dir():
        for entry in sorted(skills_dir.iterdir()):
            if not entry.is_dir() or entry.name.startswith("."):
                continue
            if (entry / "SKILL.md").is_file():
                installed.add(entry.name)
            else:
                add(findings, "ERROR", NAME, f"{SKILLS_DIR}/{entry.name}", 1, "SKL002",
                    f"{SKILLS_DIR}/{entry.name}/ 没有 SKILL.md：宿主按目录名加载流程，"
                    "没装成 skill 的目录既不算装机，也不该进声明账本")
    for name in sorted(set(declared) - installed):
        add(findings, "ERROR", NAME, DECLARED, 1, "SKL001",
            f"声明了 {name!r}，但 {SKILLS_DIR}/{name}/SKILL.md 不存在：没装机（少一个也报）")
    for name in sorted(installed - set(declared)):
        add(findings, "ERROR", NAME, DECLARED, 1, "SKL002",
            f"{SKILLS_DIR}/{name}/ 装好了却没写进 {DECLARED}：加了没人知道（多一个也报）")


# --- 自动修（--fix）---------------------------------------------------------
#
# 只有派生数据能自动修：重新生成一遍就复原，不涉及任何判断。
# 其余一概不修——写证据、选版本、补理由都要人做，脚本代劳等于伪造。
# 修复函数与它负责的 code 放在同一个文件里：code 只有一处定义。


def fix_guide(root):
    """GUIDE001：重新生成 codebase-guide/index.json。"""
    path = Path(root) / GUIDE
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(
        json.dumps(build_guide(root), ensure_ascii=False, indent=2) + "\n",
        encoding="utf-8",
    )
    return f"重新生成 {GUIDE}"


def fix_index(root):
    """GATE010：重新生成 .harness/INDEX.md（派生数据，重算即复原）。"""
    import gen_index

    path = Path(root) / INDEX
    path.write_text(gen_index.render(Path(root)), encoding="utf-8")
    return f"重新生成 {INDEX}"


FIXERS = {"GUIDE001": (fix_guide, GUIDE), "GATE010": (fix_index, INDEX)}
