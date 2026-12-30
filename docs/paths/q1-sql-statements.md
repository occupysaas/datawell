# Q1: Run SQL

Issue: [#18](https://github.com/occupysaas/datawell/issues/18)

- **Area:** SQL
- **Size:** Large
- **Needs:** [C2](c2-grants.md), [K2](k2-limits-idle.md)
- **For 0.1.0:** yes
- **Unblocks:** [A3](a3-audit-log.md), [Q2](q2-sql-editor.md), [P1](p1-client-checks.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- The compatible operations for running a statement, waiting, paging results and cancelling, always as the person who asked.

## Out of scope

- A faster engine than Spark.

## Code areas

- `internal/sql`

## Decisions needed

- Whether small queries go to a lighter engine, such as DuckDB.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-q1-sql-statements-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-q1-sql-statements.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `q1-sql-statements`. The pull request says `Closes #18`.
