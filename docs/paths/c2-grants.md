# C2: Table permissions

Issue: [#14](https://github.com/occupysaas/datawell/issues/14)

- **Area:** Catalog
- **Size:** Large
- **Needs:** [C1](c1-catalog-api.md), [K1](k1-isolated-runner.md)
- **For 0.1.0:** yes
- **Unblocks:** [C3](c3-data-explorer.md), [C4](c4-upload-files.md), [C5](c5-row-column-rules.md), [Q1](q1-sql-statements.md), [B2](b2-run-notebooks.md), [I2](i2-import-tables.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Grant and remove access to catalogs, schemas and tables, enforced for SQL, notebooks and outside engines.
- Tests that code in a notebook can't reach files behind a table it may not read.

## Out of scope

- Rules by row and column (C5).

## Code areas

- `internal/catalog`

## Decisions needed

- What owners may do.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-c2-grants-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-c2-grants.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `c2-grants`. The pull request says `Closes #14`.
