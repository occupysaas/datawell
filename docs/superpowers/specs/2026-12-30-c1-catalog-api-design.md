# C1: Catalogs, schemas and tables

Status: proposed for whoever builds [C1](../../paths/c1-catalog-api.md). This page is both spec and plan. If the code proves something here wrong, say so on the issue and change this page first.

## Intent

Programs written for Databricks can list, create and change catalogs, schemas and tables in DataWell, as the person whose token they use. That person sees only what they may.

## Approaches

1. **Unity Catalog beside us, DataWell in front of it (picked).** It already makes storage keys and stands guard before them, and Spark's library speaks to it. `deploy/engines/check.sh` proves that this works.
2. **Its API written again in Go.** One part fewer to run, but we would own the riskiest code: who gets a key to which files.
3. **Programs talk to Unity Catalog directly.** It lacks some operations and doesn't know DataWell's tokens.

## What the proofs showed

@wizzense ran them on 2026-12-30 against the pinned Unity Catalog 0.8.0 ([results](https://github.com/occupysaas/datawell/issues/13#issuecomment-8236470169)). They changed this design:

- **Nobody can be given ownership of the metastore** through the API. Only the built-in `admin` has it, and even that doesn't open other people's tables.
- **Only the catalog's own signing key can create people,** with its usual rules.
- **403 and 404 tell a hidden table from a missing one.** Lists leave hidden things out.

A second round, with the catalog asking for permission ([results](https://github.com/occupysaas/datawell/issues/13#issuecomment-8237071090)):

- **The `opa` setting works,** and DataWell can create people without the catalog's key. Without an answer, everything is refused, and it works again as soon as answers come.
- **Tables from Spark work in a schema that the person owns,** and someone else never gets a key. In a schema of someone else they don't: the question doesn't say who made the unfinished table, and there is no way to look it up.
- **`setup.sh` doesn't wait** for answers. It fails, and works when it runs again.
- **A list of 100 tables can take 360 questions.** With a lookup of the owner for each, it ran into the catalog's limit of 10 seconds. With remembered owners it took 2.

## Decisions

### Who decides

- **DataWell decides, and the catalog asks it.** Unity Catalog can send each permission question to an outside service (its [`opa` setting](https://github.com/unitycatalog/unitycatalog/blob/v0.8.0/docs/server/auth.md#opa-authorization)). DataWell answers in that format. We don't run Open Policy Agent itself. The F4 design left this open for C2.
- **Why not the catalog's own rules plus its signing key:** administrators couldn't open other people's tables, groups would still be missing, and each change of a right would have to be copied to the catalog without fail. This way, a lost right counts from the next question.
- **The price:** whoever takes over DataWell's server can open every table. As the one that signs people in, it could do that either way.
- **If DataWell doesn't answer, the catalog refuses.** So Spark can't open tables while DataWell is down. That is the safe side, and [engines.md](../../engines.md) should say so.
- **The questions come to a port of their own,** which nothing publishes. They carry no password, so only the catalog's network may reach it. The answer is only yes or no.
- **The catalog's own grants no longer count.** DataWell keeps its own, in one table: kind and ID of the object, privilege, and a person or group. C1 makes the table, the owner rule and the answers. C2 adds the operations that change grants.

| Who | May |
|---|---|
| An account that is turned off or removed | Nothing |
| Administrators | Everything |
| DataWell's own account in the catalog | Everything. Only DataWell can sign in as it. |
| The catalog's built-in `admin` | Everything. Only the catalog's own key can sign in as it, and `setup.sh` needs it. |
| The owner of a thing | Everything with it and what is inside |
| Everyone | Use the catalog `main`, but see nothing in it that isn't shared |
| Anyone else | What a grant says, for the thing or something above it |

Creating something needs a grant, or ownership of what it goes into. At first nobody has either, so only administrators can. This follows the maintainer's rule that people read by default.

**Making tables from Spark needs ownership of the schema,** or being an administrator. For an unfinished table, DataWell looks only at who owns what is above it, and otherwise says no. A grant to create tables would fail halfway with a confusing error, so C2 doesn't offer it yet. For a team, C2 can let a group own a schema. Its members can then open each other's tables there. The other way, sending Spark's requests through a program of ours, adds a part that has to follow the catalog's API exactly, so we leave it until someone needs it.

**Owners are read once for a whole schema,** with one list by DataWell's own account, and remembered for 5 seconds. Changes that go through DataWell count at once. After one that goes straight to the catalog, the old owner can keep access for those seconds. For its own account, DataWell answers without a lookup, or the questions would never end.

### Who is asking

- **DataWell passes each request on as the person,** never as its own account, so both sides check the same person.
- **DataWell signs people in to the catalog,** the way `check.py` does today: it signs an identity token that ends after five minutes and exchanges it at `/api/1.0/unity-control/auth/tokens`. It keeps the answer in memory until shortly before it ends.
- **People are matched by DataWell's own number,** sent as `external_id` when the account is made in the catalog. The question contains it. Never match by address: a service account's made-up address could be someone's real one. Service accounts get `<application_id>@service.invalid`, and no other account can use that ending, nor the address of DataWell's own account, however it is made. Check accounts that exist already.
- **The catalog signs people in by address,** before it asks anything. So before DataWell exchanges a token, it reads the catalog's account and compares `external_id`. If they differ, it refuses.
- **People are created in the catalog when they first need it,** with DataWell's own account. `setup.sh` makes that account once.
- **The signing key is a file** (RS256), made up at the first start like the engines' other secrets and readable only by the server. It isn't in the database, so a leaked backup can't sign anyone in. Its `kid` comes from the key itself.
- **Changing the key:** publish the new one beside the old one, wait an hour, sign with the new one, and remove the old one an hour later. The catalog limits how often it fetches keys.
- **DataWell publishes only the public half,** at `/.well-known/openid-configuration` and a key address, as exact routes. The issuer is `http://datawell:8080` between the containers, whatever the public address is.

### Networks

- **A new internal network, only for the server and the catalog.** The server joins no other network of the engines. Environments must still not reach the server, so extend `isolation/check.sh` to try. They must not reach the port for the questions either.
- **Without the engines, DataWell works as today** and answers catalog operations with a clear message that the catalog isn't set up.

### Operations

`api/operations.json` lists all 20. Types come from `internal/api/compatible`.

| Operations | How |
|---|---|
| Catalogs, schemas: create, read, list, change, delete | Passed on |
| Tables: read, list, delete | Passed on |
| Create a table | Passed on for `EXTERNAL` tables, which need a `storage_location`. Other kinds are refused by name. Managed tables are made from Spark, which first asks the catalog for a place. |
| Change a table (its owner) | Passed on. The answer is `{}`. |
| Keys for a table | Passed on. The two APIs use different addresses, `/api/2.0/` and `/api/2.1/`. |
| `metastore_summary` | Passed on |
| `current-metastore-assignment` | Ours. Unity Catalog 0.8.0 doesn't have it. The workspace is always 1. |
| `tables/{full_name}/exists` | Ours, from reading the table. A table that someone may not see doesn't exist for them. |
| `table-summaries` | Ours, from listing schemas and tables. `%` and `_` in patterns work as in SQL's `LIKE`, and `\` before one makes it ordinary. Sorted by schema, then table. Its page token holds the schema and the catalog's own token. |

- **Fields that the catalog doesn't know are refused by name** if they would change what happens. Switches that only add detail to an answer are ignored. [decisions.md](../../compat/decisions.md) records which.
- **Other page tokens are passed through.** `max_results` is at most 100 unless the catalog's limit is lower.
- **Errors are translated** to the codes that `internal/httpapi` uses. The catalog's own text can hold addresses and people, so it goes nowhere. The log gets the operation, the status and the error code.
- **An object that someone may not see gives 404,** as everywhere in DataWell, also for changing and deleting. When the catalog answers 403, look whether the person may see the object: if so 403, otherwise 404.
- **[The differences in api.md](../../compat/api.md#differences-to-know):** `columns` may be left out for a Delta table, and DataWell then sends an empty list. `comment` is refused when a table is created, because the contract doesn't have it there. The catalog itself would keep it.

### Where tables may be

- **DataWell refuses a `storage_location` or `storage_root` that isn't under a registered external location.** Unity Catalog 0.8.0 accepts `file:///secrets` for Delta tables ([engines.md](../../engines.md#known-limits)).
- **Being under one isn't enough,** because the whole bucket is one location. A place that overlaps another catalog, schema or table is refused. Only administrators choose a place at all. Everyone else makes managed tables from Spark. The catalog picks their place, so this rule isn't for them.
- **That isn't a wall.** Spark talks to the catalog directly, so code can still register such a table. Step 5 proves that nobody gets a key or any content that way, also not for a folder inside someone else's table, and also not if they own the schema. If someone does, stop: then environments need a small gateway in front of the catalog, and this page changes.

### Not in C1

- **Operations that change permissions** (C2). Tests write grants straight into the table.
- **Handing a person's catalog token to an environment** (B2, with C2). C1 only offers the function that gets one. An administrator's token can do everything in the catalog, which breaks [rule 3](../../user-code.md), so B2 and C2 have to settle that first.
- **Groups** (C2), volumes, models and functions.

## Two setups

The engines alone keep the catalog's own rules, so `check.sh` works without DataWell. An extra Compose file switches the catalog to asking DataWell, and a second check uses that. There, `setup.sh` tries again while it gets 503, for up to two minutes, so that everything starts from nothing in either order. Moving from the first setup to the second must not lose tables.

## Steps

Each is one commit or a few, with its tests.

1. The proofs. Done.
2. The signing key, the public addresses, the network, and the port that answers questions, with `{"result": {"allow": true}}` or `false`. Test: the real catalog accepts DataWell's token, refuses one from another key, and refuses everything while DataWell is down. Both setups start from nothing.
3. `internal/catalog`: a client with the person's token, creation of people, and translated errors. Unit tests with a pretend catalog.
4. Catalogs and schemas.
5. Tables, their keys, and the three operations that are ours. In the second check: an administrator makes a table through DataWell, Ada makes one from Spark in a schema that they own, and Spark reads both. Ben gets no key for it, also before it is finished, and may not make one in that schema. Ben can't see it, can't get a key for it, and can after being given access. An account that is turned off gets nothing. The places above, through DataWell and straight at the catalog.
6. Someone who stops being an administrator loses access with their next request, also in a running Spark session. A key for storage still works until it ends.
7. Keys for engines outside, such as DuckDB: an optional Compose file that publishes the `files` gateway on this computer only. The guide says to put TLS in front before opening it further. Never publish the storage itself.
8. `docs/engines.md`, `docs/compat/`, `CHANGELOG.md`, and `Closes #13`.

Steps 1 to 6 can be one pull request and 7 and 8 another. Keys for tables never merge without the checks in step 5. Only the last one says `Closes`.

## Tests that must exist

For every operation: a stranger, an ordinary person, a service account, an administrator, and an account that was just turned off. The library `databricks-sdk-go` creates, reads and deletes a catalog, a schema and a table (see `internal/server/clusters_test.go` for the pattern of the server tests).
