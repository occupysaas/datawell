# The engines

DataWell is built on Apache Spark, Delta Lake, Unity Catalog and storage that speaks Amazon's S3 protocol. `deploy/engines/` starts them together. DataWell's own server can start [environments](running-code.md) with this Spark. C1 connects the catalog.

## Start them

You need Docker or Podman with Compose, about 4 GB of free memory and 6 GB of disk space.

```bash
cd deploy/engines
docker compose up -d --build --wait spark
```

Nothing is reachable from outside the containers, and passwords and keys are made up at the first start. `docker compose down --volumes` deletes everything, including the tables.

`./check.sh` starts a separate copy, runs the checks below and deletes it again. CI runs it on every pull request.

## Connecting DataWell to the catalog (C1)

The engines alone keep Unity Catalog's own Casbin rules, so `./check.sh` works without DataWell. To let DataWell decide every catalog permission and serve the compatible Unity Catalog API in front of it, add `deploy/engines/compose.datawell.yaml` to the engines and `compose.catalog.yaml` to DataWell:

```bash
cd deploy/engines
docker compose -f compose.yaml -f compose.datawell.yaml up -d --build --wait spark
```

```bash
docker compose -f compose.yaml -f compose.catalog.yaml up -d --build --wait
```

You can start the engines and DataWell in either order: in the DataWell-attached setup, `setup.sh` retries `503 UNAVAILABLE` for up to two minutes while waiting for DataWell's policy port, and moving from the standalone setup to the DataWell-attached setup keeps existing tables.

- **Fail-closed:** Unity Catalog asks DataWell over an unpublished internal port (`:8081`) on a dedicated `catalog` network shared only by `datawell` and `catalog`. If DataWell is down or unreachable, Unity Catalog refuses every request (`503 UNAVAILABLE`), so Spark cannot open tables while DataWell is down. Never publish port `8081`.
- **Spark managed tables:** Creating a managed table from Spark requires owning the schema (or being an administrator), because Unity Catalog's permission question for an unfinalized staging table does not name its creator.
- **External engines (such as DuckDB):** Add `deploy/engines/compose.external-files.yaml` to publish only the `files` gateway on `127.0.0.1:9000` (loopback only). Put TLS in front before opening it beyond this machine, and never publish the `storage` container itself.
- **`./check-datawell.sh`** checks DataWell connected to Unity Catalog, Spark and storage end-to-end.

## Versions that work together

| Part | Version | Licence |
|---|---|---|
| Apache Spark, with Spark Connect | 4.3.0 (Scala 2.13, Java 21) | Apache-2.0 |
| Python for people's code, built by [python-build-standalone](https://github.com/astral-sh/python-build-standalone) | 3.13.18 | PSF-2.0, and permissive ones for its parts. The image leaves out `_dbm`, because Berkeley DB's licence isn't one of them |
| Python packages that Spark needs | `deploy/engines/spark/requirements.txt` | BSD, MIT, PSF-2.0 and Apache-2.0. `numpy` contains GCC's runtime library: GPL-3.0 with an exception that allows any use |
| Delta Lake | 4.5.0 | Apache-2.0 |
| Unity Catalog, server and Spark library | 0.8.0 | Apache-2.0 |
| Hadoop's S3 library | 3.5.0, the version that Spark has | Apache-2.0 |
| RustFS (storage) | 1.0.7 | Apache-2.0 |
| PostgreSQL (the catalog's own data) | 18.7 | PostgreSQL |
| nginx (gateway in front of the storage) | 1.30.9 | BSD-2-Clause |

Images are pinned by digest. Change versions together, and only when `check.sh` passes.

### Why not RustFS 1.1.0

Delta can't create tables on it. Before Delta creates a table, it asks for files that don't exist yet. Unity Catalog's keys may list one table's folder only, and for such a key RustFS 1.1.0 answers 403 (refused) instead of 404 (not there). Delta then gives up. With a key that may list everything, 1.1.0 answers 404.

RustFS does this [on purpose](https://github.com/rustfs/rustfs/pull/9569), and its tests expect it, so don't wait for a RustFS version that changes it. Everpure FlashBlade answers the same way, and Unity Catalog has [an open report](https://github.com/unitycatalog/unitycatalog/issues/2576) about creating Iceberg tables there. The [proposed fix](https://github.com/unitycatalog/unitycatalog/pull/2888) covers Iceberg files that the catalog writes itself, not Delta tables that Spark writes. We haven't tested what Amazon S3 answers.

1.0.7 has published security problems that 1.1.0 fixes. The two that concern permissions need something that we don't use: [bucket policies](https://github.com/rustfs/rustfs/security/advisories/GHSA-5w3q-7xwp-p66h) and [policies with variables](https://github.com/rustfs/rustfs/security/advisories/GHSA-8j3r-vh3g-cf53). Don't add either. The rest concern the Swift interface, the console, storage tiers, quotas, legal holds, RustFS's own table catalog and recovery after interrupted deletes. **The previews of 0.1.0 still use 1.0.7:** only the catalog and the gateway reach it, and the gateway refuses its administration. **Before 0.1.0 itself, move to a version without these problems.** That needs a change in Unity Catalog or Delta, or another storage server.

## How access works

1. DataWell signs a short identity token for a person. The catalog accepts it from that one address only and returns a token of its own, which ends after an hour.
2. The person's Spark session sends that token to the catalog.
3. For each table, the catalog checks the person's permissions and returns a storage key for that table's folder, for reading only or for reading and writing. It ends after an hour.
4. Spark reads the files with that key, through a gateway (`files`). The gateway passes on requests for the bucket that holds the tables and refuses everything else.

The gateway is there because RustFS answers part of its administration to any key that it made. With a key for reading one table, it listed all keys in use and accepted a request to delete accounts. Spark has no network to the storage itself. Only the catalog has one, to get keys.

## What the check proves

- **Sign-in:** the catalog refuses missing, forged and ended tokens, tokens from another address or for another program, and people without an account.
- **Permissions:** someone can't read a table before they may, nor change it if they may only read. That holds by name, by folder and with the storage key. Once access is removed, new and running sessions are refused.
- **Storage keys:** a key for one table doesn't open, list, change, delete or copy anything else. It can't be exchanged for a stronger key, and the gateway refuses the storage's administration, however its address is written.
- **Spark's container:** code in it can't reach the catalog's database, the storage itself, the internet or another person's Spark. It has no passwords or master keys, and its memory is limited.
- Tables are still there after a restart, and can be read again after the storage alone restarts.

## Known limits

- **A storage key works until it ends,** up to an hour, even if access is removed meanwhile. Spark asks the catalog again for each query, but a copied key doesn't.
- **Spark Connect here has no sign-in.** Whoever reaches a Spark can use it and see its sessions. So every person needs a Spark on a network of their own (K1). Two people must never share one.
- **The catalog has the storage's master key.** Whoever takes over the catalog's server can read every table.
- **The catalog alone knows people, not groups.** With DataWell connected, groups work (C2).
- **A managed table that was deleted keeps its files for a while,** usually 7 days. Until then, someone who may make tables in that schema could get a key for them if they know the table's ID.
- **The gateway is what protects the storage's administration.** Never give anything that runs people's code a network to `storage`.
- **People who may create tables can register one at a folder of the catalog's own container,** such as `file:///secrets`. Unity Catalog 0.8.0 accepts that for Delta tables, and no setting refuses it. No key comes with it, and Spark would look for the folder in its own container. C1 should refuse such addresses.
- **The Spark that `compose.yaml` starts for everyone is only for trying the engines.** It can write to its own disk without a limit, and reach what listens on the machine. Environments that the runner starts can't.
- **After a change of signing key,** the catalog can refuse sign-ins for a while, because it limits how often it fetches keys. Publish a new key before using it (C1).
- Traffic between the containers isn't encrypted. Keep all of them on one machine.
- One storage server on one disk: no copies and no backups yet.
