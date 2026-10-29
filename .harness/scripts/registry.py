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
    layout,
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
# 现在 13 个 scope 全部注册（`scopes_todo` 为空）。分批收紧的过程见 decisions.md D-7：
# 先修到 0 违规、补反向样本，再注册；不把额度调到「刚好不报」来换绿。
# 新增 scope 时同样先修到 0 违规，并在 tests/reverse.py 补一条反向样本。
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
    layout,
    baseline,
)
