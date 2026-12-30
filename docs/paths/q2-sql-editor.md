# Q2: SQL editor

Issue: [#19](https://github.com/occupysaas/datawell/issues/19)

- **Area:** SQL
- **Size:** Large
- **Needs:** [Q1](q1-sql-statements.md), [C3](c3-data-explorer.md)
- **For 0.1.0:** yes
- **Unblocks:** [Q3](q3-dashboards.md), [I1](i1-import-workspace.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Write with completion from the catalog, run, see results, chart and export.
- Save and share queries.

## Out of scope

- Dashboards (Q3).

## Code areas

- `web/src/sql`

## Decisions needed

- Limits on shown and exported rows.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-q2-sql-editor-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-q2-sql-editor.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `q2-sql-editor`. The pull request says `Closes #19`.
