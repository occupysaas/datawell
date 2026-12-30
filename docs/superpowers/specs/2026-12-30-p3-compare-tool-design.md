# P3: Compare with a free Databricks account

Status: **waits for the maintainer's approval.** Built overnight on 2026-12-30, after the maintainer asked for work to go on. This page is both spec and plan.

## Intent

Learn how Databricks answers where its documentation is silent, and find out later where DataWell differs. The maintainer asked for a tool like the ones that sibling projects have for Auth0, Jira and Salesforce.

## Approaches

1. **Plain requests from a small Go program (picked).** It sees each answer as it came, including fields that no library knows. The operations still come from the Apache-2.0 `databricks-sdk-go`.
2. **Through Databricks' own Go or Python library,** as the brief suggests. A library drops unknown fields, fills in defaults and repeats requests, which hides what we want to see. P1 tests with those libraries.
3. **SalesCompel's laboratory.** It uses several clients, contracts and profiles, which is more than this item needs.

## Decisions

- **Go,** like the server. It adds no dependency.
- **Cases are JSON files.** A step takes a few lines.
- **Types instead of values.** A recording holds a value only where the case asks for it.
- **Someone has to say `-may-use-this-account`** before anything is sent to an address other than this computer.
- **Never in GitHub Actions against Databricks.** CI runs the tests with a made-up workspace.

## Open

- Nobody has run it against a real account, so the cases may ask for something that a free account lacks. The catalog's name, `workspace`, is a guess to check first.
- DataWell has no endpoints yet, so the second half waits for F5.
