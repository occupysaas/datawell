# DataWell: roadmap design

Status: draft for maintainer approval (2026-12-29).

## Intent

DataWell is an open-source, self-hosted data workspace for small teams: notebooks, SQL, scheduled jobs and a data catalog on top of Apache Spark. Programs written for the main Databricks APIs can use it.

The engines under Databricks are already open source. What a small team lacks is one place that installs together, with sign-in, access rules, notebooks and jobs. DataWell is that place, for companies that run on a few servers. It isn't for very large clusters.

## Decisions

- **Assemble, don't rebuild.** Apache Spark, Delta Lake, Unity Catalog and MLflow do the heavy work. DataWell is the server and app around them.
- **A few servers, not a cloud.** 0.1.0 runs environments in containers on one or more machines. Kubernetes comes later.
- **Isolation comes before notebooks.** This product runs other people's code. K1 must hold before anything is built on it.
- **The API comes from licensed sources.** Catalog operations come from Unity Catalog's Apache-2.0 description. Jobs, workspace, compute and SQL come from the Apache-2.0 Go library, read by a script.
- **Stay away from the Databricks command-line tool's code.** It has Databricks' own licence.
- **DataWell goes on without talks first.** The maintainer decided on 2026-12-30 to drop F2. The goal is a drop-in replacement that works with the other nine products.

## Release 0.1.0

32 of the 41 items make up 0.1.0. The [roadmap](../../paths/README.md) marks them.

## Not planned for 0.1.0

- Kubernetes and automatic scaling
- Rules by row and column
- Dashboards
- Machine learning and model serving
- Continuous loading and streaming
- Scala and R

## The longest chain

This order decides how soon 0.1.0 can ship, whatever the number of people:

F1 → F3 → F5 → A1 → K1 → K3 → B2 → J1 → I1 → I3 → L2 → L3

Give these items to the most available person first. Everything else can run beside them.

## Every plan keeps the same shape

1. Review Databricks' public changelog since the last plan, where the item is about compatibility.
2. Observe or read the permitted sources in `CLEAN_ROOM.md`, and record what you learned in your own words in `docs/compat/observations/`.
3. Storage, through a forward-only migration with an upgrade test.
4. API operations, with the source of each.
5. Behavior, with access checks on every read path.
6. Interface, translated and usable by keyboard.
7. Tests, including one with someone who isn't allowed.
8. Documentation, decisions and known gaps.

## Risks

- **Copied code drifts from its sibling.** A security fix in one project must reach the others. F3 records the source commit, and security fixes name the sibling repositories to check.
- **It runs other people's code.** A hole in K1 exposes every table and secret. Try to break it before building on it, and again in L2.
- **Demand is unproven.** The talks that would have tested it (F2) were dropped on 2026-12-30.
- **It shares the least with the suite.** Sign-in, the app shell and email come from Gidora. The rest is new, and needs someone who has run Spark.
- **Agents agree with each other.** The reviewer of a task is never the model that wrote it.
