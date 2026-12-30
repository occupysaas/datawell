# K1: Run code in isolation

Issue: [#9](https://github.com/occupysaas/datawell/issues/9)

- **Area:** Compute
- **Size:** Large
- **Needs:** [A1](a1-roles-access.md), [F4](f4-local-stack.md)
- **For 0.1.0:** yes
- **Unblocks:** [A2](a2-secrets.md), [K2](k2-limits-idle.md), [K3](k3-libraries.md), [C2](c2-grants.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Start and stop a Spark environment for a person or job, in its own container without access to the host, other people or our database.
- An outsider should try to break out before anything is built on it.

## Out of scope

- Kubernetes (K4).

## Code areas

- `internal/runner`
- `cmd/runner`

## Decisions needed

- How strong the isolation has to be for people in one company.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-k1-isolated-runner-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-k1-isolated-runner.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `k1-isolated-runner`. The pull request says `Closes #9`.
