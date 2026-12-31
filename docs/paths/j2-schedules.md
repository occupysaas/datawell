# J2: Schedules and alerts

Issue: [#27](https://github.com/occupysaas/datawell/issues/27)

- **Area:** Jobs
- **Size:** Medium
- **Needs:** [J1](j1-jobs-runs.md), [N1](n1-notifications.md)
- **For 0.1.0:** yes
- **Unblocks:** [S3](s3-postgresql-copy.md), [I3](i3-real-import-check.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Schedules with time zones, no two runs at once unless allowed, and a message when a run fails or is late.

## Out of scope

- Starting on new files.

## Code areas

- `internal/jobs`

## Decisions needed

- What happens to runs missed while the server was off.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-j2-schedules-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-j2-schedules.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `j2-schedules`. The pull request says `Closes #27`.
