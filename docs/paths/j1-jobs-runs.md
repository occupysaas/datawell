# J1: Jobs and runs

Issue: [#26](https://github.com/occupysaas/datawell/issues/26)

Implemented in the [jobs API](../jobs.md). See the [design](../superpowers/specs/2027-01-01-j1-jobs-runs-design.md) for the decisions.

- **Area:** Jobs
- **Size:** Large
- **Needs:** [B2](b2-run-notebooks.md)
- **For 0.1.0:** yes
- **Unblocks:** [J2](j2-schedules.md), [J3](j3-jobs-pages.md), [I1](i1-import-workspace.md), [I2](i2-import-tables.md), [P1](p1-client-checks.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Define a job with one or more notebook, Python and SQL tasks that depend on each other, on the compatible API.
- Runs with logs, retry, cancel and repair.

## Out of scope

- Schedules.

## Code areas

- `internal/jobs`

## Decisions needed

- Whose access a job uses when its owner leaves.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-j1-jobs-runs-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-j1-jobs-runs.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `j1-jobs-runs`. The pull request says `Closes #26`.
