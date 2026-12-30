# L1: Release pipeline

Status: **waits for the maintainer's approval.** Built overnight on 2026-12-30, after the maintainer asked for work to go on. This page is both spec and plan.

## Intent

A tag turns a commit into a release that people can install, check and upgrade, and only after the maintainer approves.

## Approaches

1. **Adapt Gidora's pipeline (picked),** as the brief says. It has published several releases. Taken from `761cc5bc9863c8d383eccb28ec3ac216fa83b85d`.
2. **A release tool such as GoReleaser.** Less of our own code, but one more program that handles the keys to publish.

## Decisions

- **Install methods for 0.1.0: Docker Compose with a published image, and an archive for Linux** (amd64 and arm64). Gidora also offers programs for macOS and Windows. DataWell will need Spark in containers, so there people use Docker.
- **Signed means GitHub's build attestations** for the archives and the image, as in Gidora. `gh attestation verify` checks them. There is no key of our own to lose.
- **No reviewers, no release.** GitHub creates a missing environment without protection, and then nobody would be asked. So the workflow checks this first.
- **Never `latest`.** Only the exact version.
- **Known problems stop a release** and are looked for each week, but don't stop pull requests.

## Steps

1. Workflows for releases and known problems, and the scripts that they use.
2. Pull requests build the archives and restore a backup, so that a release isn't the first try.
3. RELEASING.md for the maintainer, docs/running.md for people who run it.

## Left for later

- **A test that upgrades from an earlier release,** as Gidora has. It needs a first release.
- **Spark, Unity Catalog and the storage (F4)** aren't part of a release until K1 and C1 connect them. Then their images and their backup belong here.
