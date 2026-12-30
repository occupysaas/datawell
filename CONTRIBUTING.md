# Contributing to DataWell

## Before you start

1. Read [CLEAN_ROOM.md](CLEAN_ROOM.md). Every contribution must follow it.
2. Pick a free item from the [roadmap](docs/paths/README.md) and comment `claiming` on its issue. Wait for the maintainer to add `claimed`.
3. For a bug, comment on its issue. For anything else substantial, open an issue first. To support an idea that isn't planned yet, [vote for it](docs/voting.md).

## Rules

- **One roadmap item or one bug per pull request.**
- **Tests are required.** New behavior comes with a test that fails without it. Anything that reads data also has a test with someone who isn't allowed.
- **Full test suites run in GitHub Actions.** Open a draft pull request to run them. A few tests, formatting, type checks and builds are fine locally.
- **Every test job finishes within 15 minutes.** Split a job that grows past that. Never drop a test to save time.
- **No test may fail because a machine was slow.** Wait for an event, not for a fixed time. Checks of speed are optional and started by hand.
- **All interface text is translatable.** Interface work follows the [UI/UX guidelines](docs/agents.md#uiux-guidelines).
- **Dependencies** follow the licence rules in [CLEAN_ROOM.md](CLEAN_ROOM.md#dependencies).
- **No secrets or real data** in code, issues or logs. Write every issue as if it were public.
- **Anything that touches people's code or its output** follows [the rules for user code](docs/user-code.md).
- **Fixes to shared code** reach the sibling projects too: see [docs/siblings.md](docs/siblings.md).
- **Never edit a database migration that has merged.** Add a new one.

## Changing the API contract

`api/openapi.json` lists DataWell's own operations. After changing it, run `cd api && npm ci && npm run generate` for the Go and TypeScript types. CI fails if they don't match.

`api/compatible.json` is the API that programs written for Databricks call. Never edit it by hand: add operations to `api/operations.json` under the item that builds them, and run the same command. [The compatible API](docs/compat/api.md) explains more.

## Working on an item

1. Read its brief in [docs/paths](docs/paths/README.md).
2. Write a spec and a plan as the brief describes, and get the maintainer's agreement before building.
3. Work on a branch in your fork, named as the brief says. [Working with agents](docs/agents.md) describes how to share the work with agents.
4. Open a pull request that says `Closes #<issue>` and fill in the template.

## Licence and sign-off

DataWell is licensed under the [Apache License 2.0](LICENSE), and contributions are accepted under the same terms. Sign off every commit with `git commit -s` to certify the [Developer Certificate of Origin 1.1](https://developercertificate.org/).
