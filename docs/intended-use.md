# How DataWell is meant to be used

> [!IMPORTANT]
> **DataWell can't connect to other databases yet.** This page describes what it is being built for, so that you can plan for it. [S1](paths/s1-suite-data.md) and [#95](https://github.com/occupysaas/datawell/issues/95) say where it stands.

Your applications keep their own databases. DataWell stands beside them, for questions that need a lot of data or data from several applications. It doesn't replace those databases, and never writes to them.

```text
your application ──> its PostgreSQL or MySQL ──> a read-only copy ──> DataWell
```

## Give DataWell a read-only copy

We recommend a **read replica**: a second server that follows the first one and only answers questions. Both PostgreSQL and MySQL have this built in, and most hosting companies offer it.

- Heavy reports don't slow down your application.
- Nothing in DataWell can change your application's data.
- It is usually seconds behind.

A small application can do without one. Then give DataWell a login that may only read, and copy the data at a quiet hour.

## Give its login only what it needs

A replica holds everything that the original does, also passwords and private messages. So also with a replica:

- **Make a login of its own for DataWell,** which may only read.
- **Open only the tables that you need,** or views without the sensitive columns.
- **Leave out** passwords, keys, sign-in sessions, pay, medical data and private messages.
- **Allow connections only from DataWell's machine,** and encrypt them.

You make the login and its rights on the original server. The replica takes them over.

## Copy, or ask directly

| | Copy on a schedule | Ask the database directly |
|---|---|---|
| Good for | Reports, history, large tables, and joining several applications | Small lookups and current numbers |
| How fresh | As of the last copy | Seconds behind |
| Work for the database | Once per copy | Each time someone asks |
| Item | [S1](paths/s1-suite-data.md) | [#95](https://github.com/occupysaas/datawell/issues/95), an idea to vote for |

**Start with a daily copy.** Each copy can be kept, so people can ask how things changed, which most applications don't remember.

In both cases, DataWell decides who may read which table. The database sees only one login for everyone.

## PostgreSQL first

The other OccupySaaS products use PostgreSQL, so it comes first. MySQL follows. Its official Java connector has the GPL, which [our policy](../CLEAN_ROOM.md#dependencies) doesn't allow in what we ship, so DataWell will need another one.
