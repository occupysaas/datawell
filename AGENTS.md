# Agent instructions for DataWell

Read [CONTRIBUTING.md](CONTRIBUTING.md), [CLEAN_ROOM.md](CLEAN_ROOM.md) and [Working with agents](docs/agents.md) before changing anything. The maintainer is the GitHub user `thomasmeadows`. Only the maintainer confirms claims and works on `maintainer-only` items.

## At session start

If the person has named a task, do that. Otherwise list the roadmap items and ask which to work on, free items first:

```bash
gh issue list -R occupysaas/datawell --label path --state open --limit 100 \
  --json number,title,labels,assignees,comments
```

Work out each item's status with the rules in [the roadmap](docs/paths/README.md#free-items). If the command fails, say that claim status is unknown. Issues labelled `roadmap-vote` only count votes. Nobody claims them.

## On the chosen item

1. Comment `claiming` on its issue. If the person is the maintainer (`gh api user --jq .login`), add the `claimed` label and assign them instead. Never add labels for anyone else.
2. Follow the steps in the brief: settle its open decisions in a spec, then plan, then build.
3. When it merges, `Closes #<issue>` closes the issue. If work stops, comment where it stands, and `released` if the person isn't coming back.

## Rules that are easy to miss

- **Run full test suites in GitHub Actions.** A few tests, formatting, type checks and builds are fine locally.
- **Read [the rules for user code](docs/user-code.md)** before touching runs, notebooks, output, tokens or `compose.yaml`.
- **Never add a required test that measures time.**
- Wait for a CI run with a blocking command such as `gh run watch`, not by polling it repeatedly.
- **Never open the code of `databricks/cli`,** and never run that tool against DataWell. Its licence allows use only with Databricks' own services.
- **Never use a Databricks account unless the person asked for it in this session.** Follow [the observation rules](CLEAN_ROOM.md#behavior-observation).
- Never put credentials, a workspace address or account details in files, issues or logs.
- Never edit [CLEAN_ROOM.md](CLEAN_ROOM.md) without the maintainer's permission, and ask before using a source that it doesn't list.
