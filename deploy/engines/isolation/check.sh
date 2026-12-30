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
finish() {
	status=$?
	[ "$status" = 0 ] || { docker compose ps -a; docker compose logs --tail 60 runner catalog files; docker logs --tail 60 "$(container ada)"; } || true
	[ -z "${listener:-}" ] || kill "$listener" || true
	[ -z "${folder:-}" ] || rm -r "$folder" || true
	# Even if the runner doesn't answer any more. The networks still have the catalog in
	# them until Compose has stopped it.
	docker compose stop runner || true
	{ docker ps -aq "${ours[@]}" | xargs -r docker rm -f; } || status=1
	docker compose down --volumes --remove-orphans || status=1
	{ docker network ls -q "${ours[@]}" | xargs -r docker network rm; } || status=1
	exit "$status"
}
ours=(--filter "label=com.occupysaas.datawell.install=$COMPOSE_PROJECT_NAME" --filter "label=com.occupysaas.datawell.environment")
container() { docker ps -aq "${ours[0]}" "${ours[1]}" --filter "label=com.occupysaas.datawell.environment=$1"; }
fail() { echo "FAILED $*" >&2; exit 1; }
expect() { # expect <start of the answer> <arguments for ask>...
	local want=$1 got; shift
	got=$(ask "$@") || fail "$* ended with: $got"
	[[ "$got" == "$want"* ]] || fail "$* gave: $got"
	echo "ok    $* gives $want"
}
applied() { docker inspect "$(container "$1")" | python3 isolation/applied.py "$DATAWELL_RUNNER_RUNTIME"; }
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
for who in ada ben; do
	expect "200 {'id': '$who', 'size': 'small', 'state': 'running'}" wait $who
	applied $who
done
ask spark ada
ask spark ben

echo "Trying to get out"
# Something on this machine that listens on every address, as SSH does.
folder=$(mktemp -d)
echo "this machine $$" >"$folder/marker"
python3 -u -m http.server 0 --bind 0.0.0.0 --directory "$folder" >"$folder/log" 2>&1 &
listener=$!
for _ in $(seq 40); do port=$(sed -n 's/.* port \([0-9]*\) .*/\1/p' "$folder/log"); [ -z "$port" ] || break; sleep 0.25; done
bridge=$(docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}')
marker=$(docker run --rm --entrypoint python datawell-engines-check:dev -c "import socket, urllib.request as u; socket.create_connection(('1.1.1.1', 443), 9); print(u.urlopen('http://$bridge:$port/marker', timeout=9).read().decode())") || true
[ "$marker" = "this machine $$" ] || fail "an ordinary container doesn't reach the machine and the internet either, so this would prove nothing"
answers() { # adds a target, which has to answer this machine
	python3 -c "import socket; socket.create_connection(('$2', $3), 5)" || fail "$1 doesn't answer at $2:$3, so this would prove nothing"
	targets+=("$1=$2=$3")
}
addresses() { docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}' "$1"; }
targets=()
for host in "$bridge" $(hostname -I); do [[ $host == *:* ]] || answers the-machine "$host" "$port"; done
for a in $(addresses "$(docker compose ps -q db)"); do answers the-catalogs-database "$a" 5432; done
for a in $(addresses "$(docker compose ps -q storage)"); do answers the-storage "$a" 9000; done
for pair in "ada ben" "ben ada"; do
	read -r inside other <<<"$pair"
	also=()
	# Where the machine would be in each of their networks.
	for who in ada ben; do for a in $(addresses "$(container $who)"); do also+=("the-machine=${a%.*}.$((${a##*.} - 3))=$port"); done; done
	for a in $(addresses "$(container "$other")"); do also+=("the-other=$a=15002"); done
	docker exec -i "$(container "$inside")" python3 - ${DATAWELL_RUNNER_RUNTIME:+gvisor} "${targets[@]}" "${also[@]}" <isolation/escape.py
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
	# Only the greedy program is refused or ended (137). In gVisor, the whole
	# environment can end instead.
	code=0
	said=$(docker exec -i "$(container ada)" python3 - $what <isolation/greedy.py 2>&1) || code=$?
	ended() { for _ in $(seq 40); do [ "$(docker inspect -f '{{.State.Running}}' "$(container ada)")" = false ] && return; sleep 0.5; done; return 1; }
	[[ "$said" == started* && "$said" != *"got it all"* ]] || fail "$what: $said"
	if [[ "$said" != *"was refused"* && "$code" != 137 ]]; then
		[ -n "$DATAWELL_RUNNER_RUNTIME" ] && ended || fail "$what, exit status $code: $said"
	fi
	echo "ok    $what are limited, exit status $code: $(tr '\n' ' ' <<<"${said:0:120}")"
	ask spark ben
	# Docker can need a moment to notice that an environment ended, so start afresh
	# either way.
	echo "ada is now: $(ask GET /environments/ada)"
	expect 200 DELETE /environments/ada
	expect 200 PUT /environments/ada '{"size":"small"}'
	expect "200 {'id': 'ada', 'size': 'small', 'state': 'running'}" wait ada
	applied ada
	ask spark ada
done

echo "Nothing is left"
expect 200 DELETE /environments/ada
expect 200 DELETE /environments/ben
expect 404 GET /environments/ada
left=$(docker ps -aq "${ours[@]}" && docker network ls -q "${ours[@]}")
[ -z "$left" ] || fail "something is left: $left"
echo "All good"
