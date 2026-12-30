# C4: Files into tables

Issue: [#16](https://github.com/occupysaas/datawell/issues/16)

- **Area:** Catalog
- **Size:** Medium
- **Needs:** [C2](c2-grants.md)
- **For 0.1.0:** no
- **Unblocks:** [S1](s1-suite-data.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Upload CSV, JSON, Excel and Parquet files, check the columns, and make a table.
- Files kept in volumes.

## Out of scope

- Continuous loading.

## Code areas

- `internal/ingest`
- `web/src/catalog`

## Decisions needed

- The largest upload in the browser.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-c4-upload-files-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-c4-upload-files.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `c4-upload-files`. The pull request says `Closes #16`.
