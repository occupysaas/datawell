# C1: Catalogs, schemas and tables

Status: proposed for whoever builds [C1](../../paths/c1-catalog-api.md). This page is both spec and plan. If the code proves something here wrong, say so on the issue and change this page first.

## Intent

Programs written for Databricks can list, create and change catalogs, schemas and tables in DataWell, as the person whose token they use. That person sees only what they may.

## Approaches

1. **Unity Catalog beside us, DataWell in front of it (picked).** It already checks permissions and makes storage keys, and Spark's library speaks to it. `deploy/engines/check.sh` proves that this works.
2. **Its API written again in Go.** One part fewer to run, but we would own the riskiest code: who gets a key to which files.
3. **Programs talk to Unity Catalog directly.** It lacks some operations and doesn't know DataWell's tokens.

## Decisions

### Who is asking

- **DataWell passes each request on as the person,** never with an administrator's token. So the catalog's own checks decide, and a mistake in DataWell can't show someone too much.
- **DataWell signs people in to the catalog,** the way `check.py` does today: it signs an identity token that ends after five minutes and exchanges it at `/api/1.0/unity-control/auth/tokens`. It keeps the answer in memory until shortly before it ends.
- **DataWell checks the person first,** on every request, so an account that is turned off is refused at once.
- **The signing key is a file** (RS256), made up at the first start like the engines' other secrets and readable only by the server. It isn't in the database, so a leaked backup can't sign anyone in. Its `kid` comes from the key itself.
- **DataWell publishes only the public half,** at `/.well-known/openid-configuration` and a key address. These must be registered before the general 404 for `/.well-known/` in `internal/server/server.go`. The issuer is `http://datawell:8080` between the containers, whatever the public address is.
- **People are created in the catalog when they first need it.** Service accounts too, with `<application_id>@service.invalid` as their address. A removed account loses its catalog account.
- **Administrators own the metastore in the catalog.** That right goes when they stop being administrators, before the change is reported as done. If the catalog can't be reached, the change fails and says why.

### Networks

- **A new internal network, only for the server and the catalog.** The server joins no other network of the engines. Environments must still not reach the server, so extend `isolation/check.sh` to try.
- **Without the engines, DataWell works as today** and answers catalog operations with a clear message that the catalog isn't set up.

### Operations

`api/operations.json` lists all 19. Types come from `internal/api/compatible`.

| Operations | How |
|---|---|
| Catalogs, schemas: create, read, list, change, delete | Passed on |
| Tables: create, read, list, delete | Passed on |
| Change a table (its owner) | Passed on. The contract has no body in the answer, so answer with an empty object. |
| Keys for a table | Passed on. The two APIs use different addresses, `/api/2.0/` and `/api/2.1/`. |
| `metastore_summary` | Passed on |
| `current-metastore-assignment` | Ours. Unity Catalog 0.8.0 doesn't have it. The workspace is always 1. |
| `tables/{name}/exists` | Ours, from reading the table. A table that someone may not see doesn't exist for them. |
| `table-summaries` | Ours, from listing schemas and tables. `%` and `_` in patterns work as in SQL's `LIKE`. |

- **Fields that the catalog doesn't know are refused by name** if they would change what happens. Switches that only add detail to an answer are ignored. [decisions.md](../../compat/decisions.md) records which.
- **Page tokens are passed through.** `max_results` is at most 100 unless the catalog's limit is lower.
- **Errors are translated** to the codes that `internal/httpapi` uses. The catalog's own text can name internal addresses, so it goes to the log only.
- **An object that someone may not see gives 404,** as everywhere in DataWell.
- **[The differences in api.md](../../compat/api.md#differences-to-know):** `columns` may be left out for a Delta table, and DataWell then sends an empty list. `comment` is refused at creation, because the contract doesn't have it.

### Where tables may be

- **DataWell refuses a `storage_location` that isn't under a registered external location.** Unity Catalog 0.8.0 accepts `file:///secrets` for Delta tables ([engines.md](../../engines.md#known-limits)).
- **That isn't a wall.** Spark talks to the catalog directly, so code can still register such a table. Step 6 proves that nobody gets a key or any content that way. If someone does, stop: then environments need a small gateway in front of the catalog, and this page changes.

### Not in C1

- **Changing permissions** (C2). Until then, people see what they made, and administrators see everything. Tests give Ben access through the catalog's own API.
- **Handing a person's catalog token to an environment** (B2, with C2). C1 only offers the function that gets one. An administrator's token can do everything in the catalog, which breaks [rule 3](../../user-code.md), so B2 and C2 have to settle that first.
- **Groups** (C2), volumes, models and functions.

## To prove first

Try these with the real engines before building on them. `check.sh` is the place.

1. A signed-in person can own the metastore, that gives them everything, and it can be taken away again.
2. DataWell has a way to create people without holding the catalog's own signing key. Try an account for DataWell itself that owns the metastore, made in `catalog/setup.sh`. If it only works with the catalog's key, say so on the issue: that would make the server as powerful as the catalog.
3. What the catalog answers for a table that someone may not see: 403, 404 or an empty list.

## Steps

Each is one commit or a few, with its tests.

1. The three proofs, and what they showed, written here.
2. The signing key, the two public addresses and the network. Test: the real catalog accepts DataWell's token, and refuses one from another key.
3. `internal/catalog`: a client with the person's token, creation of people, and translated errors. Unit tests with a pretend catalog.
4. Catalogs and schemas.
5. Tables, their keys, and the three operations that are ours.
6. In `check.sh`: Ada makes a table through DataWell, and Spark reads it. Ben can't see it, can't get a key for it, and can after being given access. An account that is turned off gets nothing. The `file:///` case above.
7. Keys for engines outside, such as DuckDB: an optional Compose file that publishes the `files` gateway on this computer only. The guide says to put TLS in front before opening it further. Never publish the storage itself.
8. `docs/engines.md`, `docs/compat/`, `CHANGELOG.md`, and `Closes #13`.

Steps 1 to 5 can be one pull request and 6 to 8 another. Only the last one says `Closes`.

## Tests that must exist

For every operation: a stranger, an ordinary person, a service account, an administrator, and an account that was just turned off. The library `databricks-sdk-go` creates, reads and deletes a catalog, a schema and a table (see `internal/server/clusters_test.go` for the pattern of the server tests).
