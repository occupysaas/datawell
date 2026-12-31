#!/usr/bin/env bash
# Usage: ./preview.sh [start | stop | delete [--yes]]
# Starts everything that DataWell's preview needs on this computer: DataWell, the catalog,
# the storage and the runner that starts Spark. `stop` keeps the data, `delete` doesn't.
# It needs Docker 28 or later and about 8 GB of free memory.
#
# NOT READY FOR PRODUCTION. Use it only with made-up data and people you trust.
set -euo pipefail
cd "$(dirname "$0")"
unset COMPOSE_PROJECT_NAME COMPOSE_FILE COMPOSE_PROFILES
# Names of its own, so that it never touches another DataWell on this computer.
name=datawell-preview
# Images too.
export DATAWELL_VERSION=preview
export DATAWELL_CATALOG_NETWORK=$name-engines_catalog DATAWELL_RUNNER_VOLUME=$name-engines_runner DATAWELL_PACKAGES_VOLUME=$name-engines_packages-socket
export DATAWELL_RUNNER_RANGE=${DATAWELL_RUNNER_RANGE:-10.212.0.0/16}
ours=(--filter "label=com.occupysaas.datawell.install=$name-engines" --filter label=com.occupysaas.datawell.environment)

engines() { docker compose -p "$name-engines" --project-directory deploy/engines -f deploy/engines/compose.yaml -f deploy/engines/compose.datawell.yaml -f deploy/engines/compose.packages.yaml --profile runner "$@"; }
server() { docker compose -p "$name" -f compose.yaml -f compose.catalog.yaml -f compose.runner.yaml -f compose.packages.yaml "$@"; }
fail() { echo "$*" >&2; exit 1; }
warning() {
	cat <<'TEXT'

  PREVIEW: NOT READY FOR PRODUCTION
  Use it only with made-up data and people you trust. It hasn't had a full security
  review, and nobody has properly tested yet whether code can break out of its sandbox.
  Things may break or change, and you may not be able to keep your data when you upgrade.

TEXT
}
# The environments that the runner started. Compose doesn't know them.
environments() {
	engines stop runner
	docker ps -aq "${ours[@]}" | xargs -r docker rm -f >/dev/null
}
networks() {
	docker network ls -q "${ours[@]}" | xargs -r docker network rm >/dev/null
}

command -v curl >/dev/null || fail "Install curl first."
command -v docker >/dev/null || fail "Install Docker first: https://docs.docker.com/engine/install/"
version=$(docker version -f '{{.Server.Version}}' 2>/dev/null) || fail "Docker isn't running, or you may not use it."
if docker --version | grep -qi podman || [ "${version%%.*}" -lt 28 ]; then fail "This needs Docker 28 or later. Podman doesn't work."; fi

case ${1:-start} in
start) ;;
stop)
	environments
	server down
	engines down
	networks
	echo "Stopped. ./preview.sh starts it again, with your data."
	exit
	;;
delete)
	if [ "${2:-}" != --yes ]; then
		read -rp "This deletes the DataWell preview on this computer, with all its accounts, notebooks and tables. Type delete to go on: " answer || true
		[ "${answer:-}" = delete ] || fail "Nothing was deleted."
	fi
	environments
	server down --volumes
	engines down --volumes
	networks
	echo "Deleted."
	exit
	;;
*) fail "Usage: ./preview.sh [start | stop | delete [--yes]]" ;;
esac

warning
[ "$(docker info -f '{{.MemTotal}}')" -gt 7000000000 ] || echo "Docker has less than 8 GB of memory, so queries may not start." >&2
echo "Building. The first time, this takes 5 to 15 minutes."
engines build -q spark runner packages
server build -q datawell
echo "Starting the catalog and the storage"
engines up -d --quiet-pull --wait catalog
# Without what it depends on: the catalog is only set up once DataWell runs.
# The program that fetches packages comes first, because its volume takes its owner.
engines up -d --no-deps packages-gateway packages
engines up -d --no-deps runner
echo "Starting DataWell"
server up -d --quiet-pull
site=http://$(server port datawell 8080)
for _ in $(seq 60); do curl -fsS "$site/healthz" >/dev/null 2>&1 && break; sleep 1; done
curl -fsS "$site/healthz" >/dev/null || fail "DataWell doesn't answer at $site. See: docker compose -p $name logs datawell"
engines up --no-deps --exit-code-from catalog-setup catalog-setup

admin=$(server exec -T db psql -U datawell -Atc "SELECT email FROM users WHERE administrator AND active AND NOT removed AND email IS NOT NULL ORDER BY user_id LIMIT 1" </dev/null)
if [ -z "$admin" ]; then
	echo
	echo "Make your account. You can do anything with it."
	read -rp "Email address: " admin
	read -rp "Your name: " person
	if [ -t 0 ]; then
		server exec datawell /datawell add-user -email "$admin" -name "$person" -admin
	else
		server exec -T datawell /datawell add-user -email "$admin" -name "$person" -admin
	fi
fi
server exec -T datawell /datawell add-sample-data -email "$admin" </dev/null || echo "The sample data could not be added. The rest works." >&2
warning
echo "Open $site and sign in as $admin."
