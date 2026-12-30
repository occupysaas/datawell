# B2: Run notebooks

Issue: [#22](https://github.com/occupysaas/datawell/issues/22)

- **Area:** Notebooks
- **Size:** Large
- **Needs:** [B1](b1-workspace-notebooks.md), [K3](k3-libraries.md), [C2](c2-grants.md)
- **For 0.1.0:** yes
- **Unblocks:** [B3](b3-notebook-editor.md), [B4](b4-notebook-helpers.md), [J1](j1-jobs-runs.md), [M1](m1-mlflow.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Python and SQL cells with live output, interrupt and restart, running as the person.
- Output that is cleaned before it is shown.

## Out of scope

- Scala and R.

## Code areas

- `internal/notebooks`

## Decisions needed

- Whether Jupyter's kernels are the base.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-b2-run-notebooks-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-b2-run-notebooks.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `b2-run-notebooks`. The pull request says `Closes #22`.
