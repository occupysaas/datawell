# S3: Daily copy from PostgreSQL

Issue: [#99](https://github.com/occupysaas/datawell/issues/99)

- **Area:** Suite
- **Size:** Large
- **Needs:** [J2](j2-schedules.md), [A2](a2-secrets.md)
- **For 0.1.0:** yes
- **Unblocks:** [S1](s1-suite-data.md), [L2](l2-security-review.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- An administrator connects a PostgreSQL database, best a read-only copy, as [the intended use](../intended-use.md) describes. DataWell tests the connection, and warns if the login may write.
- They pick the tables and columns to copy. Nothing is copied unless someone picked it, also when the application gets new tables.
- DataWell copies them into tables on a schedule, usually daily, and says when a copy fails or is late.
- It keeps earlier copies for a time that can be set, so that people can ask how things changed.
- The copied tables start out hidden from everyone but administrators and whoever set them up. They are shared like any other table.
- People's code never sees the database's password and can't reach the database.

## Out of scope

- MySQL and other databases. Keep the part that is only about PostgreSQL separate, so that they can follow.
- Lists of what to copy from each OccupySaaS product, and the table of people ([S1](s1-suite-data.md)).
- Asking the database directly ([#95](https://github.com/occupysaas/datawell/issues/95)), copying every change as it happens, and writing to the database.

## Code areas

- `internal/sources`
- `web/src/sources`

## Decisions needed

- Which program does the copying, and how it reaches the database without opening a way for people's code.
- Whether each run copies everything or only what changed, and how it notices deleted rows.
- What happens when a column is added, removed or gets another type.
- Which PostgreSQL types have no exact match, and what they become.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-s3-postgresql-copy-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-s3-postgresql-copy.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `s3-postgresql-copy`. The pull request says `Closes #99`.
