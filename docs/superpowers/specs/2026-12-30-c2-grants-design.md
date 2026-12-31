# C2: Table permissions

Status: decided from the maintainer's rules of 2026-12-30: most people read, trained people change, people manage what they create, administrators do everything, and what isn't shared stays hidden. This page is both spec and plan. Item: [C2](../../paths/c2-grants.md).

## Intent

Someone can share a catalog, schema or table with a person or a group, and take that back. It counts everywhere at once: in the API, in Spark, and for programs outside.

[C1](2026-12-30-c1-catalog-api-design.md) already keeps grants in one table and answers the catalog's questions from it. C2 adds the operations that read and change them, and settles what each right means.

## Approaches

1. **DataWell's own table, as C1 has it (picked).** A lost right counts from the next question, and groups work.
2. **Unity Catalog's own grants.** They know no groups, and C1 has turned them off.

## Decisions

### Who may share

- **Administrators, the owner of a thing or of something above it, and whoever has `MANAGE` on either.** Others get 403, or 404 if they may not see the thing.
- **Owners** may do everything with what they own and what is inside, also delete it and give it to someone else.
- **`MANAGE`** is for a team that looks after a schema together: share, change, delete and give away. As Databricks documents it, reading isn't included. The holder can give themselves that right, and it shows in the history. They can also become the owner. That shows in the history too if it goes through DataWell, and otherwise only in the catalog's own log. An owner stays one when `MANAGE` is taken away.
- **Only administrators** let someone create catalogs.

### Rights

| Right | On | Meaning |
|---|---|---|
| `USE_CATALOG`, `USE_SCHEMA` | catalog; catalog or schema | Needed for anything inside. Shows no data. |
| `SELECT` | catalog, schema or table | Read |
| `MODIFY` | the same | Change rows. It also needs `SELECT`. |
| `CREATE_SCHEMA` | catalog | |
| `CREATE_TABLE` | catalog or schema | Only together with others (below) |
| `MANAGE` | catalog, schema or table | Above |
| `ALL_PRIVILEGES` | the same | All of these except `MANAGE`, as Databricks documents it. C1's code included it, which this corrects. |
| `CREATE_CATALOG` | metastore | |

- **A right on a catalog or schema counts for everything inside,** also for what is added later.
- **Others are refused by name,** and so is a right on the wrong kind of thing.
- **`CREATE_TABLE` needs `MANAGE`, `USE_SCHEMA`, `SELECT` and `MODIFY` on the same schema or catalog.** `ALL_PRIVILEGES` and `MANAGE` together are enough. The catalog's question about an unfinished table doesn't say who made it. So whoever may finish one could open another person's. Someone with all of these can do that anyway, so nothing is lost. For anyone else the grant is refused, with this reason.
- **Everyone may use the catalog `main`,** which shows nothing in it. The answers list this for `account users`, and it can't be taken away.

### Operations

- **Names:** an email address, a service account's application ID or a group's name. `account users` and `users` both mean everyone, and answers say `account users`. No other group can have these names. If a person and a group have the same name, it is refused.
- **All changes in one request count, or none.** Adding a right twice or removing one that isn't there is fine.
- **Removing a right doesn't touch one from above.** The effective list shows where each comes from.
- **Whoever may share sees all rights. Others who can see the thing see their own** and those of their groups. For what is above a thing, the effective list follows the same rule there. Someone who may not share can ask only about themselves and their groups, and gets the same answer whether or not another name exists.
- **With `principal`,** the effective list has what that person has, also through groups, under the group's name.
- **Every change goes to the administrative history.**

### What takes longer

A storage key that someone already has works until it ends, up to an hour. Spark asks for each query, so there a lost right counts at once. [engines.md](../../engines.md#known-limits) says so.

### For Q1 and B2

- **SQL that someone runs may use their own token for the catalog.** It ends within an hour and does nothing outside the catalog. The person wrote or read what they run.
- **A notebook of someone else is different,** above all if an administrator runs it. B2 has to settle that before notebooks run.

## Steps

1. A migration: history for grants.
2. `MANAGE`, `ALL_PRIVILEGES` and `CREATE_TABLE` in the answers to the catalog.
3. The three operations.
4. In `check-datawell.sh`: Ben gets rights through the API and not straight in the database, also through a group, and loses them again while their Spark session runs.
5. `docs/compat/`, `docs/engines.md`, the changelog.

## Tests that must exist

- Each operation as a stranger, someone who may read, a holder of `MANAGE`, an owner, an owner above, an administrator, a service account and an account that was turned off.
- Nobody gives themselves more than they may give, for example with `ALL_PRIVILEGES`.
- Code in Spark can't read a table without a right: not by name, not by its folder, and not with the key for another table. After the right is removed, a running session is refused.
- The Go client library reads and changes grants.
