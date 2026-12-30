# C1: Catalogs, schemas and tables

Issue: [#13](https://github.com/occupysaas/datawell/issues/13)

- **Area:** Catalog
- **Size:** Large
- **Needs:** [A1](a1-roles-access.md), [F4](f4-local-stack.md)
- **For 0.1.0:** yes
- **Unblocks:** [C2](c2-grants.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Serve the catalog operations through Unity Catalog, with our sign-in and people.
- Spark and outside engines read tables with short-lived keys.

## Out of scope

- Our own table format.

## Code areas

- `internal/catalog`

## Decisions needed

- Whether Unity Catalog runs beside us or its API is written again in Go.

A [proposed design](../superpowers/specs/2026-12-30-c1-catalog-api-design.md) settles this and lists the steps. It replaces steps 2 and 3 below.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-c1-catalog-api-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-c1-catalog-api.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `c1-catalog-api`. The pull request says `Closes #13`.
