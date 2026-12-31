# B3: Notebook editor

Issue: [#23](https://github.com/occupysaas/datawell/issues/23)

- **Area:** Notebooks
- **Size:** Large
- **Needs:** [B2](b2-run-notebooks.md)
- **For 0.1.0:** yes
- **Unblocks:** [L2](l2-security-review.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- The page with folders and notebooks, and editing and moving cells, exist already.
- Run cells, tables and charts in output, and keyboard use.

## Out of scope

- Two people typing at once.

## Code areas

- `web/src/notebooks`

## Decisions needed

- None. The base is CodeMirror 6, as [the design of the first part](../superpowers/specs/2026-12-30-b3-notebooks-page-design.md) says.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-b3-notebook-editor-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-b3-notebook-editor.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `b3-notebook-editor`. The pull request says `Closes #23`.
