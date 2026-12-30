# A3: Log of access and runs

Issue: [#8](https://github.com/occupysaas/datawell/issues/8)

- **Area:** Access
- **Size:** Medium
- **Needs:** [A1](a1-roles-access.md), [Q1](q1-sql-statements.md)
- **For 0.1.0:** yes
- **Unblocks:** [L2](l2-security-review.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Who read which table, ran what and changed which rule.

## Out of scope

- Alerts.

## Code areas

- `internal/audit`

## Decisions needed

- How long it is kept.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-a3-audit-log-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-a3-audit-log.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `a3-audit-log`. The pull request says `Closes #8`.
