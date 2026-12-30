# I2: Copy tables

Issue: [#34](https://github.com/occupysaas/datawell/issues/34)

- **Area:** Moving from Databricks
- **Size:** Large
- **Needs:** [C2](c2-grants.md), [J1](j1-jobs-runs.md)
- **For 0.1.0:** yes
- **Unblocks:** [I3](i3-real-import-check.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Copy or register Delta tables in the customer's own storage, and compare counts.

## Out of scope

- Tables in Databricks' own storage without an export.

## Code areas

- `internal/imports`

## Decisions needed

- Whether tables are copied or read in place at first.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-i2-import-tables-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-i2-import-tables.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `i2-import-tables`. The pull request says `Closes #34`.
