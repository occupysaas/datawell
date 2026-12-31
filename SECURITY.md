# Security policy

Report a security problem in private. Don't open a public issue for one.

## How to report

Email **security@occupysaas.com**.

Say which version or commit you used, how to reproduce the problem, and what an attacker gains. Don't include:

- passwords, tokens or keys that work
- real people's data, or a customer's tables or notebooks
- the address or account details of a live site

If a credential has leaked, revoke it first. Please wait until a fixed release is published before describing the problem in public. We'll say when that is.

DataWell runs other people's code, so a way out of an isolated environment, or a way to read a table or secret without permission, is always a security problem.

## Supported versions

Until 0.1.0, fixes go to `main` and the next preview only. Previews aren't ready for production.
