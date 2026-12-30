# B4: Notebook helpers

Issue: [#24](https://github.com/occupysaas/datawell/issues/24)

- **Area:** Notebooks
- **Size:** Medium
- **Needs:** [B2](b2-run-notebooks.md), [A2](a2-secrets.md)
- **For 0.1.0:** yes
- **Unblocks:** [L2](l2-security-review.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Our own version of the most used helpers: files, secrets, parameters and running another notebook.
- List what isn't supported.

## Out of scope

- Every helper.

## Code areas

- `python/`

## Decisions needed

- Which helpers real notebooks use most, from public examples.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-b4-notebook-helpers-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-b4-notebook-helpers.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `b4-notebook-helpers`. The pull request says `Closes #24`.
