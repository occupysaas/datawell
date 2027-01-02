# DataWell

DataWell is an open-source, self-hosted data workspace for small teams: notebooks, SQL, jobs and a data catalog on top of Apache Spark. Programs written for the main Databricks APIs are meant to work with it. It is licensed [Apache-2.0](LICENSE).

DataWell is an independent project. It is not affiliated with or endorsed by Databricks.

> [!WARNING]
> **Preview: not ready for production.** Use it only with made-up data and people you trust. It hasn't had a full security review, and nobody has yet properly tested whether code can break out of its sandbox. Things may break or change, and you may not be able to keep your data when you upgrade.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/notebook-dark.png">
  <img src="docs/images/notebook-light.png" alt="A notebook about a bike shop's weekly sales: a text, Python code in colors, and a table with orders and revenue by category">
</picture>

A preview with made-up data.

<details>
<summary>More screenshots</summary>

![The notebooks of a bike shop in a list, each with its language and when it was changed](docs/images/notebooks.png)

<img src="docs/images/notebook-hebrew-phone.png" width="320" alt="The same notebook on a phone, with the app in Hebrew and laid out from right to left">

![A failed run of a bike shop's weekly job: the reason at the top, and a drawing of its five steps with their results](docs/images/job-run.png)

</details>

## Status

You can sign in, manage people and groups, browse tables, run SQL, see results as charts, save and share queries, and write, run and share notebooks in Python and SQL. You can also open Python and SQL files imported through the workspace API. You can make [jobs](docs/jobs.md) of several steps, run them on a schedule, and see and repair their runs. Passwords and keys for your code are kept encrypted as [secrets](docs/running.md#secrets). There are no dashboards yet. Tables are shared over the API, not in the app yet. The [roadmap](docs/paths/README.md) lists what is planned and what you can build, and you can [vote for what comes next](docs/voting.md).

## What it is for

Your applications keep their own PostgreSQL or MySQL databases. DataWell is meant to stand beside them and read from a **read-only copy**, so that reports never slow them down or change anything. It can't connect to other databases yet. [How DataWell is meant to be used](docs/intended-use.md) says what to plan for.

## Try it

> [!WARNING]
> **Preview: not ready for production.** Use it only with made-up data and people you trust. It hasn't had a full security review, and nobody has yet properly tested whether code can break out of its sandbox. Things may break or change, and you may not be able to keep your data when you upgrade.

You need Docker 28 or later (not Podman), about 8 GB of free memory and 10 GB of disk space, on Linux or on Windows with WSL 2.

```bash
./preview.sh
```

The first time, this takes 5 to 15 minutes. It asks for an email address, a name and a password for your account, adds the tables of a made-up bike shop, and says which address to open. Then choose **SQL editor** and try:

```sql
SELECT category, sum(quantity * price) AS sales
FROM main.bike_shop.orders JOIN main.bike_shop.products USING (product_id)
GROUP BY category
```

Or open **Notebooks**, then **Shared**, then **Bike shop sales**, and choose **Run all**.

`./preview.sh stop` stops it and keeps the data. `./preview.sh delete` deletes the preview with everything in it. A computer has one preview, also if you download it twice. Neither command touches a DataWell that you started another way.

To run only the app, without tables and SQL, use `docker compose up -d --build`, and then `docker compose run --rm datawell add-user -email you@example.com -name "Your name" -admin`. That works with Podman too.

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
[Jobs and runs](docs/jobs.md) shows how to run steps in order and share their results.

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) and [CLEAN_ROOM.md](CLEAN_ROOM.md) first. Report security problems in private, as [SECURITY.md](SECURITY.md) describes.

[docs/compat](docs/compat/README.md) describes the tool that compares DataWell with a free Databricks account.
