# C5: Rules by row and column

Issue: [#17](https://github.com/occupysaas/datawell/issues/17)

- **Area:** Catalog
- **Size:** Large
- **Needs:** [C2](c2-grants.md)
- **For 0.1.0:** no

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Hide rows and mask columns by person or group, for every engine we run.

## Out of scope

- Outside engines, which can't enforce them.

## Code areas

- `internal/catalog`

## Decisions needed

- How rules are enforced in notebooks.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-c5-row-column-rules-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-c5-row-column-rules.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `c5-row-column-rules`. The pull request says `Closes #17`.
