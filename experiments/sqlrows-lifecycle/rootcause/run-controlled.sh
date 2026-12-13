#!/usr/bin/env bash
# Copyright The OpenTelemetry Authors
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
artifacts="${GITHUB_WORKSPACE:-$root}/artifacts/go-${GO_VERSION:-unknown}"
core="$root/core"
baseline="$root/contrib-baseline"
prototype="$root/contrib-prototype"
tool="$root/bin/otelc"
summary="$artifacts/results.tsv"

mkdir -p "$artifacts" "$root/bin"
printf 'case\tbuild_exit\trun_exit\tmode\ttoolchain\n' > "$summary"
{
	go version
	go env GOTOOLCHAIN GOOS GOARCH CGO_ENABLED CC GOFLAGS GOWORK
	printf 'core='; git -C "$core" rev-parse HEAD
	printf 'baseline='; git -C "$baseline" rev-parse HEAD
	printf 'prototype='; git -C "$prototype" rev-parse HEAD
} > "$artifacts/environment.txt" 2>&1

expected_core=e70af549fb338d55cb3795e79203fb045abf6adc
expected_baseline=e20bbd4102e3f60a5e8e5f1034b3eee2f69422b7
expected_prototype=33423b5b5409f2a253327353360010b47eb98633
test "$(git -C "$core" rev-parse HEAD)" = "$expected_core"
test "$(git -C "$baseline" rev-parse HEAD)" = "$expected_baseline"
test "$(git -C "$prototype" rev-parse HEAD)" = "$expected_prototype"

mkdir -p "$artifacts/source-fixtures/original-dbclienttx"
cp "$prototype/test/apps/dbclienttx/"{main.go,go.mod,go.sum,otel.instrumentation.go} \
	"$artifacts/source-fixtures/original-dbclienttx/"
cp -a "$prototype/test/shared/testdb" "$artifacts/source-fixtures/"

# Each condition gets a fresh app module. Its source, go.mod, go.sum, and test
# driver are copied from the prototype revision; baseline instrumentation code
# remains in the baseline checkout. This makes the app fixture byte-identical.
prepare_fixture() {
	local tree="$1" appdir="$2" scenario="$3"
	mkdir -p "$appdir"
	cp "$prototype/test/apps/dbclienttx/go.mod" "$appdir/go.mod"
	cp "$prototype/test/apps/dbclienttx/go.sum" "$appdir/go.sum"
	cp "$prototype/test/apps/dbclienttx/otel.instrumentation.go" "$appdir/otel.instrumentation.go"
	if [[ "$scenario" == minimal ]]; then
		cp "$(dirname "${BASH_SOURCE[0]}")/fixture/main.go" "$appdir/main.go"
	else
		cp "$prototype/test/apps/dbclienttx/main.go" "$appdir/main.go"
	fi
	sed -i 's#module go.opentelemetry.io/otelc-contrib/test/apps/dbclienttx#module go.opentelemetry.io/otelc-contrib/test/apps/sqlrowsrootcause#' "$appdir/go.mod"
	if [[ "$tree" == "$baseline" ]]; then
		mkdir -p "$baseline/test/shared"
		rm -rf "$baseline/test/shared/testdb"
		cp -a "$prototype/test/shared/testdb" "$baseline/test/shared/testdb"
	fi
}

run_case() {
	local name="$1" tree="$2" instrumented="$3" race="$4" scenario="$5"
	local appdir="$tree/test/apps/sqlrowsrootcause-$name"
	local out="$artifacts/$name"
	local build_rc run_rc raceflag goflags
	local flags=(-a -trimpath -x -work -o "$out/app")
	raceflag=none goflags=

	mkdir -p "$out"
	prepare_fixture "$tree" "$appdir" "$scenario"
	cp "$appdir/"{main.go,go.mod,go.sum,otel.instrumentation.go} "$out/"
	if [[ "$race" == yes ]]; then
		raceflag=race goflags=-race
	fi
	{
		printf 'case=%s instrumented=%s race=%s\n' "$name" "$instrumented" "$raceflag"
		printf 'cwd=%s\n' "$appdir"
		printf 'env=GOTOOLCHAIN=local GOFLAGS=%q CGO_ENABLED=1' "$goflags"
		printf '\n'
		printf 'build='
		if [[ "$instrumented" == yes ]]; then
			printf '%q ' "$tool" go build "${flags[@]}" .
		else
			printf '%q ' go build "${flags[@]}" .
		fi
		printf '\n'
		go version
		go env GOTOOLCHAIN GOOS GOARCH CGO_ENABLED CC GOFLAGS GOWORK
	} > "$out/command.txt" 2>&1

	if [[ "$instrumented" == yes ]]; then
		if (cd "$appdir" && GOTOOLCHAIN=local GOFLAGS="$goflags" CGO_ENABLED=1 GOCACHE="$root/cache/$GO_VERSION-$name" \
			"$tool" go build "${flags[@]}" .) > "$out/build.log" 2>&1; then
			build_rc=0
		else
			build_rc=$?
		fi
		if [[ -d "$appdir/.otelc-build" ]]; then
			cp -a "$appdir/.otelc-build" "$out/otelc-build"
		fi
	else
		if (cd "$appdir" && GOTOOLCHAIN=local GOFLAGS="$goflags" CGO_ENABLED=1 GOCACHE="$root/cache/$GO_VERSION-$name" \
			go build "${flags[@]}" .) > "$out/build.log" 2>&1; then
			build_rc=0
		else
			build_rc=$?
		fi
	fi
	printf 'build_exit=%s\n' "$build_rc" >> "$out/command.txt"
	mkdir -p "$out/post-build"
	if [[ -f "$appdir/go.mod" ]]; then cp "$appdir/go.mod" "$out/post-build/"; fi
	if [[ -f "$appdir/go.sum" ]]; then cp "$appdir/go.sum" "$out/post-build/"; fi

	run_rc=not-run
	if [[ "$build_rc" == 0 ]]; then
		sha256sum "$out/app" > "$out/binary.sha256"
		go version -m "$out/app" > "$out/binary-modules.txt" 2>&1 || true
		local -a app_args=()
		if [[ "$scenario" == original ]]; then
			app_args=(-parent=none -begin=db -end=commit)
		fi
		if env OTEL_SERVICE_NAME=test-service OTEL_TRACES_EXPORTER=otlp \
			OTEL_EXPORTER_OTLP_TRACES_ENDPOINT= OTEL_EXPORTER_OTLP_METRICS_ENDPOINT= \
			OTEL_EXPORTER_OTLP_LOGS_ENDPOINT= OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318 \
			OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf OTEL_GO_SIMPLE_SPAN_PROCESSOR=true \
			timeout --signal=KILL 30s "$out/app" "${app_args[@]}" > "$out/run.log" 2>&1; then
			run_rc=0
		else
			run_rc=$?
		fi
	fi
	printf 'run_exit=%s\n' "$run_rc" >> "$out/command.txt"
	printf '%s\t%s\t%s\t%s\t%s\n' "$name" "$build_rc" "$run_rc" \
		"$instrumented/$raceflag" "$(go version | awk '{print $3}')" >> "$summary"
}

if ! (cd "$core" && go build -o "$tool" ./tool/cmd/otelc) > "$artifacts/core-compiler-build.log" 2>&1; then
	cat "$artifacts/core-compiler-build.log" >&2
	exit 1
fi
cp "$tool" "$artifacts/otelc"
sha256sum "$tool" > "$artifacts/otelc.sha256"
go version -m "$tool" > "$artifacts/otelc-modules.txt" 2>&1 || true

# A local OTLP receiver preserves the integration test's exporter configuration
# without a container dependency. The minimal fixture does not need exporter
# semantics, but uses the same environment to keep runtime startup conditions
# aligned with the original transaction integration test.
python3 -u -c '
from http.server import BaseHTTPRequestHandler, HTTPServer
class Receiver(BaseHTTPRequestHandler):
    def do_POST(self):
        size = int(self.headers.get("Content-Length", "0"))
        self.rfile.read(size)
        self.send_response(200)
        self.send_header("Content-Type", "application/x-protobuf")
        self.send_header("Content-Length", "0")
        self.end_headers()
    def log_message(self, *_):
        pass
HTTPServer(("127.0.0.1", 4318), Receiver).serve_forever()
' > "$artifacts/otlp-receiver.log" 2>&1 &
receiver_pid=$!
trap 'kill "$receiver_pid" 2>/dev/null || true; wait "$receiver_pid" 2>/dev/null || true' EXIT
receiver_ready=false
for attempt in {1..50}; do
	if python3 -c 'import socket; socket.create_connection(("127.0.0.1", 4318), timeout=1).close()' 2>/dev/null; then
		receiver_ready=true
		break
	fi
	if ! kill -0 "$receiver_pid" 2>/dev/null; then
		cat "$artifacts/otlp-receiver.log" >&2
		exit 1
	fi
	sleep 0.1
done
if [[ "$receiver_ready" != true ]]; then
	cat "$artifacts/otlp-receiver.log" >&2
	exit 1
fi

# First replay the exact dbclienttx fixture used by the failed workflow under
# all five conditions. Then reduce its BeginTx path to a tiny program that uses
# the same SQL driver but never calls Query, Next, Close, or any Rows hook.
run_case original-uninstrumented-race "$prototype" no yes original
run_case original-baseline-no-race "$baseline" yes no original
run_case original-baseline-race "$baseline" yes yes original
run_case original-prototype-no-race "$prototype" yes no original
run_case original-prototype-race "$prototype" yes yes original

# These three race-enabled controls establish whether the runtime crash needs
# the full OTel fixture or can be reduced to database/sql.BeginTx alone.
run_case minimal-uninstrumented-race "$prototype" no yes minimal
run_case minimal-baseline-race "$baseline" yes yes minimal
run_case minimal-prototype-race "$prototype" yes yes minimal

bad=0
while IFS=$'\t' read -r case_name build_rc run_rc _ _; do
	[[ "$case_name" == case ]] && continue
	if [[ "$build_rc" != 0 || "$run_rc" != 0 ]]; then bad=1; fi
done < "$summary"
cat "$summary"
exit "$bad"
