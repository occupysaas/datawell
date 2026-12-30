# B5: Notebooks in Git

Issue: [#25](https://github.com/occupysaas/datawell/issues/25)

- **Area:** Notebooks
- **Size:** Medium
- **Needs:** [B1](b1-workspace-notebooks.md), [A2](a2-secrets.md)
- **For 0.1.0:** no

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Connect a repository, pull, commit and push.

## Out of scope

- Our own Git server.

## Code areas

- `internal/git`

## Decisions needed

- Whose key is used.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-b5-git-folders-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-b5-git-folders.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `b5-git-folders`. The pull request says `Closes #25`.
