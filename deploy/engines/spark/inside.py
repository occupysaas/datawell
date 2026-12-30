"""What code in Spark's container can reach. check.sh runs it there."""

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
report(opens("storage", 9000), "Spark reaches the storage")
report(not opens("db", 5432), "it doesn't reach the catalog's database")
report(not opens("storage", 9001), "it doesn't reach the storage's console")
report(not opens("1.1.1.1", 443), "it doesn't reach the internet")
for host in sys.argv[1:]:
    report(not opens(host, 15002), f"it doesn't reach another person's Spark ({host})")

for path in ("/", "/datawell", "/rustfs/admin/v3/list-users", "/minio/admin/v3/list-users"):
    try:
        status = urllib.request.urlopen("http://storage:9000" + path, timeout=5).status
    except urllib.error.HTTPError as error:
        status = error.code
    report(status >= 400, f"without a key, the storage answers {status} to {path}")

report(not os.path.exists("/secrets"), "it has no secrets folder")
# GPG_KEY is the public fingerprint of whoever released Spark.
names = [n for n in os.environ if n != "GPG_KEY" and any(w in n.upper() for w in ("SECRET", "PASSWORD", "TOKEN", "KEY"))]
report(not names, f"its environment has no secrets {names or ''}")
sockets = [p for p in ("/var/run/docker.sock", "/run/docker.sock", "/run/podman/podman.sock") if os.path.exists(p)]
report(not sockets, "it has no way to Docker")
capabilities = next(l.split()[1] for l in open("/proc/self/status") if l.startswith("CapEff"))
report(int(capabilities, 16) == 0 and os.getuid() != 0, "it isn't root and has no special rights")
sys.exit(failed)
