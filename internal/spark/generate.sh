#!/usr/bin/env bash
# Makes the Go code for Spark Connect from the files in protocol/.
set -euo pipefail
cd "$(dirname "$0")"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
GOBIN=$work go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.12
GOBIN=$work go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.6.1
mkdir -p "$work/in/spark" "$work/out"
ln -s "$PWD/protocol" "$work/in/spark/connect"
package=github.com/occupysaas/datawell/internal/spark/connect
options=()
for file in protocol/*.proto; do options+=("M=spark/connect/${file##*/}=$package;connect"); done
map=$(printf ',%s' "${options[@]/#M=/M}")
(cd "$work/in" && PATH="$work:$PATH" protoc -I . --go_out="$work/out" --go_opt="module=$package$map" \
	--go-grpc_out="$work/out" --go-grpc_opt="module=$package$map" spark/connect/*.proto)
rm -f connect/*.pb.go
mv "$work"/out/*.pb.go connect/
