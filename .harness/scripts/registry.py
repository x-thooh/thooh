"""注册表：这一套模板有哪些 scope，按什么顺序跑。

单独一个文件，是为了让 `verify.py` 成为两套模板**逐字节相同**的那一份（`tests/template_parity.py`
的 SHARED）：调度器骨架该一致，各域的 scope 清单本来就不该一致。把清单塞回 verify.py，
两套文件就又差十几行，而「差十几行」正是上一次修 bug 只改一边的入口。
"""

from scopes import (
    baseline,
    conf,
    contract,
    design,
    docs,
    gates,
    impl,
    notes,
    release,
    review,
    runtime,
    test,
    worktree,
)

# 顺序 = 跑的顺序（输出还会按 severity/scope/line/code 再排序）
#
# 上线范围按「先窄后宽」（gate-rollout §1）：只注册当场跑得绿的 scope。
# `layout` 的实现在 `scopes/` 里但**不注册**——它对现状仓库报 158 条（157 条是导出符号
# 的 doc 注释风格，1 条是 receiver 指针/值混用）。一次铺满只会逼人把额度调到刚好不报，
# 门禁从上线那天起就是装饰。
# 缺口挂在 `.harness/INDEX.md` 的 scopes_todo、`specs/standards.md` 的 TODO 列，以及
# `AGENTS.md` 各条规则标注的真实强度来源（CI 与人工评审）；分批收紧见 decisions.md D-7。
# 未注册不等于删除：文件在、判据在，注册的前提是先修到 0 违规并补一条反向样本。
SCOPES = (
    gates,
    conf,
    contract,
    design,
    docs,
    impl,
    test,
    review,
    release,
    notes,
    worktree,
    runtime,
    baseline,
)
