# I3: Try a real move, and a guide

Issue: [#35](https://github.com/occupysaas/datawell/issues/35)

- **Area:** Moving from Databricks
- **Size:** Medium
- **Needs:** [I1](i1-import-workspace.md), [I2](i2-import-tables.md), [J2](j2-schedules.md)
- **For 0.1.0:** yes
- **Notes:** maintainer-only
- **Unblocks:** [L2](l2-security-review.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Move one small team, with its permission, compare results and cost, and write the guide.

## Out of scope

- Putting real data in the repository.

## Code areas

- `docs/moving-from-databricks.md`

## Decisions needed

- When we should tell a team not to move.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-i3-real-import-check-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-i3-real-import-check.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `i3-real-import-check`. The pull request says `Closes #35`.
