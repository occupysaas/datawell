# DataWell

DataWell is an open-source, self-hosted data workspace for small teams: notebooks, SQL, scheduled jobs and a data catalog on top of Apache Spark. Programs written for the main Databricks APIs are meant to work with it. It is licensed [Apache-2.0](LICENSE).

DataWell is an independent project. It is not affiliated with or endorsed by Databricks.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/notebook-dark.png">
  <img src="docs/images/notebook-light.png" alt="A notebook about a bike shop's weekly sales: a text, Python code in colors, and a table with orders and revenue by category">
</picture>

A preview with made-up data. DataWell can't run notebooks yet, so the table came with the example.

<details>
<summary>More screenshots</summary>

![The notebooks of a bike shop in a list, each with its language and when it was changed](docs/images/notebooks.png)

<img src="docs/images/notebook-hebrew-phone.png" width="320" alt="The same notebook on a phone, with the app in Hebrew and laid out from right to left">

</details>

## Status

You can sign in, manage people and groups, and write and share notebooks. Notebooks can't be run yet, and there is no SQL, jobs or tables. The [roadmap](docs/paths/README.md) lists what is planned and what you can build, and you can [vote for what comes next](docs/voting.md).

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
