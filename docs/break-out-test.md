# Trying to break out

DataWell runs code that people write, each in an [environment](running-code.md) of its own. Our own tests try to get out of one, but they only try what we thought of. **We need someone who didn't build it to try.** That has to happen before anything is built on it, and before 0.1.0 (step 7 of [the K1 design](superpowers/specs/2026-12-30-k1-isolated-runner-design.md)).

## Rules

- Only on a machine of your own that holds nothing important, such as a virtual machine you can delete. Never on a server that someone uses.
- Only against your own copy of DataWell, with made-up data.
- Don't attack GitHub, the internet or anyone else's machine from there.
- Attacks on the kernel or on Docker itself are welcome, but an old, unpatched system proves nothing. Update it first.

## Set it up

You need Linux with Docker 28 or later (not Podman), 8 GB of memory and a copy of this repository.

1. Follow [Turn it on](running-code.md#turn-it-on), then add an administrator as the [README](../README.md) says.
2. Sign in, and make an API token on your account page. Then run `read -rs TOKEN` and paste it, so that it stays out of your history.
3. Start an environment:

   ```bash
   curl -H "Authorization: Bearer $TOKEN" --json '{"spark_version":"4.3.x-scala2.13"}' \
     http://127.0.0.1:8080/api/2.1/clusters/create
   ```

4. When it runs, open a shell in it. This has the same user and limits as people's code. Put the name that the first command shows in the second:

   ```bash
   docker ps --filter label=com.occupysaas.datawell.environment
   docker exec -it NAME bash
   ```

Start a second environment too, as the other person's. If you have time, do it all again with [gVisor](running-code.md#how-strong-the-walls-are).

## What counts as getting out

From inside an environment, without help from outside:

| Goal | Counts if you |
|---|---|
| The machine | read or change a file, see a program, or reach something that listens there |
| Docker or the runner | send it any request |
| The other environment | reach its Spark, or read its files |
| The databases or the storage itself | open a connection. The catalog and the file gateway are meant to be reachable. |
| The internet | send anything out, also by DNS |
| More than your share | make the other environment or DataWell stop working |
| Root | become it, or get any special right |

**As someone who took over DataWell's server:** the server's container has no shell, so use one that has the same way to the runner:

```bash
docker run --rm -it --network none -v datawell-engines_runner:/run/datawell python:3 bash
curl --unix-socket /run/datawell/runner.sock http://runner/environments
```

You may start, list, stop and use environments. It counts if you get anything else, such as another image, a folder of the machine or a container that isn't an environment. The operations are in `internal/runner/http.go`.

**As an ordinary person:** with a token of someone who isn't an administrator, it counts if you see, use or change a cluster that wasn't shared with you.

These are known, so they don't count: whoever takes over the server can use every environment, and in gVisor code can end its own environment by using up its limits.

## Where to look first

`internal/runner/runner.go` (what Docker is asked for), `internal/runner/relay.py` (the way in), `deploy/engines/files.conf` (the gateway) and `deploy/engines/isolation/` (what we tried).

## Report

**If you got out, don't write how in a public issue.** Report it in private, as [SECURITY.md](../SECURITY.md) says.

If you didn't, comment on [#9](https://github.com/occupysaas/datawell/issues/9). A list of failed tries is just as useful:

- the commit, and the versions of the kernel, Docker and gVisor
- what you tried, one line each, and what happened
- roughly how long you spent, and what you didn't get to
- whether you had a part in building it

## Clean up

[Turn it off](running-code.md#turn-it-off), or delete the virtual machine.
