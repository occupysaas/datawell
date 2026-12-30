# Running people's code

DataWell can start an environment for each person or program that runs code: Spark in a container of its own. It's off until you turn it on. Notebooks and jobs, which will use it, aren't there yet. Programs can already create clusters over the [compatible API](compat/api.md).

## Turn it on

You need Docker 28 or later, on a machine that does nothing else important. Podman doesn't work here. Each environment takes 3 GB of memory or more.

```bash
cd deploy/engines
docker compose --profile runner build spark runner
docker compose --profile runner up -d runner
cd ../..
docker compose -f compose.yaml -f compose.runner.yaml up -d
```

Administrators can then create clusters. To let others do it, open Administration, then Groups, and give a group the right to create compute environments.

## Settings

Set these in `deploy/engines/.env`.

| Setting | Meaning | Default |
|---|---|---|
| `DATAWELL_RUNNER_MAX` | How many environments may exist | 10 |
| `DATAWELL_RUNNER_RUNTIME` | `runsc` to use gVisor | Docker's usual one |
| `DATAWELL_RUNNER_RANGE` | Addresses for the environments' networks. Nothing else may use them. | 10.213.0.0/16 |

DataWell doesn't yet add up the memory that environments take, nor stop idle ones (K2). Choose the first setting so that all of them fit.

## How strong the walls are

An environment can reach the catalog and the files, and nothing else: not the internet, the machine, the databases, the storage or another environment. It isn't root, can't change its system, and has limits on memory, processors and programs.

**All containers share the machine's Linux kernel.** A flaw in it could let code out. Keep the machine updated. If people whom you don't trust run code, install [gVisor](https://gvisor.dev/docs/user_guide/install/), which puts another layer in between, and set `DATAWELL_RUNNER_RUNTIME=runsc`. The runner refuses to start if gVisor is missing, rather than going on without it. In gVisor, code that reaches the limit on programs or memory can end its whole environment, not only itself. Others aren't affected.

**The runner controls Docker, which is as good as control of the machine.** It has no network. Only DataWell can ask it for something, and only for a name and a size.

**Whoever takes over DataWell's server can use every environment,** because Spark has no sign-in of its own. That gives them the environments, not the machine.

`deploy/engines/isolation/check.sh` tries to break out, with and without gVisor. CI runs it on every pull request. It only tries what we thought of: nobody from outside has tried yet. [Trying to break out](break-out-test.md) says how.

## Turn it off

Delete the clusters first, because Compose doesn't know the environments. Then run `docker compose --profile runner down` in `deploy/engines`, and start DataWell without `compose.runner.yaml`.
