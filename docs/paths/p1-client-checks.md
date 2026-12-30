# P1: Check with Databricks' own libraries

Issue: [#36](https://github.com/occupysaas/datawell/issues/36)

- **Area:** Compatible API
- **Size:** Medium
- **Needs:** [J1](j1-jobs-runs.md), [Q1](q1-sql-statements.md), [B1](b1-workspace-notebooks.md)
- **For 0.1.0:** yes
- **Unblocks:** [P2](p2-rest-of-api.md), [L2](l2-security-review.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Run programs written with the Apache-2.0 Python and Go libraries, and the Terraform provider, against the server, unchanged except for the address.
- List every difference.

## Out of scope

- The Databricks command-line tool. Its licence allows use only with Databricks' own services.

## Code areas

- `test/clients`
- `docs/compat`

## Decisions needed

- Which versions.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-p1-client-checks-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-p1-client-checks.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `p1-client-checks`. The pull request says `Closes #36`.
