# Q3: Dashboards

Issue: [#20](https://github.com/occupysaas/datawell/issues/20)

- **Area:** SQL
- **Size:** Large
- **Needs:** [Q2](q2-sql-editor.md)
- **For 0.1.0:** no

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Charts from saved queries, filters, schedules and sharing.
- Say whether a viewer sees data with their own access or the owner's.

## Out of scope

- Matching every chart type.

## Code areas

- `web/src/dashboards`

## Decisions needed

- Whose access is the default.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-q3-dashboards-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-q3-dashboards.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `q3-dashboards`. The pull request says `Closes #20`.
