# C3: Browse data

Issue: [#15](https://github.com/occupysaas/datawell/issues/15)

- **Area:** Catalog
- **Size:** Medium
- **Needs:** [C2](c2-grants.md)
- **For 0.1.0:** yes
- **Unblocks:** [Q2](q2-sql-editor.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Find tables, see columns, samples, size, history and who has access.

## Out of scope

- Business glossary.

## Code areas

- `web/src/catalog`

## Decisions needed

- Who may see samples.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-c3-data-explorer-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-c3-data-explorer.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `c3-data-explorer`. The pull request says `Closes #15`.
