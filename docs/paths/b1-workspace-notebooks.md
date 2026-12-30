# B1: Folders and notebooks

Issue: [#21](https://github.com/occupysaas/datawell/issues/21)

- **Area:** Notebooks
- **Size:** Large
- **Needs:** [A1](a1-roles-access.md)
- **For 0.1.0:** yes
- **Unblocks:** [B2](b2-run-notebooks.md), [B5](b5-git-folders.md), [P1](p1-client-checks.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Folders, sharing, and notebooks in Jupyter and Databricks source formats without losing cells, on the compatible API.

## Out of scope

- Running them.

## Code areas

- `internal/workspace`

## Decisions needed

- How versions are kept.

A [proposed design](../superpowers/specs/2026-12-30-b1-workspace-notebooks-design.md) settles this and lists the steps. It replaces steps 2 and 3 below.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-b1-workspace-notebooks-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-b1-workspace-notebooks.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `b1-workspace-notebooks`. The pull request says `Closes #21`.
