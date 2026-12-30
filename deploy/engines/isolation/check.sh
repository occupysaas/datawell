#!/usr/bin/env bash
# Usage: deploy/engines/isolation/check.sh [runsc]
# Starts two environments through the runner and tries to break out of them. With
# runsc, they run in gVisor, which must be installed. Deletes all of it afterwards.
# Needs Docker 28 or later. It isn't a replacement for a person who tries.
set -euo pipefail
cd "$(dirname "$0")/.."

export COMPOSE_PROJECT_NAME=datawell-isolation-check COMPOSE_FILE=compose.yaml:isolation/compose.yaml COMPOSE_PROFILES=runner
export DATAWELL_RUNNER_RUNTIME=${1:-} DATAWELL_RUNNER_MAX=2 DATAWELL_RUNNER_RANGE=10.214.0.0/24
ask() { docker compose run --rm -T --no-deps asker "$@"; }
server() { DATAWELL_RUNNER_VOLUME=${COMPOSE_PROJECT_NAME}_runner DATAWELL_PORT=18998 COMPOSE_FILE='' COMPOSE_PROFILES='' docker compose -p "$COMPOSE_PROJECT_NAME-server" -f ../../compose.yaml -f ../../compose.runner.yaml "$@"; }
finish() {
	status=$?
	[ "$status" = 0 ] || { docker compose ps -a; docker compose logs --tail 60 runner catalog files; docker logs --tail 60 "$(container ada)"; } || true
	[ -z "${listener:-}" ] || kill "$listener" || true
	for id in ada ben; do ask DELETE "/environments/$id" || true; done
	[ "$status" = 0 ] || server logs --tail 40 datawell || true
	server down --volumes || status=1
	[ -z "${id:-}" ] || ask DELETE "/environments/$id" >/dev/null || true
	docker compose down --volumes --remove-orphans || status=1
	exit "$status"
}
container() { docker ps -aq --filter "label=com.occupysaas.datawell.install=$COMPOSE_PROJECT_NAME" --filter "label=com.occupysaas.datawell.environment=$1"; }
fail() { echo "FAILED $*" >&2; exit 1; }
expect() { # expect <start of the answer> <arguments for ask>...
	local want=$1 got; shift
	got=$(ask "$@") || true
	[[ "$got" == "$want"* ]] || fail "$* gave: $got"
	echo "ok    $* gives $want"
}
trap finish EXIT

docker compose build -q spark runner asker
docker compose up -d --wait --wait-timeout 200 catalog files
docker compose up -d runner
for _ in $(seq 60); do ask GET /environments >/dev/null 2>&1 && break; sleep 1; done

echo "Starting"
expect '200 []' GET /environments
expect 400 PUT /environments/ada '{"size":"small","image":"alpine"}'
expect 200 PUT /environments/ada '{"size":"small"}'
expect 200 PUT /environments/ben '{"size":"small"}'
expect 409 PUT /environments/cleo '{"size":"small"}'
expect "200 {'id': 'ada'" wait ada
expect "200 {'id': 'ben'" wait ben
ask spark ada
ask spark ben
if [ -n "$DATAWELL_RUNNER_RUNTIME" ]; then
	[ "$(docker inspect -f '{{.HostConfig.Runtime}}' "$(container ada)")" = "$DATAWELL_RUNNER_RUNTIME" ] || fail "another runtime"
fi

echo "Trying to get out"
# Something on this machine that listens on every address, as SSH does.
python3 -m http.server 18999 --bind 0.0.0.0 --directory "$(mktemp -d)" >/dev/null 2>&1 &
listener=$!
bridge=$(docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}')
for _ in $(seq 20); do curl -fs -o /dev/null http://127.0.0.1:18999/ && break; sleep 0.5; done
docker run --rm --entrypoint python datawell-engines-check:dev -c "import socket; socket.create_connection(('$bridge', 18999), 5)" ||
	fail "an ordinary container doesn't reach the machine either, so this would prove nothing"
addresses() { docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}' "$1"; }
targets=()
for host in $(hostname -I) 10.214.0.1 10.214.0.17; do [[ $host == *:* ]] || targets+=("the-machine=$host=18999"); done
for a in $(addresses "$(docker compose ps -q db)"); do targets+=("the-database=$a=5432"); done
for a in $(addresses "$(docker compose ps -q storage)"); do targets+=("the-storage=$a=9000"); done
for pair in "ada ben" "ben ada"; do
	read -r inside other <<<"$pair"
	docker exec -i "$(container "$inside")" python3 - ${DATAWELL_RUNNER_RUNTIME:+gvisor} "${targets[@]}" "$other=$(addresses "$(container "$other")" | tr -d ' ')=15002" <isolation/escape.py
done

echo "The catalog is replaced"
docker compose up -d --force-recreate --no-deps --wait catalog
for n in $(seq 30); do
	docker exec "$(container ada)" python3 -c 'import socket; socket.create_connection(("catalog", 8080), 3)' 2>/dev/null && break
	[ "$n" != 30 ] || fail "ada doesn't reach the new catalog"
	sleep 1
done
echo "ok    ada reaches the new catalog"

echo "The runner restarts"
docker compose restart runner
for _ in $(seq 30); do ask GET /environments >/dev/null 2>&1 && break; sleep 1; done
expect "200 {'id': 'ada', 'size': 'small', 'state': 'running'}" wait ada

echo "Ada takes all they can get"
for what in programs memory; do
	# In gVisor, reaching a limit can end the whole environment. Otherwise only the
	# greedy program is refused or ended.
	code=0
	said=$(docker exec -i "$(container ada)" python3 - $what <isolation/greedy.py 2>&1) || code=$?
	if [[ "$said" == *"got it all"* ]] || { [ "$code" = 0 ] && [[ "$said" != *"was refused"* ]]; }; then fail "$what: $said"; fi
	echo "ok    $what are limited, exit status $code: ${said:0:120}"
	ask spark ben
	# Docker can need a moment to notice that an environment ended, so start afresh
	# either way.
	echo "ada is now: $(ask GET /environments/ada)"
	expect 200 DELETE /environments/ada
	expect 200 PUT /environments/ada '{"size":"small"}'
	expect "200 {'id': 'ada', 'size': 'small', 'state': 'running'}" wait ada
	ask spark ada
done

echo "Nothing is left"
expect 200 DELETE /environments/ada
expect 200 DELETE /environments/ben
expect 404 GET /environments/ada
[ -z "$(container ada)$(docker network ls -q --filter "label=com.occupysaas.datawell.environment")" ] || fail "something is left"

echo "DataWell itself asks the runner"
server up -d --no-build --wait db
server up -d --no-build datawell
site=http://127.0.0.1:18998
for _ in $(seq 60); do curl -fs -o /dev/null $site/healthz && break; sleep 0.5; done
echo 'correct horse battery' | server exec -T datawell /datawell add-user -email ada@example.com -name Ada -admin
cookies=$(mktemp)
curl -fsS -c "$cookies" -o /dev/null --json '{"email":"ada@example.com","password":"correct horse battery"}' $site/datawell/1/session
api() { curl -sS -b "$cookies" "$@"; }
id=$(api --json '{"spark_version":"4.3.x-scala2.13"}' $site/api/2.1/clusters/create | python3 -c 'import json, sys; print(json.load(sys.stdin)["cluster_id"])')
for _ in $(seq 90); do
	state=$(api "$site/api/2.1/clusters/get?cluster_id=$id" | python3 -c 'import json, sys; print(json.load(sys.stdin)["state"])')
	[ "$state" = PENDING ] || break
	sleep 1
done
[ "$state" = RUNNING ] || fail "the cluster is $state"
[ -n "$(container "$id-1")" ] || fail "there is no environment for the cluster"
api -o /dev/null --json "{\"cluster_id\":\"$id\"}" $site/api/2.1/clusters/permanent-delete
[ -z "$(container "$id-1")" ] || fail "the environment is still there"
echo "ok    a cluster starts, runs and is deleted"
echo "All good"
