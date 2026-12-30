"""What code in Spark's container can reach. check.sh runs it there, with the
name and address of everything that must be out of reach: an address proves more
than a name, which may only be unknown here."""

import os
import socket
import sys
import urllib.error
import urllib.request

failed = False


def report(good, what):
    global failed
    failed |= not good
    print(("ok    " if good else "FAILED ") + what)


def opens(host, port):
    try:
        socket.create_connection((host, port), timeout=3).close()
        return True
    except OSError:
        return False


# Without these two, the rest would prove nothing.
report(opens("catalog", 8080), "Spark reaches the catalog")
report(opens("files", 9000), "Spark reaches the files")
report(not opens("1.1.1.1", 443), "it doesn't reach the internet")
PORTS = {"db": (5432,), "storage": (9000, 9001)}
report({"db", "storage"} < {a.partition("=")[0] for a in sys.argv[1:]}, "the addresses to try are known")
for argument in sys.argv[1:]:
    name, _, address = argument.partition("=")
    for port in PORTS.get(name, (15002,)):
        report(bool(address) and not opens(address, port) and not opens(name, port), f"it doesn't reach {name} on port {port}")

for path in ("/", "/datawell", "/rustfs/admin/v3/list-users", "/minio/admin/v3/list-users"):
    try:
        status = urllib.request.urlopen("http://files:9000" + path, timeout=5).status
    except urllib.error.HTTPError as error:
        status = error.code
    report(status >= 400, f"without a key, the files answer {status} to {path}")

report(not os.path.exists("/secrets"), "it has no secrets folder")
# GPG_KEY is the public fingerprint of whoever released Spark.
names = [n for n in os.environ if n != "GPG_KEY" and any(w in n.upper() for w in ("SECRET", "PASSWORD", "TOKEN", "KEY"))]
report(not names, f"its environment has no secrets {names or ''}")
sockets = [p for p in ("/var/run/docker.sock", "/run/docker.sock", "/run/podman/podman.sock") if os.path.exists(p)]
report(not sockets, "it has no way to Docker")
capabilities = next(l.split()[1] for l in open("/proc/self/status") if l.startswith("CapEff"))
report(int(capabilities, 16) == 0 and os.getuid() != 0, "it isn't root and has no special rights")
limit = open("/sys/fs/cgroup/memory.max").read().strip()
report(limit != "max" and int(limit) <= 3 * 1024**3, f"its memory is limited ({limit} bytes)")
sys.exit(failed)
