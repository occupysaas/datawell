# A1: Roles and access

Status: the server part was built on 2026-12-30, after the maintainer asked for DataWell to be built without a question at every step. This page is both spec and plan.

## Intent

One place decides who may do what. Every later item asks it, for the API, lists, exports and messages alike.

## Approaches

1. **Rules in the database, as functions (picked).** A list can filter by access in the same query, so nothing can be shown first and hidden later. The Go code asks the same function.
2. **Rules in Go.** Easier to read, but every list, search and export would need a second version in SQL.
3. **A policy engine such as OpenFGA.** Powerful, and one more server to run and keep in step with our data.

## Decisions

- **A custom role is a group with rights.** That is how Databricks does it, so its programs can manage them. The rights are `workspace-access`, `databricks-sql-access`, `allow-cluster-create` and `allow-instance-pool-create`.
- **Not everyone may create compute.** Administrators may, and whoever has `allow-cluster-create`. Everyone else uses what they are given.
- **Objects have levels,** such as `CAN_READ` or `CAN_MANAGE`, and a higher one includes the lower ones. They come from the person, their groups and the folders above. Administrators can do everything.
- **Whoever may do nothing with an object is told that it doesn't exist.**
- **Service accounts are accounts without an address or password.** An administrator makes their tokens. They don't count as the last administrator.
- **Removing a person turns the account off,** because the history still names them. Adding the same address again brings the same person back, without their old rights.
- **A token made with another token ends with it.** Databricks lets a token make tokens, and programs use that. This way, revoking a leaked one is enough.
- **Tokens stop when their owner may no longer use tokens,** not only new ones.

## Steps

1. Database, checks, and the compatible operations for people, groups, service accounts, tokens and permissions. Tests with a stranger, a member, a service account and an administrator for each.
2. Pages: service accounts with their tokens, and the rights of a group.

The dialog to share an object comes with the first object that can be shared, the notebooks of B1. An administrator can already list and delete everyone's tokens over the API; a page for that isn't planned yet.
