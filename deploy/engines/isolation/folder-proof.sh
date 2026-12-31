#!/usr/bin/env bash
# Usage: folder-proof.sh [runsc]
# Temporary, for K3: can an environment get one folder of a volume, read-only, and
# see what is added later? Goes when the runner does this itself.
set -euo pipefail
image=docker.io/library/spark:4.3.0@sha256:69133d4a49a58b1e2738b24788ee885f6b9b6dd2388ff1b613ad1edde6a9b6d5
v=datawell-folder-proof
trap 'docker rm -f $v-ada >/dev/null 2>&1 || true; docker volume rm $v >/dev/null 2>&1 || true' EXIT
docker volume create $v >/dev/null
owner() { docker run --rm -i --user 0 --network none -v $v:/all --entrypoint bash $image -euc "$1"; }
ok() { echo "ok    $1"; }
fail() { echo "FAILED $1" >&2; exit 1; }
owner 'mkdir -p /all/env/ada /all/env/ben /all/sets/one; echo secret >/all/env/ben/name; echo "V = 1" >/all/sets/one/pack.py'
docker run -d --name $v-ada ${1:+--runtime "$1"} --network none --read-only --cap-drop ALL --security-opt no-new-privileges:true --user 185:185 \
	--mount "type=volume,src=$v,dst=/packages,volume-subpath=env/ada,readonly" --entrypoint sleep $image 300 >/dev/null
ada() { docker exec $v-ada "$@"; }
[ -z "$(ada ls -A /packages)" ] && ok "it starts empty" || fail "it isn't empty"
# As the design says: links in a folder next to it, moved in when complete.
owner 'mkdir /all/env/.new; cp -rl /all/sets/one /all/env/.new/one; mv /all/env/.new/one /all/env/ada/one; rmdir /all/env/.new; [ "$(stat -c %h /all/env/ada/one/pack.py)" = 2 ]'
for n in $(seq 10); do [ "$(ada env PYTHONPATH=/packages/one python3 -c 'import pack; print(pack.V)' 2>/dev/null)" = 1 ] && break; [ "$n" != 10 ] || fail "it doesn't see what was added"; sleep 1; done
ok "it sees what was added while it runs, after $n tries"
! ada touch /packages/x 2>/dev/null && ! ada sh -c 'echo 1 >>/packages/one/pack.py' 2>/dev/null && ok "it can't write" || fail "it can write"
! ada cat /packages/../ben/name /packages/one/../../ben/name 2>/dev/null && ok "it can't see the other's" || fail "it sees the other's"
owner 'rm -r /all/sets/one'
[ "$(ada env PYTHONPATH=/packages/one python3 -B -c 'import pack; print(pack.V)')" = 1 ] && ok "removing the shared copy doesn't disturb it" || fail "its packages went away"
owner 'ln -s /all/env/ben /all/env/ada/link; ln -s ../ben /all/env/ada/link2'
! ada cat /packages/link/name /packages/link2/name 2>/dev/null && ok "links lead nowhere" || fail "a link leads out"
! docker run --rm ${1:+--runtime "$1"} --mount "type=volume,src=$v,dst=/packages,volume-subpath=env/none,readonly" --entrypoint true $image 2>/dev/null && ok "a missing folder stops the start" || fail "it starts without its folder"
