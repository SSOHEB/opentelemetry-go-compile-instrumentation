set -euo pipefail
root=$PWD
out=$PWD/artifacts/go-$GO_VERSION
mkdir -p "$out"
exec > >(tee "$out/log") 2>&1
go version
src=$(go env GOROOT)/src/database/sql/sql.go
cp "$src" "$out"
grep -nE 'initContextClose|hitEOF|&Rows\{' "$src"
app=test/apps/dbclient
sql=instrumentation/database/sql/otelcsql
cp -a contrib-baseline contrib-boundary
git -C contrib-boundary apply "$root/rows.patch"
python3 boundary/overlay.py
(cd contrib-boundary/test/shared/testdb && go test -race -overlay "$root/boundary/overlay.json" -count=20 -timeout=90s -v "$root/boundary/check_test.go" "$root/boundary/first_test.go")
(cd contrib-boundary/$sql && go test -race ./rowsspan ./semconv ./dsnparse)
(cd core && go build -o "$root/otelc" ./tool/cmd/otelc)
(cd contrib-boundary/test && OTELC_PATH="$root/otelc" OTELC_TEST_GOCACHE="$RUNNER_TEMP/int" go test -tags=integration -count=1 -v -parallel 1 ./integration -run '^(TestDBClient|TestDBClientTxParent|TestDBClientUsedDuringInit|TestDBOpenedDuringInit|TestPGXClient)$')
for tag in integration e2e; do
 (cd contrib-boundary/test && OTELC_PATH="$root/otelc" OTELC_TEST_GOCACHE="$RUNNER_TEMP/int" go test -tags="$tag" -count=1 -v "./$tag" -run '^Test(HTTP|GRPC)ServerDBClient$')
done
cp boundary/main.go contrib-boundary/$app/
cp boundary/testdb.go contrib-boundary/test/shared/testdb/
cp boundary/db_client*go contrib-boundary/test/integration/
(cd contrib-boundary/test && OTELC_PATH="$root/otelc" OTELC_TEST_GOCACHE="$RUNNER_TEMP/int" go test -tags=integration -count=1 -v -parallel 1 ./integration -run '^(TestDBClient|TestDBClientTxCanceledWithoutFollowup)$')
for v in baseline boundary; do
 if true; then
 cp contrib-prototype/$app/{main.go,go.mod,go.sum,otel.instrumentation.go,rows_benchmark_test.go} contrib-$v/$app/
 cp contrib-prototype/test/shared/testdb/testdb.go contrib-$v/test/shared/testdb/
 fi
 (cd contrib-$v/$app
 sha256sum *.go go.mod go.sum ../../shared/testdb/testdb.go
 go mod edit -replace=go.opentelemetry.io/otelc-contrib/test/shared/testdb=../../shared/testdb -replace=go.opentelemetry.io/otelc-contrib/instrumentation/database/sql/otelcsql=../../../$sql
 GOCACHE=$RUNNER_TEMP/cache-$v "$root/otelc" go test -c -o "$root/$v.bin" .
 go version -m "$root/$v.bin" > "$out/$v.modules"
 "$root/$v.bin" -test.run TestVariableSizeSQLDriver)
done
export OTEL_TRACES_EXPORTER=none OTEL_METRICS_EXPORTER=none OTEL_LOGS_EXPORTER=none
for mode in sampled unsampled disabled; do
 export OTEL_TRACES_SAMPLER=always_on OTEL_GO_DISABLED_INSTRUMENTATIONS=
 if [[ $mode == disabled ]]; then export OTEL_GO_DISABLED_INSTRUMENTATIONS=database; fi
 if [[ $mode == unsampled ]]; then export OTEL_TRACES_SAMPLER=always_off; fi
 i=0
 for order in ab ab ba ab ba ab ba ab ba ab ba ab ba; do
 for k in 0 1; do
 case ${order:k:1} in a) v=baseline;; b) v=boundary;; esac
 ./$v.bin -test.run '^$' -test.bench BenchmarkSQLRows -test.benchmem -test.benchtime 150ms > "$out/$mode-$i-$v.txt"
 done
 i=$((i+1))
 done
 for v in baseline boundary; do
 ./$v.bin -test.run '^$' -test.bench 'BenchmarkSQLRows/rows-10000$' -test.benchtime 2s -test.cpuprofile "$out/$mode-$v.cpu"
 go tool pprof -top ./$v.bin "$out/$mode-$v.cpu" > "$out/$mode-$v.top"
 done
done



