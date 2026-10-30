#!/usr/bin/env python3
"""生成 `.harness/INDEX.md` 的 discovery 能力块（派生产物，禁手改）。

派生字段一律现场算，不许人填数（数出来的值和表必然一致，写死的数字迟早不一致）：

  scopes_live      ← registry.py 的 SCOPES
  scopes_todo      ← scopes/ 目录里是 scope 但没注册的模块
  unanchored_rules ← AGENTS.md 硬规则里标「无断言」的条数

人手维护的只有两项：`rules_version`（config.json，重新确认规则集时人工改日期——取
today 会让派生产物天天漂移，幂等就没了）与 skills_declared（skills.declared.yaml）。

`render(root)` 是纯函数：gates scope 用它重算一遍做逐字节比对（GATE010），所以这里
不读全局 ROOT，也不写文件。

不声明 conformance 级别：只借「声明即承诺」，不取累计分级（域是正交的，没有高级别包含低级别）。
"""

import json
import re
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
if str(HERE) not in sys.path:
    sys.path.insert(0, str(HERE))

from registry import SCOPES  # noqa: E402

ROOT = HERE.parents[1]
OUT_REL = ".harness/INDEX.md"
DECLARED_REL = ".harness/workflow/skills.declared.yaml"
CONFIG_REL = ".harness/config.json"
# scopes/ 里不是 scope 的模块：common 是被 import 的公共库，没有 NAME 也没有 run。
# 把它算成「已实现但没上线的域」，INDEX 就会挂一条根本不存在的缺口。
NON_SCOPES = ("__init__", "common")


def rules_version(root):
    try:
        data = json.loads((root / CONFIG_REL).read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError):
        return "unknown"
    value = data.get("rules_version")
    return value if isinstance(value, str) and value.strip() else "unknown"


def live_scopes():
    return sorted(mod.NAME for mod in SCOPES)


def todo_scopes(root):
    """scopes/ 里**是 scope**（有 NAME 且有 run）但没注册进 verify 的模块。

    判「是不是 scope」读源码而不 import：import 会留下 __pycache__，反向测试的临时仓库
    于是变脏，`--fix` 的干净工作区前置就被断言自己的载体弄坏了。
    """
    shipped = set()
    for path in (HERE / "scopes").glob("*.py"):
        if path.stem in NON_SCOPES:
            continue
        source = path.read_text(encoding="utf-8")
        if re.search(r'^NAME = "', source, re.M) and re.search(r"^def run\(", source, re.M):
            shipped.add(path.stem)
    return sorted(shipped - set(live_scopes()))


def declared_skills(root):
    """声明账本里的技能名，flow style 与 block style 都认。

    只认 `declared: [a, b]` 的话，手写成 `declared:` + 缩进 `- a` 会被读成「一个都没声明」，
    而双向对账在空集上恒真——SKL001 的守门（键名在不在）管的是键，形状认不出照样静默。
    """
    path = root / DECLARED_REL
    if not path.is_file():
        return []
    text = path.read_text(encoding="utf-8")
    inline = re.search(r"^declared:\s*\[([^\]]*)\]", text, re.M)
    if inline:
        return [item.strip().strip("\"'") for item in inline.group(1).split(",") if item.strip()]
    block = re.search(r"^declared:[ \t]*$((?:\n[ \t]*-[\t ]+.*)*)", text, re.M)
    if block is None:
        return []
    names = re.findall(r"^[ \t]*-[ \t]+(.+)$", block.group(1), re.M)
    return [name.strip().strip("\"'") for name in names if name.strip()]


def unanchored_rules(root):
    agents = (root / "AGENTS.md").read_text(encoding="utf-8")
    start = re.search(r"^##\s+硬规则\s*$", agents, re.M)
    if not start:
        return 0
    tail = agents[start.end():]
    nxt = re.search(r"^##\s+", tail, re.M)
    body = tail[: nxt.start()] if nxt else tail
    return sum(1 for line in body.split("\n") if "无断言" in line)


def render(root):
    rules = "\n".join(f"  - {name}" for name in declared_skills(root)) or "  （空）"
    return f"""# Harness index

> 本文件由 `scripts/gen_index.py` 生成，**禁手改**；手改即 GATE010。
> 下一步做什么看 `.harness/tasks/board.json`；这里只回答「哪些断言真的在跑、哪些还没人守」。

```yaml
# 不声明 conformance 级别：只借「声明即承诺」，不取累计分级
rules_version: {rules_version(root)}
scopes_live: [{", ".join(live_scopes())}]
scopes_todo: [{", ".join(todo_scopes(root))}]
skills_declared: [{", ".join(declared_skills(root))}]
unanchored_rules: {unanchored_rules(root)}
```

## scopes_todo 是什么

`scopes/` 里已有实现、但**没注册进 verify** 的域。未注册 = 不会跑 = 不许在入口当成已覆盖；
它们对应的规则在 `AGENTS.md` 里写明真实强度来源（CI 与人工评审）。注册的前提：先修到 0 违规，
并补一条反向样本。取舍见 `memory/decisions.md` D-7。

## 声明侧（人手维护）

skills_declared 的来源是 `{DECLARED_REL}`；磁盘侧是 `skills/`。两侧对账由 `scope=gates`
判（SKL001 多声明 / SKL002 少装机）。

{rules}
"""


def main():
    root = Path(sys.argv[1]).resolve() if len(sys.argv) > 1 else ROOT
    out = root / OUT_REL
    text = render(root)
    if out.is_file() and out.read_text(encoding="utf-8") == text:
        print(f"INDEX.md 已是最新：{out}")
        return 0
    out.write_text(text, encoding="utf-8")
    print(f"已生成 {out}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
