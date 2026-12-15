set -euo pipefail
root=$PWD
out=$PWD/artifacts/go-$GO_VERSION
mkdir -p "$out"
exec > >(tee "$out/log") 2>&1
go version
sha256sum rows.patch
sha256sum investigation/revised.patch
cp -a contrib-baseline contrib-revised
git -C contrib-revised apply --whitespace=error "$root/investigation/revised.patch"
python3 investigation/overlay.py
(cd contrib-revised/test/shared/testdb && go test -race -overlay "$root/investigation/overlay.json" -count=20 -timeout=90s -v "$root/boundary/check_test.go" "$root/boundary/first_test.go")
(cd investigation && go test -overlay overlay.json -count=1 -v repro_test.go)
(cd contrib-revised/instrumentation/database/sql/otelcsql && go test -race ./rowsspan ./semconv ./dsnparse)
cp -a contrib-baseline contrib-frozen
git -C contrib-frozen apply "$root/rows.patch"
(cd core && go build -o "$root/otelc" ./tool/cmd/otelc)
app=test/apps/dbclient
sql=instrumentation/database/sql/otelcsql

(cd contrib-revised/test && OTELC_PATH="$root/otelc" OTELC_TEST_GOCACHE="$RUNNER_TEMP/int" go test -tags=integration -count=1 -v -parallel 1 ./integration -run '^(TestDBClient|TestDBClientTxParent|TestDBClientUsedDuringInit|TestDBOpenedDuringInit|TestPGXClient|TestHTTPServerDBClient|TestGRPCServerDBClient)$')
export OTEL_TRACES_EXPORTER=none OTEL_METRICS_EXPORTER=none OTEL_LOGS_EXPORTER=none OTEL_TRACES_SAMPLER=always_on
for v in revised baseline frozen; do
 cp contrib-prototype/$app/{main.go,go.mod,go.sum,otel.instrumentation.go,rows_benchmark_test.go} contrib-$v/$app/
 cp contrib-prototype/test/shared/testdb/testdb.go contrib-$v/test/shared/testdb/
 cp investigation/{actual_test.go,cancellable_test.go} contrib-$v/$app/
 (cd contrib-$v/$app
 go mod edit -replace=go.opentelemetry.io/otelc-contrib/test/shared/testdb=../../shared/testdb -replace=go.opentelemetry.io/otelc-contrib/instrumentation/database/sql/otelcsql=../../../$sql
 GOCACHE=$RUNNER_TEMP/cache-$v "$root/otelc" go test -c -o "$root/$v.bin" .)
 echo "actual $v"
 ./$v.bin -test.run '^TestObserved$' -test.v | tee "$out/$v-observed.log"
 if [[ $v == revised ]]; then grep -c "missingAtReturn=0 background=0 errors=0" "$out/$v-observed.log" | grep -x 5; fi
done

source investigation/bench.sh
