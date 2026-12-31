#!/usr/bin/env bash
# Usage: scripts/check-preview.sh
# Tries preview.sh from start to finish, as someone new would, then deletes all of it.
# It uses the names of a real preview, so it refuses to run where there is one.
set -euo pipefail
cd "$(dirname "$0")/.."
export DATAWELL_PORT=${DATAWELL_PORT:-18621}
site=http://127.0.0.1:$DATAWELL_PORT
password='correct horse battery'
# left <docker command> prints what there is of a preview. If Docker fails, that isn't nothing.
left() {
	{
		docker "$@" -q --filter label=com.docker.compose.project=datawell-preview &&
			docker "$@" -q --filter label=com.docker.compose.project=datawell-preview-engines &&
			docker "$@" -q --filter label=com.occupysaas.datawell.install=datawell-preview-engines
	} || echo "docker $* failed"
}
[ -z "$(left ps -a; left volume ls)" ] || { echo "There is a preview here already, or Docker doesn't answer. This would delete it." >&2; exit 1; }
work=$(mktemp -d)
finish() {
	status=$?
	if [ "$status" != 0 ]; then
		docker ps -a || true
		for c in $(left ps -a | sort -u); do docker inspect -f '== {{.Name}}' "$c"; docker logs --tail 30 "$c"; done 2>&1 || true
		./preview.sh delete --yes </dev/null || true
	fi
	rm -rf "$work"
	exit "$status"
}
trap finish EXIT

sign_in() { # sign_in <name>
	printf '{"email":"%s@example.com","password":"%s"}' "$1" "$password" |
		curl -sS --fail -o /dev/null -c "$work/$1" -H 'Content-Type: application/json' --data @- "$site/datawell/1/session"
}
query() { # query <name> <statement> prints the rows
	local warehouse answer
	warehouse=$(curl -sS --fail -b "$work/$1" "$site/api/2.0/sql/warehouses" | jq -r '.warehouses[0].id')
	answer=$(jq -n --arg s "$2" --arg w "$warehouse" '{statement: $s, warehouse_id: $w, wait_timeout: "30s"}' |
		curl -sS --fail -b "$work/$1" -H 'Content-Type: application/json' --data @- "$site/api/2.0/sql/statements")
	for _ in $(seq 180); do
		case $(jq -r .status.state <<<"$answer") in PENDING | RUNNING) ;; *) break ;; esac
		sleep 1
		answer=$(curl -sS --fail -b "$work/$1" "$site/api/2.0/sql/statements/$(jq -r .statement_id <<<"$answer")")
	done
	[ "$(jq -r .status.state <<<"$answer")" = SUCCEEDED ] || { echo "$1, $2: $answer" >&2; return 1; }
	jq -c .result.data_array <<<"$answer"
}
same() { [ "$2" = "$3" ] || { echo "FAILED $1: $2 instead of $3" >&2; exit 1; }; echo "ok    $1"; }

echo "Starting"
printf '%s\n' ada@example.com 'Ada Bello' "$password" | ./preview.sh | tee "$work/said"
grep -q 'NOT READY FOR PRODUCTION' "$work/said"
grep -qF "Open $site and sign in as ada@example.com." "$work/said"
sign_in ada
same "the sample tables are filled" "$(query ada 'SELECT (SELECT count(*) FROM main.bike_shop.products), (SELECT count(*) FROM main.bike_shop.customers), (SELECT count(*) FROM main.bike_shop.orders)')" '[["12","200","5000"]]'

echo "The query in README.md, as someone who isn't an administrator"
printf '%s\n' "$password" | docker compose -p datawell-preview exec -T datawell /datawell add-user -email ben@example.com -name Ben
sign_in ben
readme=$(awk '/^```sql$/ {on = 1; next} /^```$/ {on = 0} on' README.md)
same "it gives a row for each category" "$(query ben "$readme" | jq length)" 3
if query ben 'DELETE FROM main.bike_shop.orders' 2>"$work/refused"; then echo "FAILED Ben can delete the orders" >&2; exit 1; fi
same "it fails in Spark, not on the way" "$(grep -c '"state": *"FAILED"' "$work/refused")" 1
same "nothing is gone" "$(query ada 'SELECT count(*) FROM main.bike_shop.orders')" '[["5000"]]'
query ada 'CREATE TABLE main.bike_shop.mine (id INT)' >/dev/null
query ada 'INSERT INTO main.bike_shop.mine VALUES (7)' >/dev/null
echo "ok    a table can be made without saying its format"
if query ben 'SELECT * FROM main.bike_shop.mine' 2>"$work/refused"; then echo "FAILED Ben can read a table that nobody shared" >&2; exit 1; fi
same "a new table beside the samples isn't shared" "$(grep -c '"state": *"FAILED"' "$work/refused")" 1

echo "Packages come from PyPI, and only into the environment of the one who asked"
api() { # api <name> <path> [body]
	curl -sS --fail -b "$work/$1" ${3:+-H 'Content-Type: application/json' --data "$3"} "$site/api/$2"
}
id=$(api ada 2.1/clusters/create '{"spark_version":"4.3.x-scala2.13"}' | jq -r .cluster_id)
api ada 2.0/libraries/install "{\"cluster_id\":\"$id\",\"libraries\":[{\"pypi\":{\"package\":\"humanize==4.12.3\"}}]}" >/dev/null
for _ in $(seq 180); do
	said=$(api ada "2.0/libraries/cluster-status?cluster_id=$id" | jq -c '.library_statuses[0] | [.status, .messages]')
	case $said in *PENDING* | *RESOLVING* | *INSTALLING*) sleep 1 ;; *) break ;; esac
done
[[ "$said" == *'"INSTALLED"'* ]] || { echo "FAILED the package is $said" >&2; exit 1; }
folder=$(docker compose -p datawell-preview exec -T db psql -U datawell -Atc "SELECT library_folder FROM clusters WHERE cluster_id = '$id'" </dev/null)
environment=$(docker ps -q --filter label=com.occupysaas.datawell.install=datawell-preview-engines --filter "label=com.occupysaas.datawell.environment=$id-1")
[ -n "$environment" ] || { echo "FAILED the cluster has no environment" >&2; exit 1; }
load=(/opt/python/python3 -c 'import sys; sys.path.insert(0, sys.argv[1]); import humanize; print(humanize.intcomma(5000))' "/packages/$folder")
same "the environment has it, and it works" "$(docker exec "$environment" "${load[@]}")" "5,000"
for other in $(docker ps -q --filter label=com.occupysaas.datawell.install=datawell-preview-engines --filter label=com.occupysaas.datawell.environment); do
	[ "$other" = "$environment" ] && continue
	if docker exec "$other" "${load[@]}" >/dev/null 2>&1; then echo "FAILED another environment has it too" >&2; exit 1; fi
done
echo "ok    no other environment has it"
api ada 2.1/clusters/permanent-delete "{\"cluster_id\":\"$id\"}" >/dev/null

echo "Stopping keeps the data"
./preview.sh stop </dev/null
same "nothing runs" "$(left ps)" ""
./preview.sh </dev/null | tee "$work/said"
grep -q 'The sample data is there already' "$work/said"
sign_in ada
same "the tables are still there" "$(query ada 'SELECT id FROM main.bike_shop.mine')" '[["7"]]'

echo "The sample data can be added again, as a failed setup says"
query ada 'DROP SCHEMA main.bike_shop CASCADE' >/dev/null
docker compose -p datawell-preview exec -T datawell /datawell add-sample-data -email ada@example.com </dev/null | grep '^Done'
same "it is all there" "$(query ben 'SELECT count(*) FROM main.bike_shop.orders')" '[["5000"]]'

echo "Deleting leaves nothing"
if ./preview.sh delete </dev/null; then echo "FAILED it deletes without being sure" >&2; exit 1; fi
./preview.sh delete --yes </dev/null
same "no containers" "$(left ps -a)" ""
same "no volumes" "$(left volume ls)" ""
same "no networks" "$(left network ls)" ""
echo "All good"
