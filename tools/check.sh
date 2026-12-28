#!/bin/bash
cd "$(dirname "$0")/.." || exit 2
log=$(mktemp -d) || exit 2
trap 'rm -rf "$log"' EXIT
export log

run() {
	local name=$1 f=$log/${1//[^A-Za-z0-9._-]/_}
	shift
	if "$@" >"$f" 2>&1; then
		echo "ok   $name"
	else
		echo "FAIL $name"
		cut -c1-300 "$f" | tail -n 40
		echo "$name" >>"$log/failed"
	fi
}
fmt() { local out; out=$(gofmt -l .) && [ -z "$out" ] || { echo "$out"; return 1; }; }
cross() { run "vet $1" env GOOS="${1%/*}" GOARCH="${1#*/}" CGO_ENABLED=0 go vet ./...; }
# Reject unintended ARM64 fused multiply-add instructions; use float64(x*y) to prevent contraction.
fused() {
	local bin=$log/arm64.bin bad
	GOARCH=arm64 CGO_ENABLED=0 go build -o "$bin" ./cmd/lua || return 1
	bad=$(go tool objdump -s '^github\.com/corrupt952/oboro' "$bin" | awk '/FN?M(ADD|SUB)/{print $1}' | sort -u | while IFS=: read -r f n; do
		find . -name "$f" -exec sed -n "${n}p" {} + | grep -q 'math\.FMA' || echo "$f:$n"
	done)
	[ -z "$bad" ] || { echo "$bad"; return 1; }
}
export -f run cross

run gofmt fmt
run "go vet" go vet ./...
run "go build" go build ./...
run "arm64 fma" fused
printf '%s\n' linux/arm64 darwin/arm64 darwin/amd64 windows/amd64 linux/386 js/wasm wasip1/wasm |
	xargs -P2 -I{} bash -c 'cross {}'
run "go test" go test ./...
run "go test (checkptr)" go test -gcflags=all=-d=checkptr -short -count=1 ./...
run "go test -race" go test -race . ./cmd/lua
if [ "$(go env GOOS)/$(go env GOARCH)" = linux/amd64 ]; then
	run "go test (linux/386)" env GOARCH=386 CGO_ENABLED=0 go test . ./cmd/lua
fi

if [ -s "$log/failed" ]; then
	echo
	echo "Failed checks:"
	sed 's/^/  /' "$log/failed"
	exit 1
fi
echo "All checks passed"
