# S2: Sign in with Zeroauthy, alerts in Whisperwell

Issue: [#64](https://github.com/occupysaas/datawell/issues/64)

- **Area:** Suite
- **Size:** Medium
- **Needs:** [J2](j2-schedules.md)
- **For 0.1.0:** yes
- **Unblocks:** [L3](l3-release-0-1-0.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Sign in with Zeroauthy, tested against the real program: groups, and losing access when an account is blocked.
- Alerts about jobs in a Whisperwell channel, through its Slack-compatible incoming webhook. Slack itself then works too.
- One guide that sets up both.

## Out of scope

- Anything that works only with these two products. Other sign-in providers and email keep working.
- Data from the products, which is [S1](s1-suite-data.md).

## Code areas

- `internal/notifications`
- `compat/suite`
- `docs`

## Decisions needed

- What to test alerts against until Whisperwell has its [incoming webhooks](https://github.com/occupysaas/whisperwell/blob/main/docs/paths/b1-bots-webhooks.md).

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-s2-suite-sign-in-alerts-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-s2-suite-sign-in-alerts.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `s2-suite-sign-in-alerts`. The pull request says `Closes #64`.
