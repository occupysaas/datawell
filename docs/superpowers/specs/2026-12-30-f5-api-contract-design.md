# F5: API contract and mock server

Status: built on 2026-12-30, after the maintainer asked for a drop-in replacement and to go ahead. The choices below wait for a look. This page is both spec and plan.

## Intent

Every later item builds operations that existing programs already call. They need one exact description of those, and something that answers before the real server does.

## Approaches

1. **Read the source of Databricks' Go library (picked).** It is Apache-2.0, generated, and what drop-in programs use. A Go parser reads it exactly.
2. **Write the contract by hand from the documentation.** Slow, with mistakes that nobody notices.
3. **Catalog operations from Unity Catalog's file, the rest from the library,** as the brief says. The two disagree in small places, and programs written for Databricks follow the library. The differences are in [the guide](../../compat/api.md#differences-to-know).

## Decisions

- **0.1.0 has 120 operations:** those that an item for 0.1.0 builds, each marked with it. Files, dashboards, models and cluster policies come with their own items.
- **The script stops on code that it doesn't know.** The library's version and checksum are fixed. An update is a pull request that shows what changed in the contract.
- **A Go module of its own** in `api/tools`, so that the server doesn't depend on Databricks' library.
- **A contract of its own,** beside DataWell's own operations in `openapi.json`.
- **No descriptions** are taken over. They are long, and their text is Databricks'.
- **The mock server is strict:** it refuses unknown fields, so a mistake in our web app shows at once. The real server may be more lenient.

## Left for later

- Tests with whole programs, in Python and Terraform too: P1.
- What errors look like exactly. The compare tool (P3) can record that on a free account.
