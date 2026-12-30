# DataWell

DataWell is an open-source, self-hosted data workspace for small teams: notebooks, SQL, scheduled jobs and a data catalog on top of Apache Spark. Programs written for the main Databricks APIs are meant to work with it. It is licensed [Apache-2.0](LICENSE).

DataWell is an independent project. It is not affiliated with or endorsed by Databricks.

## Status

You can sign in, and manage people and groups. There are no notebooks, SQL, jobs or tables yet. The [roadmap](docs/paths/README.md) lists what is planned and what you can build, and you can [vote for what comes next](docs/voting.md).

## Try it

You need Docker or Podman with Compose.

```bash
docker compose up -d --build
docker compose run --rm datawell add-user -email you@example.com -name "Your name" -admin
```

The second command asks for a password. Then open <http://127.0.0.1:8080>. If something else uses that port, set `DATAWELL_PORT`. `datawell help` lists every setting, and [compose.yaml](compose.yaml) passes on the usual ones.

[Running DataWell](docs/running.md) says how to upgrade it and how to make backups.

## Work on the code

You need Go 1.27, Node 22.12 or newer, and a PostgreSQL 18 database.

```bash
export DATAWELL_DATABASE_URL=postgres://postgres:password@127.0.0.1:5432/postgres
(cd web && npm ci && npm run build)
go run ./cmd/datawell
```

`npm run dev` in `web/` serves the web app with live reload and passes requests on to that server.

[docs/engines.md](docs/engines.md) describes Spark, Unity Catalog and the storage, which the server uses only if you [let it run people's code](docs/running-code.md).

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) and [CLEAN_ROOM.md](CLEAN_ROOM.md) first. Report security problems in private, as [SECURITY.md](SECURITY.md) describes.

[docs/compat](docs/compat/README.md) describes the tool that compares DataWell with a free Databricks account.
