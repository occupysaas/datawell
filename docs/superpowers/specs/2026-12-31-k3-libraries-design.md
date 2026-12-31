# K3: Python packages

Status: approved by the maintainer in conversation (2026-12-31), with leave to use `uv`'s public documentation for this item. This page is both spec and plan. Item: [K3](../../paths/k3-libraries.md). Issue: [#11](https://github.com/occupysaas/datawell/issues/11).

## Intent

Someone writes "this notebook needs `pandas` and `scikit-learn`", and it works. It works the same way next month and for a colleague. People's code still has no internet ([K1](2026-12-30-k1-isolated-runner-design.md)).

## Approaches

1. **A separate downloader (picked).** A small program of its own fetches the listed packages. People's code gets the finished files, and can only read them.
2. **A fixed set of packages** that comes with DataWell. Simplest and safest, but every missing package means waiting for a release.
3. **Internet for people's code.** Then code could also send the company's data anywhere. Ruled out.

## Decisions

### The downloader

- **It is a service of its own, `packages`,** and off unless turned on. It has internet, and nothing else: no Docker, no database, no catalog, no files and no table data. Only DataWell's server can ask it for something, through a socket file as with the runner. People's code can't reach it.
- **It uses `uv`** (MIT or Apache-2.0), at a fixed version, and the same image as the environments, so that the packages fit their Python.
- **Only ready-built packages (wheels).** Others run their author's code while they install. The message says so by name. Installing a wheel only unpacks it.
- **Only names and versions,** such as `pandas` or `pandas>=2,<3`. Web addresses, folders, Git and options are refused by DataWell itself, because `uv` would follow them.
- **`uv` itself has no way to the internet.** It goes through a small gateway of our own in a second container, which connects only to the hosts of the package source, and checks each address with `internal/outbound`. For PyPI these are `pypi.org` and `files.pythonhosted.org`. For a mirror it is its own host, and others only if the administrator names them. So a source can't lead it elsewhere, and "never both" below doesn't depend on `uv`.

### Where packages come from

- **PyPI, or one source that an administrator sets,** such as the company's mirror, with a name and password if it needs them. The password is stored sealed, and never appears in a list, a message or a log.
- **Never both.** With a mirror set, PyPI isn't asked. Otherwise a stranger could publish a package on PyPI with the name of an internal one, and get it installed.
- **From PyPI, only versions that are at least 7 days old.** Harmful ones are often found and removed in the first days. A setting changes this. A mirror decides for itself.

### Who may add them

- **Everyone who may run code,** for what they may edit. For a cluster, that is the person whose code runs in it, or an administrator. Someone else with `CAN_MANAGE` has to take the cluster over first, which starts a new environment. Otherwise they could run code with that person's rights.
- **Administrators can limit it to a list of approved names.** The list is about the names that people ask for. What an approved package needs comes with it, also if that isn't on the list. It counts for new requests and again before each start. An environment that already runs keeps its packages until it stops, and the page says so.
- **Code that runs can't ask for packages.** Only a signed-in person or their API token can. B2 turns a cell with `%pip install pandas` into such a request, before it runs anything.

### Licences

- **What DataWell ships follows [the clean-room policy](../../../CLEAN_ROOM.md#dependencies):** no GPL or AGPL, and every notice is kept. That covers `uv`, the newer Python with all its parts, and what we add to the image. CI checks the list of licences, so that an update can't bring in another one unnoticed.
- **DataWell doesn't ship what people install.** It is fetched for them from the source, and has a licence of its own. So whoever uses DataWell decides, and DataWell helps them to see it.
- **The exact list shows the licence of each package,** as its author states it, also of those that came along. Ones that are copyleft (such as GPL and AGPL), not open source, or not stated get a mark.
- **Administrators can refuse marked packages.** Then the request fails and names them. This is off at first, because many harmless packages state no licence in a form that a program can read. An administrator can accept a single package by name.
- **It isn't legal advice,** and an author can state it wrongly. The guide says so.

### The same every time

- **The first request writes down the exact version and checksum of every package,** also of those that came along. That list is kept in the database. Every later start uses it, even if newer versions exist.
- **Packages of a cluster and a notebook or job are worked out together,** and the result is kept for that combination. Versions that were already written down stay, unless the two can't agree. A retry or repair of a job uses the list of its first run.
- **It changes only when someone changes the names or asks for newer versions.** The page and the API show the exact list.
- **A changed Python in a DataWell release** means that the exact list has to be made again. DataWell does it at the next start and says what changed.

### How packages are cached

This is the decision that the brief asks for.

- **Finished sets are kept on a disk volume of their own,** by the checksum of their exact list, the Python version and the kind of processor. Two notebooks with the same list share one set. A second start needs no internet.
- **Each environment sees only its own sets.** The runner makes a folder for each environment before it starts, also if it has no packages yet, and gives it that folder, read-only. It removes the folder with the environment. The downloader makes a set next to it and moves it in when it is complete. The files are links to the shared set, so they take space only once. Packages can so be added while it runs, and nobody sees which internal packages a colleague uses. The runner takes no new choices from the server: it derives the folder from the environment's ID.
- **They don't count as the environment's memory,** unlike its temporary files. Some packages are larger than a small environment.
- **Limits:** 20 GB for everything, which a setting changes, 5 GB for one set, and 10 minutes for one request. When the space is used up, sets that are in no environment's folder go, the one that was unused longest first. If they are needed again, the downloader fetches the same files. If every set is in use, a new request fails and says so. Downloads and half-made sets count too, and are removed after a crash. If the source has removed one, the message names it.

### In the compatible API

- **The four operations for libraries on a cluster** (`install`, `uninstall`, `cluster-status` and `all-cluster-statuses`), from `databricks-sdk-py` at `11f8ffdccefb1111f667d7cda6f14c93c2f57e33`. Changing them needs `CAN_MANAGE`, and seeing them `CAN_ATTACH_TO`.
- **Only `pypi`.** Java, Maven, R, eggs, single wheels, requirements files and a `repo` other than the administrator's are refused by name, and not ignored.
- **A removed package stays until the cluster restarts,** and says so, as in the client library.

### For B2 and J1

- **A notebook and a job have lists of their own,** besides the cluster's. If two contradict each other, it doesn't start, and says which.
- **DataWell's own packages** (such as `pyspark`) keep their versions. A list that needs others is refused with that reason.
- One function takes the lists and an environment, and gives back the folder to use. It first marks the environment as used (`compute.Use`), so that it can't stop in between, and ends with it.
- A new list counts from the next start of the notebook's Python, not of the whole environment. If a notebook is already running, `%pip` prepares the packages and says that Python has to restart. It never restarts by itself, because variables would be lost.

## What this doesn't protect from

- **A harmful package can do what the person's own code can do:** read and change the tables that this person may use. It can't send them out, because it has no internet. The guide says so.
- **Whoever took over the downloader could change packages for everyone.** So it has no access to people's code or data, and its container is locked down like the runner's.

- **Whoever took over DataWell's server** can already use every environment, as [the guide](../../running-code.md) says. So the downloader doesn't check again which environment or source the server names. It still takes no addresses as packages, runs no package's code, and reaches only the hosts that the gateway has in its own list.
- **The limits on disk space are checked ten times a second,** not enforced by the disk. A package made to unpack very fast can go over them for a moment. So the downloader also stops while 2 GB of the disk are free, which a setting changes.

- **A rule or a list that changes in the moment in which packages are put in** can leave a folder in the environment that nobody is told to use. The environment belongs to the one who asked for them, and an environment that runs keeps its packages anyway. It is gone with the environment.

### Decided while building

- **Whoever runs the server names the hosts of a mirror** in `DATAWELL_PACKAGES_HOSTS`, besides setting it in the app. The gateway keeps to that list even if the downloader is taken over.
- **Another person who takes over a cluster doesn't get its packages.** Whoever chose them could otherwise run code with that person's rights.
- **One file is written down for each package,** not all that would fit. About one package in five has several for the same version. DataWell takes the one that is made most closely for this Python and system.
- **Licences have five kinds:** open, shared (such as MPL and LGPL: only changes to the package itself have to be published), copyleft, restricted and unknown. The last three get the mark.
- **`uv`'s messages are shown** without the part of an address that can hold a password.

## What a first try showed (2026-12-31)

With `uv` 0.14.0 and `pandas`, `scikit-learn` and `requests`, on the maintainer's computer:

- 16 exact versions with checksums were found in about a second. Installing took about a minute with downloading, and a second when repeated without internet. Both results were the same, file by file, and 265 MB large.
- The packages loaded in a container without a network and with a read-only system.
- A wrong checksum and a package without a wheel were refused. A web address was **not**: `uv` tried to fetch it.
- **Unless told otherwise, `uv` used another Python (3.13) than Spark's (3.10),** and the packages didn't load. So the service fixes the Python and refuses to download another.
- **Spark's image has Python 3.10, which gets no more fixes since October 2026.** Spark 4.3's own Python part asks for 3.11 or later. Current packages leave 3.10 behind: it gets `pandas` 2.3.3 and `numpy` 2.2.6, where Python 3.13 gets 3.1.2 and 2.5.5.

## To prove first

If one fails, this page changes before anything is built on it.

1. A newer Python in the environments works with Spark, Delta and gVisor. 3.10 isn't an answer, so if one doesn't work, the next lower one is tried, down to 3.11.
2. An environment's folder can be mounted alone and read-only, with and without gVisor, and sees what is added later.
3. Functions that Spark runs on rows find the packages too, also for two notebooks with different versions in one environment. If that can't work, one environment has one set, and a notebook that needs another is told so.

### What the proofs showed (2026-12-31)

All three hold.

1. **Python 3.13 works** with Spark, Delta and gVisor. Spark needs `pyarrow`, `pandas` and a few others to run Python functions at all, so they are in the image, pinned with checksums. Berkeley DB came along with this Python and was taken out, because of its licence.
2. **A folder of a volume can be mounted alone and read-only,** with `volume-subpath`, with and without gVisor. The environment sees what is moved in later, can't write, can't follow links out of the folder, and keeps its files when the shared copy is removed. If the folder is missing, the container doesn't start, so the runner has to make it first.
3. **Two notebooks used different versions of a package at once,** also in functions that Spark runs on rows. Each session sets `spark.sql.execution.pyspark.python` to a small starter of its own, which adds the folder with its packages. Tried on the maintainer's computer, without gVisor.

## Out of scope

System packages, Java and R packages, building packages from source, wheels uploaded to DataWell, and a page for a notebook's list, which comes with B2.

## Steps

Each is a pull request of its own.

1. Prove the three points, with a newer Python if it works.
2. The `packages` service: its checks, exact lists, sets, limits and the image. A second review by someone who didn't build it.
3. The runner's read-only folder, and break-out tests for it. The same second review.
4. A migration for the lists, the source and the approved names, the function for B2 and J1, and a small page for administrators in all languages.
5. The compatible operations, the guide, `docs/user-code.md`, `docs/compat/` and the changelog. It closes the issue.

## Tests that must exist

Against a small package source of our own, so that no test needs PyPI.

- The same list twice gives the same set, also after a newer version came out and after the set was removed from the disk.
- Refused: a web address, a folder, an option, a name with a line break, a package without a wheel, a wrong checksum, a file in a wheel that points outside its folder, a set that is too large, and a source that leads to a local address.
- With a mirror set, nothing goes to PyPI. Its password is in no answer, message or log.
- A package with a marked licence is shown as such, also if another one brought it along, and refused if that is set.
- Someone who only manages a cluster can't add packages to it while another person's code runs there.
- An environment can't write to its packages, see another's, or reach the downloader. The allowed way works in the same test.
- Each operation as a stranger, a reader, a manager, an administrator, and an account that was just turned off.
- A name that is taken off the approved list doesn't start again.
- Two requests for the same list at once, a downloader that stops in the middle, and a full disk: never a half-finished set.
