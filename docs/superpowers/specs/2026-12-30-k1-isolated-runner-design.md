# K1: Run code in isolation

Status: approved by the maintainer in conversation (2026-12-30), with leave to use Docker's and gVisor's public documentation for this item. This page is both spec and plan.

## Intent

People's code runs next to other people's data. It must not reach the machine, another person's environment, DataWell's database or a password, even if its author tries.

## Approaches

How strong the wall is:

1. **Locked-down containers.** They run almost everywhere. A flaw in the Linux kernel could still let code out.
2. **Locked-down containers, and gVisor where it is installed (proposed).** gVisor puts another layer between the code and the kernel. DataWell doesn't ship it: whoever runs the server installs it and names it in a setting. Some work gets slower.
3. **A small virtual machine for each person.** The strongest wall. It needs hardware support that many rented servers lack.

People in one company are colleagues, not strangers, so 1 is an acceptable minimum. The guide says plainly that whoever lets strangers run code needs 2 or a machine of their own for them.

## Decisions

- **The runner is a program of its own,** `cmd/runner`, and the only part with access to Docker. That access is as good as control of the machine, so the runner stays small.
- **The runner has no network.** The server talks to it through a socket file that only those two containers share. An environment has no way to it.
- **The server can ask for little:** start an environment for a person or job in one of a few sizes, list them, stop one, and open a connection to one. It can't choose the image, folders, networks or rights. So a hole in the server doesn't open the machine.
- **One environment for each person or job, each on a network of its own.** Colleagues never share one, because Spark Connect has no sign-in here.
- **An environment reaches the catalog and the files, and nothing else.** No internet by default. K3 decides how libraries get in.
- **Every environment is locked down:** no root, no special rights, a read-only system, a temporary folder with a limit, and limits on memory, processors and processes.
- **It gets no secrets when it starts.** The key that says whose data it may read comes later, for each session, and ends soon (C2).
- **Who may start one:** administrators, and people with `allow-cluster-create` (A1). Someone without access to an environment is told that it doesn't exist.
- **In the compatible API, an environment is a cluster,** as programs written for Databricks expect. The node types are our few sizes. A cluster has one person or job that uses it, so permission to attach someone else's isn't offered. What can't be honored, such as several machines, is refused and not ignored.
- **Docker is the truth.** The runner marks what it starts and touches nothing else. After a restart it finds its environments again, and removes networks that nobody uses.
- **Off unless turned on.** Without the runner, DataWell works as today and says that running code isn't set up.

## To prove first

These are assumptions. If one fails, this page changes before anything is built on it.

1. The catalog and the files can join many separate networks, also after they are replaced.
2. The server can reach Spark through the runner without a shared network.
3. Spark works under gVisor, and how much slower it is.
4. Spark works with a read-only system.

### What the first tries showed (2026-12-30, on GitHub's machines)

- **Networks:** Docker ran out after 29 networks when it chose the addresses. With small ranges of our own, 100 worked. So the runner chooses them from a range that can be set.
- **Fixed addresses:** gVisor can't use Docker's name lookup, so the runner gives the catalog and the files the same places in every network, and writes their names into the environment's hosts file.
- **Replaced containers:** the catalog and the files keep their networks over a restart, but not when they are replaced. The runner has to look for that and join them again.
- **Read-only system:** the whole access check passes, with and without gVisor. Spark needs a temporary folder that allows running files, for its own libraries.
- **Reaching Spark:** a small program inside the environment, started by the runner for each connection, joins it to Spark. No shared network is needed, and 300,000 rows came back in under a second.
- **gVisor:** everything works. In two runs, the access check took 78 and 56 seconds with it, and 49 and 53 without. Short queries showed no clear difference. That is too little to promise a speed.
- **The machine itself:** on an ordinary internal network, the machine has an address too, so code could reach what listens there. The runner asks for Docker's isolated mode, which needs Docker 28. The Spark in `deploy/engines/compose.yaml` that everyone shares doesn't have this yet.

## Steps

1. Prove the four points.
2. The runner, with tests against a pretend Docker: what it refuses, and that it touches only its own containers.
3. The server's side: who may start, see and stop an environment, tested with a stranger, a member and an administrator.
4. Break-out tests in CI with two real environments: the machine's files, Docker, the other environment, both databases, the storage, the runner, the internet, and using up memory and processes. Each also checks that the allowed way works, or it would prove nothing.
5. The compatible operations for clusters, in a pull request of their own.
6. A guide on running it, with the limits.
7. A person who didn't build it tries to break out, before 0.1.0 and before anything is built on it.

## Out of scope

Limits that people can change, queues and stopping when idle (K2), libraries (K3), Kubernetes (K4), and notebooks (B2).
