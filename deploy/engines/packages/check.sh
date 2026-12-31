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
service -c 'import os; os.mkdir("/packages/env/ada")'
service - <packages/ask.py
docker run --rm --network none --read-only --cap-drop ALL --mount "type=volume,src=$volume,dst=/packages,volume-subpath=env/ada,readonly" \
	"$image" bash -euc 'cd /packages/*/; PYTHONPATH=$PWD python3 -c "import cryptography.hazmat.bindings._rust, humanize; print(\"ok    an environment without a network loads humanize\", humanize.__version__, \"and cryptography\", cryptography.__version__)"'

got=$(docker inspect -f '{{.Config.User}} {{.HostConfig.ReadonlyRootfs}} {{.HostConfig.Privileged}} {{.HostConfig.CapDrop}} {{len .Mounts}} {{len .NetworkSettings.Networks}}' "$(docker compose ps -q packages)")
[[ "$got" =~ ^(nonroot|65532(:65532)?)\ true\ false\ \[.*\]\ 2\ 1$ ]] || fail "the service has other rights than it should: $got"
got=$(docker inspect -f '{{.Config.User}} {{.HostConfig.ReadonlyRootfs}} {{.HostConfig.Privileged}} {{len .Mounts}}' "$(docker compose ps -q packages-gateway)")
[[ "$got" =~ ^(nonroot|65532(:65532)?)\ true\ false\ 0$ ]] || fail "the gateway has other rights than it should: $got"
ok "both are locked down"
echo "All good"
