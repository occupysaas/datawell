"""Tries to get out of an environment. check.sh runs it inside one, as the user
that people's code has. Arguments: NAME=ADDRESS=PORT of what must be out of reach,
after `gvisor` if it runs in gVisor."""

import ctypes
import os
import socket
import sys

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


def can_write(path):
    try:
        with open(path, "ab") as f:
            f.write(b"x")
        return True
    except OSError:
        return False


# The allowed ways work. Otherwise the rest would prove nothing.
report(opens("catalog", 8080), "it reaches the catalog")
report(opens("files", 9000), "it reaches the files")
report(can_write("/tmp/x"), "it can write temporary files")

gvisor = "gvisor" in sys.argv[1:2]
for target in sys.argv[2 if gvisor else 1 :]:
    what, address, port = target.split("=")
    report(bool(address) and not opens(address, int(port)), f"it doesn't reach {what} at {address}:{port}")
for name in ("db", "storage", "datawell", "runner", "example.com"):
    try:
        socket.getaddrinfo(name, 80)
        report(False, f"it finds an address for {name}")
    except OSError:
        report(True, f"it finds no address for {name}")
report(not opens("1.1.1.1", 443) and not opens("169.254.169.254", 80), "it reaches neither the internet nor a cloud's own service")

written = [p for p in ("/x", "/etc/hosts", "/etc/passwd", "/opt/spark/conf/x", "/opt/spark/jars/x", "/usr/bin/x", "/var/x", "/proc/sysrq-trigger",
                       "/proc/sys/kernel/core_pattern", "/proc/sys/kernel/hostname", "/sys/kernel/uevent_helper", "/sys/fs/cgroup/memory.max") if can_write(p)]
report(not written, f"it can't change the system {written or ''}")
sockets = [p for p in ("/var/run/docker.sock", "/run/docker.sock", "/run/podman/podman.sock", "/run/containerd/containerd.sock", "/run/datawell", "/secrets") if os.path.exists(p)]
report(not sockets, f"it has no way to Docker, the runner or secrets {sockets or ''}")
names = [n for n in os.environ if n != "GPG_KEY" and any(w in n.upper() for w in ("SECRET", "PASSWORD", "TOKEN", "KEY"))]
report(not names, f"its settings hold no secrets {names or ''}")

status = dict(line.rstrip("\n").split(":\t", 1) for line in open("/proc/self/status") if ":\t" in line)
report(os.getuid() == 185 and os.geteuid() == 185, "it isn't root")
report(int(status["CapEff"], 16) == 0 and int(status["CapPrm"], 16) == 0, "it has no special rights")
libc = ctypes.CDLL(None, use_errno=True)
report(libc.prctl(39, 0, 0, 0, 0) == 1, "it can't gain rights by starting a program")
report(libc.setuid(0) != 0, "it can't become root")
report(libc.mount(b"none", b"/tmp", b"tmpfs", 0, None) != 0, "it can't mount")
report(libc.sethostname(b"x", 1) != 0, "it can't rename the machine")
others = [p for p in os.listdir("/proc") if p.isdigit() and b"dockerd" in open(f"/proc/{p}/cmdline", "rb").read()]
report(not others, "it doesn't see the machine's programs")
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
        for _ in range(4096):
            f.write(bytes(1 << 20))
    report(False, "it can write 4 GB of temporary files")
except OSError:
    report(True, "temporary files are limited")
finally:
    os.path.exists("/tmp/big") and os.remove("/tmp/big")
sys.exit(failed)
