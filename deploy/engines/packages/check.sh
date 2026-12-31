#!/usr/bin/env bash
# Usage: deploy/engines/packages/check.sh
# Starts the package service and its gateway, fetches real packages from PyPI, uses
# them in the image for environments without a network, and tries what must not work.
# Deletes all of it afterwards.
set -euo pipefail
cd "$(dirname "$0")/.."
export COMPOSE_PROJECT_NAME=datawell-packages-check COMPOSE_FILE=compose.yaml:compose.packages.yaml COMPOSE_PROFILES=runner
volume=${COMPOSE_PROJECT_NAME}_packages
image=datawell-spark:${DATAWELL_VERSION:-dev}
finish() {
	status=$?
	[ "$status" = 0 ] || docker compose logs --tail 40 packages packages-gateway || true
	docker compose down --volumes || status=1
	exit "$status"
}
trap finish EXIT
fail() { echo "FAILED $*" >&2; exit 1; }
ok() { echo "ok    $*"; }
service() { docker compose exec -T packages /opt/python/python3 -I "$@"; }

docker compose build -q spark packages
docker compose up -d --no-deps packages-gateway packages
for n in $(seq 30); do service -c 'import os; os.stat("/run/datawell-packages/packages.sock")' 2>/dev/null && break; [ "$n" != 30 ] || fail "the service doesn't start"; sleep 1; done

# The runner's part comes later. Until then, this makes the folder of one environment.
docker compose exec -T -u 0 packages /opt/python/python3 -I -c 'import os; os.mkdir("/packages/env/ada"); os.chmod("/packages/env/ada", 0o777)'
service - <packages/ask.py
docker run --rm --network none --read-only --cap-drop ALL --mount "type=volume,src=$volume,dst=/packages,volume-subpath=env/ada,readonly" \
	"$image" bash -euc 'cd /packages/*/; PYTHONPATH=$PWD python3 -c "import cryptography.hazmat.bindings._rust, humanize; print(\"ok    an environment without a network loads humanize\", humanize.__version__, \"and cryptography\", cryptography.__version__)"'

docker inspect $(docker compose ps -q packages packages-gateway) | python3 -c '
import json, sys
both = {c["Config"]["Labels"]["com.docker.compose.service"]: c for c in json.load(sys.stdin)}
assert set(both) == {"packages", "packages-gateway"}, set(both)
for name, c in both.items():
    h = c["HostConfig"]
    for what, right in {
        "user": c["Config"]["User"].split(":")[0] in ("nonroot", "65532"), "system": h["ReadonlyRootfs"] is True, "privileged": h["Privileged"] is False,
        "rights": h["CapDrop"] == ["ALL"] and not h["CapAdd"], "new rights": h["SecurityOpt"] == ["no-new-privileges:true"], "devices": not h["Devices"],
        "limits": h["Memory"] > 0 and h["PidsLimit"] > 0, "ports": not h["PortBindings"],
        "files": sorted(m["Destination"] for m in c["Mounts"]) == (["/packages", "/run/datawell-packages"] if name == "packages" else []),
        "networks": len(c["NetworkSettings"]["Networks"]) == (1 if name == "packages" else 2),
    }.items():
        assert right, (name, what)
    print("ok    " + name + " is locked down")
'
echo "All good"
