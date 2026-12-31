# Q1: Run SQL

Status: built. This page is both spec and plan. Item: [Q1](../../paths/q1-sql-statements.md).

## Intent

Someone sends a SQL statement, waits, and gets rows back. It runs as that person: they see only tables that are shared with them. Programs written for Databricks can do this through its statement API, and the SQL page (Q2) uses the same.

## Approaches

How a statement reaches Spark:

1. **The server speaks Spark Connect (picked).** It is Spark's documented protocol, and the runner already carries connections to it ([K1](2026-12-30-k1-isolated-runner-design.md)). It needs Go packages for gRPC, Protocol Buffers and Arrow, all with permissive licences.
2. **A small Python program in each environment** that the server asks. People's code runs beside it and could change its answers, and it would be one more protocol of our own.
3. **DuckDB for small queries.** Faster to start, but its SQL differs from Spark's, so the same statement could give two answers. Not in 0.1.0.

## Decisions

### Warehouses

In Databricks many people share a warehouse. Spark Connect has no sign-in, so here two people never share an environment.

- **A warehouse is a name, a size and an idle time.** Each person who uses it gets an environment of their own, which [K2](2026-12-30-k2-limits-idle-design.md) starts, queues and stops.
- **There is one from the start,** called `SQL`, small. Everyone with `databricks-sql-access` may use it, which is everyone unless an administrator changes it.
- **Administrators make, change and delete warehouses.** `CAN_USE`, `CAN_MONITOR` and `CAN_MANAGE` on one work as for other objects.
- **A statement starts what it needs.** It is `PENDING` until the environment is ready, or waits for room.
- **The state of a warehouse is that of your own environment.** Stopping it stops only yours. `CAN_MANAGE` stops everyone's.
- **These environments aren't in the list of clusters.** Settings that DataWell can't honor are refused by name.

### Running

- **Each statement has a session of its own,** with a fresh token for the catalog, as the person who asked. So `USE` and temporary views don't last until the next one. `catalog` and `schema` in the request set where it starts.
- **`wait_timeout`** is `0s` or 5 to 50 seconds, usually 10. Then `on_wait_timeout` decides, as the client library describes.
- **Parameters** go to Spark as values and never into the text of the statement.
- **It ends** when it is cancelled, takes longer than the server's limit, or its environment stops.
- **If the server restarts, its running statements fail** with a message that says so. They aren't run again, because they may have changed something.
- **At most 10 at once for each person.** More are refused, and the message says why.

### Results

- **`INLINE` and `JSON_ARRAY` only,** up to 25 MiB, in chunks. Every value is text or null. Spark turns values into text, so they look as they do in Spark.
- **A larger result fails,** and the message says to add a `LIMIT` or `row_limit`. `EXTERNAL_LINKS`, `ARROW_STREAM` and `CSV` are refused by name.
- **Only the person who ran it sees the statement and its result.** Not even administrators: the result can hold what someone shared with that person only.
- **Results stay for one hour,** in PostgreSQL, then they are deleted. The statement's text and state stay for 30 days. The audit log (A3) may change that.
- **What the environment sends isn't trusted.** People's code can run beside Spark. So the server limits sizes, checks what it decodes, and shows errors only as text.

## To prove first

1. A Go program runs a statement through the runner and reads the rows, also in gVisor.
2. One session gets a token of its own, for `main` and for a catalog made later.
3. Spark turns every type into text the same way whether or not it is in a list or a struct.
4. Cancelling really stops the work in Spark.

If one fails, this page changes before anything is built on it.

What came out:

- **Cancelling needs more than Spark's own.** Spark 4.3 prepares parts of a query in other threads. These can still start work after it has cancelled the query, and then fill every core. The client waits until the operation is over, and then lets one with the same label fail in a new session, because Spark ends everything with that label then.
- **Delta's parser drops parameters.** Spark's older way fills them in after parsing. It works for values, for `LIMIT` and for `IDENTIFIER`.
- **The usual library for Arrow can't read this.** It makes as much room as the data asks for, so a few hundred bytes from an environment could end the server. `internal/spark/arrow.go` reads only text and only what is there.
- **After a restart, an environment with lost work stops only when nothing else runs in it.** Someone who always has a statement running there can put that off. Later, such an environment should take no new statements.
- **A list or struct is JSON,** in which text has quotes, unlike in a column of its own.

## Steps

1. The proofs, with the Spark that CI starts.
2. `internal/spark`: the client, with tests against a pretend Spark that sends nonsense, too much, or nothing.
3. A migration: warehouses, statements and results.
4. Warehouses, on top of `internal/compute`.
5. The four operations for statements.
6. The check with the real parts, the client library, `docs/compat/` and the changelog.

## Tests that must exist

- Two people with different rights run the same statement in the same warehouse. Each gets what they may see.
- A right that is taken away counts from the next statement.
- Nobody reads, cancels or finds someone else's statement. It doesn't exist for them.
- Parameters with quotes and semicolons stay values.
- Cancelling while it waits for room, while it runs, and just as it ends.
- An environment that sends too much or invalid data harms nobody else.
