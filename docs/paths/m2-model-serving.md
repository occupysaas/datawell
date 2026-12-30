# M2: Serve a model

Issue: [#31](https://github.com/occupysaas/datawell/issues/31)

- **Area:** Machine learning
- **Size:** Large
- **Needs:** [M1](m1-mlflow.md), [K2](k2-limits-idle.md)
- **For 0.1.0:** no

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Put a registered model behind an address with keys and limits.

## Out of scope

- Graphics processors.

## Code areas

- `internal/serving`

## Decisions needed

- Which open-source server is used.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-m2-model-serving-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-m2-model-serving.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `m2-model-serving`. The pull request says `Closes #31`.
