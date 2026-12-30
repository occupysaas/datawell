# I1: Import notebooks, queries and jobs

Issue: [#33](https://github.com/occupysaas/datawell/issues/33)

- **Area:** Moving from Databricks
- **Size:** Large
- **Needs:** [J1](j1-jobs-runs.md), [Q2](q2-sql-editor.md)
- **For 0.1.0:** yes
- **Unblocks:** [I3](i3-real-import-check.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Read with a token that the customer makes, report first, then copy folders, notebooks, saved queries and jobs.
- List what won't run here and why.

## Out of scope

- Clusters.

## Code areas

- `internal/imports`

## Decisions needed

- How cluster settings turn into ours.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-i1-import-workspace-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-i1-import-workspace.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `i1-import-workspace`. The pull request says `Closes #33`.
