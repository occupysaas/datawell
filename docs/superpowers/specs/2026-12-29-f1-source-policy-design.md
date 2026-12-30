# F1: Source policy and project rules

Status: approved by the maintainer (2026-12-29). This page is both spec and plan.

## Decided by the maintainer

- Anyone may observe Databricks' behavior on a free account of their own, as long as nothing is reverse engineered.
- A command-line tool that tests against a free account is more useful than observing by hand, as in the Auth0, Jira and Salesforce projects.

## The tool

- **Databricks' own command-line tool:** left out for now. Its licence allows use only "within or connecting to the Databricks Services", so it can't be run against DataWell as jira-cli is run against Gidora. The maintainer may revisit this if the tool below turns out not to be enough.
- **A tool of our own on their Apache-2.0 libraries:** the same cases run against both, and the differences are listed. This is the new item [P3](../../paths/p3-compare-tool.md). It needs only F1.

## Change to CLEAN_ROOM.md

Made with the maintainer's permission. The "DRAFT" line is gone, and three points under "Behavior observation" now say:

> - **Who:** anyone, on a free account of their own. Agents only when the person asks for it in that session.
> - **How:** use the product as an ordinary user would, or call documented public endpoints, preferably with the project's compare tool (P3). Use made-up data only.
> - **Risk acceptance:** Databricks' terms may restrict competitive use of its products and developer material. The maintainer has accepted this risk for their own account only. Everyone else reads the terms and decides for themselves. Nobody has to use an account to contribute.

The bans on reverse engineering, undocumented endpoints, other people's sites, load testing and inspecting the interface's code stay as they are. So does the ban on `databricks/cli`.

## Files

- AGENTS.md, CONTRIBUTING.md, SECURITY.md, NOTICE and the pull request template are adapted from Gidora at `8df7ac78`. LICENSE is copied from it unchanged.
- The labels `path`, `claimed` and `maintainer-only` exist.
