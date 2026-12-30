# M1: Experiments and models with MLflow

Issue: [#30](https://github.com/occupysaas/datawell/issues/30)

- **Area:** Machine learning
- **Size:** Medium
- **Needs:** [B2](b2-run-notebooks.md)
- **For 0.1.0:** no
- **Unblocks:** [M2](m2-model-serving.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Run Apache-2.0 MLflow beside DataWell, with our sign-in, access and storage.

## Out of scope

- Our own experiment tracking.

## Code areas

- `internal/mlflow`
- `deploy/`

## Decisions needed

- How MLflow's access rules are tied to ours.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-m1-mlflow-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-m1-mlflow.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `m1-mlflow`. The pull request says `Closes #30`.
