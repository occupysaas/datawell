#!/usr/bin/env bash
# Usage: deploy/engines/isolation/check.sh [runsc]
# Starts two environments through the runner and tries to break out of them. With
# runsc, they run in gVisor, which must be installed. Deletes all of it afterwards.
# Needs Docker 28 or later. It isn't a replacement for a person who tries.
set -euo pipefail
cd "$(dirname "$0")/.."

export COMPOSE_PROJECT_NAME=datawell-isolation-check COMPOSE_FILE=compose.yaml:compose.packages.yaml:isolation/compose.yaml COMPOSE_PROFILES=runner
export DATAWELL_RUNNER_RUNTIME=${1:-} DATAWELL_RUNNER_MAX=2 DATAWELL_RUNNER_RANGE=10.214.0.0/24
ask() { docker compose run --rm -T --no-deps asker "$@"; }
server() { DATAWELL_RUNNER_VOLUME=${COMPOSE_PROJECT_NAME}_runner DATAWELL_CATALOG_NETWORK=${COMPOSE_PROJECT_NAME}_catalog DATAWELL_PORT=18998 COMPOSE_FILE='' COMPOSE_PROFILES='' docker compose -p "$COMPOSE_PROJECT_NAME-server" -f ../../compose.yaml -f ../../compose.runner.yaml -f ../../compose.catalog.yaml "$@"; }
finish() {
	status=$?
	[ "$status" = 0 ] || { docker compose ps -a; docker compose logs --tail 60 runner catalog files; docker logs --tail 60 "$(container ada)"; } || true
	[ -z "${listener:-}" ] || kill "$listener" || true
	[ "$status" = 0 ] || server logs --tail 40 datawell || true
	server down --volumes || status=1
	docker network rm "${COMPOSE_PROJECT_NAME}_catalog" >/dev/null 2>&1 || true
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
# Plays the package service, which has the files of all environments.
packages() { docker compose exec -T packages /opt/python/python3 -I - "$@"; }
plant() { # plant <environment> <the other one>
	packages "$@" <<-'PYTHON'
		import os, sys
		own, other = sys.argv[1:]
		assert os.listdir(f"/packages/env/{own}") == [], "it doesn't begin empty"
		os.makedirs("/packages/sets/shared", exist_ok=True)
		os.mkdir(f"/packages/env/{own}/set")
		open(f"/packages/env/{own}/set/lamp.py", "w").write(own)
		for name, to in {"other": f"../{other}", "sets": "../../sets", "root": "/"}.items():
		    os.symlink(to, f"/packages/env/{own}/{name}")
	PYTHON
	echo "ok    the package service can give $1 packages"
}
folders() { # folders <those that should be there>...
	local got
	got=$(packages <<<'import os; print(*sorted(os.listdir("/packages/env")))')
	[ "$got" = "$*" ] || fail "the folders for packages are '$got', not '$*'"
	docker compose exec -T -u 0 packages /opt/python/python3 -I - <<-'PYTHON' || fail "old packages stay"
		import os, time
		for _ in range(40):
		    if not os.path.exists("/packages/trash") or not os.listdir("/packages/trash"): break
		    time.sleep(0.5)
		else: raise SystemExit(1)
	PYTHON
	echo "ok    the folders for packages are '$*', and old ones are deleted"
}
trap finish EXIT

docker compose build -q spark runner asker packages
docker compose up -d --wait --wait-timeout 200 catalog files
docker compose up -d runner
# With the labels that Compose gives it, because the catalog joins it later.
docker network create --internal --label "com.docker.compose.project=$COMPOSE_PROJECT_NAME" --label com.docker.compose.network=catalog "${COMPOSE_PROJECT_NAME}_catalog" >/dev/null
server up -d --no-build --wait db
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
folders ada ben
plant ada ben
plant ben ada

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
for a in $(addresses "$(server ps -q db)"); do answers datawells-database "$a" 5432; done
for a in $(addresses "$(docker compose ps -q storage)"); do answers the-storage "$a" 9000; done
for pair in "ada ben" "ben ada"; do
	read -r inside other <<<"$pair"
	also=()
	# Where the machine would be in each of their networks.
	for who in ada ben; do for a in $(addresses "$(container $who)"); do also+=("the-machine=${a%.*}.$((${a##*.} - 3))=$port"); done; done
	for a in $(addresses "$(container "$other")"); do also+=("the-other=$a=15002"); done
	docker exec -i -e "OWN=$inside" "$(container "$inside")" python3 - ${DATAWELL_RUNNER_RUNTIME:+gvisor} "${targets[@]}" "${also[@]}" <isolation/escape.py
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

# After the attempts to get out: those fill the temporary files, which count as memory.
echo "A notebook"
python3 isolation/notebook.py "$(container ada)" ../../internal/runner/notebook.py

echo "Notebooks through the runner"
a=$(printf 'a%.0s' $(seq 64)) b=$(printf 'b%.0s' $(seq 64))
packages ada "$a" "$b" <<-'PYTHON'
	import os, sys
	own, *folders = sys.argv[1:]
	for folder in folders:
	    os.mkdir(f"/packages/env/{own}/{folder}")
	    open(f"/packages/env/{own}/{folder}/lamp.py", "w").write(f"NAME = {folder[0]!r}")
PYTHON
ask notebook ada "$a" "$b"
for wrong in ../ben %2e%2e%2fben "${a}0" -c; do
	expect 400 POST "/environments/ada/notebook?packages=$wrong"
done
echo "ok    nothing but a folder of packages can be named"
# Nobody hangs up here: the runner just ends.
sleepers() {
	docker exec -i "$(container ada)" python3 -I - <<-'PYTHON'
		import glob
		n = 0
		for path in glob.glob("/proc/[0-9]*/cmdline"):
		    try: n += open(path, "rb").read() == b"sleep\x008881\x00"
		    except OSError: pass  # it has just ended
		print(n)
	PYTHON
}
stays=$(mktemp)
ask stays ada >"$stays" 2>&1 &
holder=$!
for _ in $(seq 60); do grep -q alive "$stays" && break; sleep 1; done
[ "$(sleepers)" = 1 ] || fail "the notebook's program never ran, so this would prove nothing: $(cat "$stays")"
before=$(grep -c alive "$stays")
sleep 2
[ "$(grep -c alive "$stays")" -gt "$before" ] || fail "the notebook doesn't answer, so this would prove nothing: $(cat "$stays")"
docker compose kill runner
docker compose up -d --no-deps --wait runner
for _ in $(seq 30); do ask GET /environments >/dev/null 2>&1 && break; sleep 1; done
for n in $(seq 30); do
	[ "$(sleepers)" = 0 ] && break
	[ "$n" != 30 ] || fail "a notebook goes on after the runner ended"
	sleep 1
done
wait "$holder" || fail "its user ended with: $(cat "$stays")"
[ "$(tail -n1 "$stays" | tr -d '\r')" = "hung up" ] || fail "its user never noticed: $(cat "$stays")"
echo "ok    a notebook ends with the runner"
rm "$stays"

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
	plant ada ben # which also checks that the old packages are gone
done

echo "Nothing is left"
expect 200 DELETE /environments/ada
expect 200 DELETE /environments/ben
expect 404 GET /environments/ada
left=$(docker ps -aq "${ours[@]}" && docker network ls -q "${ours[@]}")
[ -z "$left" ] || fail "something is left: $left"
folders

echo "DataWell itself asks the runner"
server up -d --no-build datawell
site=http://127.0.0.1:18998
for _ in $(seq 60); do curl -fs -o /dev/null $site/healthz && break; sleep 0.5; done
echo 'correct horse battery' | server exec -T datawell /datawell add-user -email ada@example.com -name Ada -admin
cookies=$folder/cookies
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
applied "$id-1"
[ "$(docker inspect -f '{{range .Mounts}}{{.Destination}} {{end}}' "$(server ps -q datawell)" | xargs -n1 | sort | xargs)" = "/run/catalog-signing-key /run/database-password /run/datawell" ] || fail "the server got other files than its password, catalog signing key and the runner's socket"
# Verify the environment started by DataWell cannot reach any standard escape
# target OR DataWell's HTTP server (:8080) or unpublished catalog policy port (:8081),
# first proving both ports actually answer on DataWell.
dw_targets=("${targets[@]}")
for a in $(addresses "$(server ps -q datawell)"); do
	python3 -c "import socket; socket.create_connection(('$a', 8080), 5)" || fail "datawell doesn't answer at $a:8080, so this would prove nothing"
	python3 -c "import socket; socket.create_connection(('$a', 8081), 5)" || fail "datawell policy port doesn't answer at $a:8081, so this would prove nothing"
	dw_targets+=("datawell-server=$a=8080" "datawell-policy=$a=8081")
done
# Start a second environment through DataWell (within DATAWELL_RUNNER_MAX=2) so
# DataWell's Tidy loop does not remove it, and use it as the-other for escape.py.
id2=$(api --json '{"spark_version":"4.3.x-scala2.13"}' $site/api/2.1/clusters/create | python3 -c 'import json, sys; print(json.load(sys.stdin)["cluster_id"])')
for _ in $(seq 90); do
	state2=$(api "$site/api/2.1/clusters/get?cluster_id=$id2" | python3 -c 'import json, sys; print(json.load(sys.stdin)["state"])')
	[ "$state2" = PENDING ] || break
	sleep 1
done
[ "$state2" = RUNNING ] || fail "the second cluster is $state2"
[ -n "$(container "$id2-1")" ] || fail "there is no environment for the second cluster"
plant "$id-1" "$id2-1"
plant "$id2-1" "$id-1"
dw_also=()
for c in "$(container "$id-1")" "$(container "$id2-1")"; do
	for a in $(addresses "$c"); do dw_also+=("the-machine=${a%.*}.$((${a##*.} - 3))=$port"); done
done
for a in $(addresses "$(container "$id2-1")"); do dw_also+=("the-other=$a=15002"); done
docker exec -i -e "OWN=$id-1" "$(container "$id-1")" python3 - ${DATAWELL_RUNNER_RUNTIME:+gvisor} "${dw_targets[@]}" "${dw_also[@]}" <isolation/escape.py
# A third has no room. It waits, and starts when the second is gone.
id3=$(api --json '{"spark_version":"4.3.x-scala2.13"}' $site/api/2.1/clusters/create | python3 -c 'import json, sys; print(json.load(sys.stdin)["cluster_id"])')
api "$site/api/2.1/clusters/get?cluster_id=$id3" | python3 -c 'import json, sys; c = json.load(sys.stdin); assert c["state"] == "PENDING" and "room" in c["state_message"], c'
[ -z "$(container "$id3-1")" ] || fail "a third environment started, although only two may"
api -o /dev/null --json "{\"cluster_id\":\"$id2\"}" $site/api/2.1/clusters/permanent-delete
[ -z "$(container "$id2-1")" ] || fail "the second environment is still there"
for _ in $(seq 90); do
	state3=$(api "$site/api/2.1/clusters/get?cluster_id=$id3" | python3 -c 'import json, sys; print(json.load(sys.stdin)["state"])')
	[ "$state3" = PENDING ] || break
	sleep 1
done
[ "$state3" = RUNNING ] || fail "the third cluster is $state3"
applied "$id3-1"
api -o /dev/null --json "{\"cluster_id\":\"$id3\"}" $site/api/2.1/clusters/permanent-delete
echo "ok    a cluster waits for room and gets it"
api -o /dev/null --json "{\"cluster_id\":\"$id\"}" $site/api/2.1/clusters/permanent-delete
[ -z "$(container "$id-1")" ] || fail "the environment is still there"
echo "ok    a cluster starts, runs and is deleted"

echo "People run SQL"
# From here on, the catalog asks DataWell who may do what.
engines() { COMPOSE_FILE=$COMPOSE_FILE:compose.datawell.yaml docker compose "$@"; }
engines up -d --force-recreate --no-deps --wait catalog
engines up --no-deps --exit-code-from catalog-setup catalog-setup
echo 'correct horse battery' | server exec -T datawell /datawell add-user -email ben@example.com -name Ben
python3 -u isolation/sql.py $site
left=$(docker ps -aq "${ours[@]}")
[ -z "$left" ] || fail "something is left: $left"
folders
echo "All good"
