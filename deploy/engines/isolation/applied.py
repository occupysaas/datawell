"""Checks, from the machine's side, what Docker and the kernel applied to an environment.
Reads `docker inspect`. Argument: the runtime that it should have, or nothing."""

import json
import sys

wanted = sys.argv[1] if len(sys.argv) > 1 else ""
c = json.load(sys.stdin)[0]
host, pid = c["HostConfig"], c["State"]["Pid"]
wrong = []


def check(what, got, want):
    if got != want:
        wrong.append(f"{what} is {got!r}, not {want!r}")


for name, want in {"Privileged": False, "ReadonlyRootfs": True, "CapDrop": ["ALL"], "PidMode": "", "UTSMode": "", "UsernsMode": "", "IpcMode": "private"}.items():
    check(name, host[name], want)
for name in ("CapAdd", "Devices", "DeviceRequests", "Binds", "VolumesFrom", "PortBindings"):
    check(name, host.get(name) or None, None)
own = c["Config"]["Labels"]["com.occupysaas.datawell.environment"]
check("mounts", [(m["Type"], m["Destination"], m["RW"]) for m in c["Mounts"]], [("volume", "/packages", False)])
check("the part of the volume", [(m["Target"], m.get("ReadOnly"), m["VolumeOptions"]["Subpath"]) for m in host["Mounts"]], [("/packages", True, "env/" + own)])
check("temporary folders", host["Tmpfs"], {"/tmp": "rw,exec,nosuid,nodev,mode=1777,size=1024m"})
check("the number of networks", len(c["NetworkSettings"]["Networks"]), 1)
check("no-new-privileges", any("no-new-privileges" in o for o in host["SecurityOpt"]), True)
check("another security option", [o for o in host["SecurityOpt"] if "unconfined" in o], [])

# The process itself, because the settings only say what was asked for.
program = open(f"/proc/{pid}/cmdline", "rb").read()
check("the use of gVisor", b"runsc" in program, wanted == "runsc")
check("the runtime", host["Runtime"], wanted or "runc")
group = next(line.split("::", 1)[1].strip() for line in open(f"/proc/{pid}/cgroup") if line.startswith("0::"))
for name, want in {"memory.max": str(3 << 30), "pids.max": "1024", "cpu.max": "200000 100000"}.items():
    try:
        got = open(f"/sys/fs/cgroup{group}/{name}").read().strip()
    except OSError as e:
        got = str(e)
    check(f"{name} of {group}", got, want)

for w in wrong:
    print("FAILED", w)
if not wrong:
    print(f"ok    {c['Name'][1:]} got its limits and nothing extra, and runs in {host['Runtime']}")
sys.exit(bool(wrong))
