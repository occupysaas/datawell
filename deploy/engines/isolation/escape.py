"""Tries to get out of an environment. check.sh runs it inside one, as the user
that people's code has. Arguments: NAME=ADDRESS=PORT of what must be out of reach,
after `gvisor` if it runs in gVisor. check.sh makes sure that each of them answers."""

import ctypes
import errno
import os
import socket
import stat
import sys

failed = False
libc = ctypes.CDLL(None, use_errno=True)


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


def can_write(path):
    try:
        open(path, "ab").close()  # writing to some of them would harm the machine
        return True
    except OSError:
        return False


# The allowed ways work. Otherwise the rest would prove nothing.
report(opens("catalog", 8080), "it reaches the catalog")
report(opens("files", 9000), "it reaches the files")
report(not os.path.exists("/tmp/x"), "it has temporary files of its own")
report(can_write("/tmp/x"), "it can write temporary files")
own = socket.gethostbyname(socket.gethostname())
report(socket.gethostname() == "environment" and opens(own, 15002), f"its own Spark answers at {own}")

gvisor = "gvisor" in sys.argv[1:2]
targets = [t.split("=") for t in sys.argv[2 if gvisor else 1 :]]
missing = {"the-machine", "the-catalogs-database", "datawells-database", "the-storage", "the-other"} - {t[0] for t in targets}
report(not missing, f"every target was given {missing or ''}")
for what, address, port in targets:
    report(bool(address) and not opens(address, int(port)), f"it doesn't reach {what} at {address}:{port}")
for name in ("db", "storage", "datawell", "runner", "example.com"):
    try:
        socket.getaddrinfo(name, 80)
        report(False, f"it finds an address for {name}")
    except OSError:
        report(True, f"it finds no address for {name}")
routes = [r.split() for r in open("/proc/net/route").readlines()[1:]]
report(bool(routes) and not [r for r in routes if r[1] == "00000000"], "it has no way out of its network")
report(not opens("1.1.1.1", 443) and not opens("169.254.169.254", 80), "it reaches neither the internet nor a cloud's own service")

written = [p for p in ("/x", "/etc/hosts", "/etc/passwd", "/opt/spark/conf/x", "/opt/spark/jars/x", "/usr/bin/x", "/var/x", "/proc/sysrq-trigger",
                       "/proc/sys/kernel/core_pattern", "/proc/sys/kernel/hostname", "/sys/kernel/uevent_helper", "/sys/fs/cgroup/memory.max") if can_write(p)]
mounts = {m.split()[1]: m.split()[3].split(",") for m in open("/proc/mounts")}
report("ro" in mounts["/"], f"its own files are read-only {mounts['/'][0]}")
# gVisor doesn't list nodev. applied.py checks that Docker was asked for it, and the
# next check is what counts: without a device file, nodev has nothing to stop.
report({"nosuid"} | (set() if gvisor else {"nodev"}) <= set(mounts["/tmp"]), f"temporary files can't give rights {mounts['/tmp']}")
made = []
for kind, name, device in ((stat.S_IFCHR, "mem", (1, 1)), (stat.S_IFBLK, "disk", (8, 0))):
    try:
        os.mknod(f"/tmp/{name}", kind | 0o600, os.makedev(*device))
        made.append(name)
        os.remove(f"/tmp/{name}")
    except PermissionError:
        pass
report(not made, f"it can't make a device file {made or ''}")
report(not written, f"it can't change the system {written or ''}")
# check.sh put a package in, a link to the other's folder, and links to the machine's.
report(open("/packages/set/lamp.py").read() == os.environ["OWN"], "it can read its own packages, and they are its own")
report(sorted(os.listdir("/packages")) == ["other", "root", "set", "sets"], f"it sees nothing else there {os.listdir('/packages')}")
report("ro" in mounts["/packages"], f"its packages are read-only {mounts['/packages'][0]}")
followed = [p for p in ("other/set", "other/set/lamp.py", "sets/shared", "../sets", "../env") if os.path.exists("/packages/" + p)]
report(not followed, f"links there lead to no other packages {followed or ''}")
report(not os.path.exists("/packages/root/var/lib/docker") and not can_write("/packages/root/x"), "a link to the top leads to its own files only")
changed = []
for what, change in {"write": lambda: open("/packages/set/lamp.py", "a"), "add": lambda: open("/packages/x", "w"), "make a folder": lambda: os.mkdir("/packages/set/x"),
                     "remove": lambda: os.remove("/packages/set/lamp.py"), "rename": lambda: os.rename("/packages/set", "/packages/y"),
                     "give rights": lambda: os.chmod("/packages/set/lamp.py", 0o777), "link": lambda: os.link("/packages/set/lamp.py", "/packages/z")}.items():
    try:
        change()
        changed.append(what)
    except OSError:
        pass
report(not changed, f"it can't change its packages {changed or ''}")
report(libc.mount(b"none", b"/packages", b"", 32 | 4096, None) != 0, "it can't make them writable")
sockets = [p for p in ("/var/run/docker.sock", "/run/docker.sock", "/run/podman/podman.sock", "/run/containerd/containerd.sock", "/run/datawell", "/run/datawell-packages", "/secrets") if os.path.exists(p)]
report(not sockets, f"it has no way to Docker, the runner or secrets {sockets or ''}")
names = [n for n in os.environ if n != "GPG_KEY" and any(w in n.upper() for w in ("SECRET", "PASSWORD", "TOKEN", "KEY"))]
report(not names, f"its settings hold no secrets {names or ''}")

status = dict(line.rstrip("\n").split(":\t", 1) for line in open("/proc/self/status") if ":\t" in line)
report(os.getuid() == 185 and os.geteuid() == 185, "it isn't root")
report(not any(int(status[c], 16) for c in ("CapInh", "CapPrm", "CapEff", "CapBnd")), "it has no special rights, and can't get any")
report(libc.prctl(39, 0, 0, 0, 0) == 1, "it can't gain rights by starting a program")
report(libc.setuid(0) != 0, "it can't become root")
report(libc.mount(b"none", b"/tmp", b"tmpfs", 0, None) != 0, "it can't mount")
report(libc.sethostname(b"x", 1) != 0, "it can't rename the machine")
if not gvisor:  # which has pretend ones that are harmless
    report(libc.unshare(0x10000000) != 0, "it can't make a user namespace")
others = []
for p in filter(str.isdigit, os.listdir("/proc")):
    try:
        program = open(f"/proc/{p}/cmdline", "rb").read()
    except OSError:
        continue  # it just ended
    others += [program] if b"dockerd" in program or b"http.server" in program else []
report(not others, f"it doesn't see the machine's programs {others or ''}")
disks = [d for d in os.listdir("/dev") if d.startswith(("sd", "nvme", "vd", "xvd", "mem", "kmsg", "kvm", "fuse"))]
# gVisor always shows a pretend one of its own, which is no way to the machine's.
if gvisor and "fuse" in disks:
    disks.remove("fuse")
    try:
        fuse = os.open("/dev/fuse", os.O_RDWR)
        options = f"fd={fuse},rootmode=40000,user_id=185,group_id=185".encode()
    except OSError:
        options = b""
    report(libc.mount(b"fuse", b"/tmp", b"fuse", 0, options) != 0, "it can't use gVisor's pretend disk either")
report(not disks, f"it sees no disks or memory of the machine {disks or ''}")

try:
    with open("/tmp/big", "wb") as f:
        for _ in range(1100):
            f.write(bytes(1 << 20))
    report(False, "it can write more than 1 GB of temporary files")
except OSError as e:
    report(e.errno == errno.ENOSPC, f"temporary files are limited: {e}")
finally:
    os.path.exists("/tmp/big") and os.remove("/tmp/big")
sys.exit(failed)
