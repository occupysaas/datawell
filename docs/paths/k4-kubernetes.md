# K4: Run on Kubernetes

Issue: [#12](https://github.com/occupysaas/datawell/issues/12)

- **Area:** Compute
- **Size:** Large
- **Needs:** [K2](k2-limits-idle.md)
- **For 0.1.0:** no

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Run environments and Spark workers across a cluster.

## Out of scope

- Managing the cluster.

## Code areas

- `internal/runner`

## Decisions needed

- Whether to use Apache Spark's own operator.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-k4-kubernetes-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-k4-kubernetes.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `k4-kubernetes`. The pull request says `Closes #12`.
