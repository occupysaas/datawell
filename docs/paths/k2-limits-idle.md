# K2: Limits and stopping when idle

Issue: [#10](https://github.com/occupysaas/datawell/issues/10)

- **Area:** Compute
- **Size:** Medium
- **Needs:** [K1](k1-isolated-runner.md)
- **For 0.1.0:** yes
- **Unblocks:** [K4](k4-kubernetes.md), [Q1](q1-sql-statements.md), [M2](m2-model-serving.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Limits on memory, processors and time, a queue when the machine is full, and stopping when nothing runs.

## Out of scope

- Automatic scaling.

## Code areas

- `internal/runner`

## Decisions needed

- The default idle time.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-k2-limits-idle-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-k2-limits-idle.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `k2-limits-idle`. The pull request says `Closes #10`.
