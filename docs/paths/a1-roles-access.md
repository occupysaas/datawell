# A1: Roles and access

Issue: [#6](https://github.com/occupysaas/datawell/issues/6)

- **Area:** Access
- **Size:** Large
- **Needs:** [F5](f5-api-contract.md)
- **For 0.1.0:** yes
- **Unblocks:** [A2](a2-secrets.md), [A3](a3-audit-log.md), [K1](k1-isolated-runner.md), [C1](c1-catalog-api.md), [B1](b1-workspace-notebooks.md), [N1](n1-notifications.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Roles for administrators and members, and custom ones.
- One place that decides access to workspaces, tables, notebooks, jobs and results. The API, live updates, search, exports and email all use it.
- Tests with someone who isn't allowed, for every read path.

## Out of scope

- Approval steps.

## Code areas

- `internal/access`
- `web/src/admin`

## Decisions needed

- Whether everyone may create compute.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-a1-roles-access-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-a1-roles-access.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `a1-roles-access`. The pull request says `Closes #6`.
