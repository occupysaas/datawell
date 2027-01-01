# Running people's code

DataWell can start an environment for each person or program that runs code: Spark in a container of its own. It's off until you turn it on. Programs can create clusters and run SQL over the [compatible API](compat/api.md). Running notebooks and jobs isn't there yet.

## Turn it on

`./preview.sh` in the [README](../README.md#try-it) does all of this, with the catalog and sample data. By hand:

You need Docker 28 or later, on a machine that does nothing else important. Podman doesn't work here. Each environment takes 3 GB of memory or more.

```bash
cd deploy/engines
docker compose --profile runner build spark runner
docker compose --profile runner up -d runner
cd ../..
docker compose -f compose.yaml -f compose.runner.yaml up -d
```

Administrators can then create clusters. To let others do it, open Administration, then Groups, and give a group the right to create compute environments.

## SQL

Everyone can run SQL in the warehouse called `SQL`, which is there from the start. A warehouse is a name with a size and an idle time: behind it, each person gets an environment of their own, and it starts with their first statement. That takes some seconds. The [catalog](engines.md) has to be connected, or there are no tables.

- **Only the person who ran a statement sees it and its result,** because the result can hold what was shared with that person only. Administrators don't see it either.
- **Results are kept in DataWell's database for one hour,** up to 25 MiB for one and 250 MiB for one person. The text of a statement is kept for 30 days.
- **Who may:** take the right to use SQL from a group in Administration, or share a warehouse of your own with fewer people over the permissions API.

### Saved queries

- **A saved query is private** until its owner shares it with a person, a group or everyone. Administrators see all of them.
- **Sharing gives the text, never the data.** Whoever runs the query needs their own rights to its tables. So the compatible API refuses `run_as_mode` `OWNER`.
- **Can use, can edit, can manage:** only those who can manage a query share or delete it. The API also has `CAN_READ`. Whoever can read a text can copy and run it, so the page treats it like "can use".
- **Deleted queries stay in the trash for 30 days.** Those who can manage them can take them back.
- **A chart is saved with its query.** Only the page shows it, because the compatible API has no field for it. It finds its columns by name, so give columns with the same name different ones with `AS`. Otherwise the chart can show another one after their order changes.
- **Queries with parameters** can be saved over the API, but the page can't run them yet.

### Results as a file

The page can download a result as CSV. If it shows all the rows, the file has exactly those. It loads at most 1,000, so for more the query runs again, for up to 100,000 rows or 25 MiB.

Text that a spreadsheet would run as a formula gets an apostrophe in front, because data from outside can hold such text. A program that needs the exact text should use the API.

## Python packages

People can install packages in their own environments. It's off until you turn it on. For now, only the [compatible API](compat/api.md) installs them, and nothing uses them yet: notebooks and jobs will, once they run.

```bash
cd deploy/engines
docker compose -f compose.yaml -f compose.packages.yaml --profile runner build spark runner packages
docker compose -f compose.yaml -f compose.packages.yaml --profile runner up -d runner packages
cd ../..
docker compose -f compose.yaml -f compose.runner.yaml -f compose.packages.yaml up -d
```

If the catalog is connected, add `compose.datawell.yaml` in `deploy/engines` and `compose.catalog.yaml` here, as [the guide to the engines](engines.md) says.

Then open Administration, then Python packages:

- **Where packages come from.** PyPI, or a source of your own. With your own source, nothing comes from PyPI. Set the names of its servers in `DATAWELL_PACKAGES_HOSTS` too: the page alone can't open the way to another server.
- **Minimum age.** PyPI's versions have to be 7 days old, unless you change that, because harmful ones are often found in the first days. A source of your own has no such rule, because many don't say how old a version is. So PyPI itself can't be entered as one.
- **Only approved packages.** People can then only ask for the names in your list. What those need comes with them.
- **Licences that need a look.** You can refuse packages under the GPL and similar licences, those that aren't open source, and those that state none. A package can state the wrong licence, so this doesn't replace a legal check.

**An environment never gets the internet.** A separate program fetches the packages, and only their finished files: it runs none of their code. The code runs in the environment of the person who asked, with that person's rights. So only that person or an administrator can choose them.

Set these in `deploy/engines/.env`:

| Setting | Meaning | Default |
|---|---|---|
| `DATAWELL_PACKAGES_HOSTS` | All servers that packages may come from, with ports and commas between them | `pypi.org:443,files.pythonhosted.org:443` |
| `DATAWELL_PACKAGES_NETWORKS` | The private network that your source is in, such as `10.1.2.0/24` | None |
| `DATAWELL_PACKAGES_SPACE` | Space for all packages, in MB. At least twice the next one. | 20480 |
| `DATAWELL_PACKAGES_SET` | Space for the packages of one environment, in MB | 5120 |
| `DATAWELL_PACKAGES_SPARE` | What the disk has to keep free, in MB | 2048 |

To keep the password of a source, DataWell needs `DATAWELL_ENCRYPTION_KEY` in the `.env` next to `compose.yaml`.

## Settings

Set these in `deploy/engines/.env`.

| Setting | Meaning | Default |
|---|---|---|
| `DATAWELL_RUNNER_MAX` | How many environments may exist | 10 |
| `DATAWELL_RUNNER_MEMORY` | Memory for all environments together, in MB | Three quarters of the machine's |
| `DATAWELL_RUNNER_RUNTIME` | `runsc` to use gVisor | Docker's usual one |
| `DATAWELL_RUNNER_RANGE` | Addresses for the environments' networks. Nothing else may use them. | 10.213.0.0/16 |

And these in the `.env` next to `compose.yaml`:

| Setting | Meaning | Default |
|---|---|---|
| `DATAWELL_IDLE_MINUTES` | After how many minutes an unused environment stops, from 10 to 43200. `0` means never. A cluster can have a number of its own. | 60 |
| `DATAWELL_MAX_RUN_HOURS` | How long one query or cell may run, up to 720 hours. | 24 |

An environment that stops loses its variables and temporary tables. Notebooks and tables stay.

## When the server is full

Whoever starts another environment waits, first come, first served, for up to 30 minutes. While someone waits, an environment that nobody used for 10 minutes makes room, unless its own idle time is `0`. If people often wait, use smaller sizes, a shorter idle time or a larger machine.

## How strong the walls are

An environment can reach the catalog and the files, and nothing else: not the internet, the machine, the databases, the storage or another environment. It isn't root, can't change its system, and has limits on memory, processors and programs. If packages are turned on, it sees its own ones in `/packages`, and can only read them.

**All containers share the machine's Linux kernel.** A flaw in it could let code out. Keep the machine updated. If people whom you don't trust run code, install [gVisor](https://gvisor.dev/docs/user_guide/install/), which puts another layer in between, and set `DATAWELL_RUNNER_RUNTIME=runsc`. The runner refuses to start if gVisor is missing, rather than going on without it. In gVisor, code that reaches the limit on programs or memory can end its whole environment, not only itself. Others aren't affected.

**The runner controls Docker, which is as good as control of the machine.** It has no network. Only DataWell can ask it for something, and only for a name and a size.

**Whoever takes over DataWell's server can use every environment,** because Spark has no sign-in of its own. That gives them the environments, not the machine.

`deploy/engines/isolation/check.sh` tries to break out, with and without gVisor. CI runs it on every pull request. It only tries what we thought of: nobody from outside has tried yet. [Trying to break out](break-out-test.md) says how.

## Turn it off

Delete the clusters first, because Compose doesn't know the environments. Then run `docker compose --profile runner down` in `deploy/engines`, and start DataWell without `compose.runner.yaml`.
