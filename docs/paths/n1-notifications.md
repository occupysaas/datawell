# N1: Notifications

Issue: [#29](https://github.com/occupysaas/datawell/issues/29)

- **Area:** Jobs
- **Size:** Small
- **Needs:** [A1](a1-roles-access.md)
- **For 0.1.0:** yes
- **Unblocks:** [J2](j2-schedules.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Email and webhook messages, without data from tables in them.

## Out of scope

- Phone notifications.

## Code areas

- `internal/notifications`

## Decisions needed

- Which events are on by default.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-n1-notifications-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-n1-notifications.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `n1-notifications`. The pull request says `Closes #29`.
