set -euo pipefail
root=$PWD
out=$PWD/artifacts/go-$GO_VERSION
mkdir -p "$out"
exec > >(tee "$out/log") 2>&1
go version
src=$(go env GOROOT)/src/database/sql/sql.go
cp "$src" "$out"
grep -nE 'initContextClose|hitEOF|&Rows\{' "$src"
cp -a contrib-prototype contrib-pending
sql=instrumentation/database/sql/otelcsql
cp final/{client.go,rows.go,otelc.yaml} contrib-pending/$sql/
cp final/rowsspan/*.go contrib-pending/$sql/rowsspan/
(cd contrib-pending/$sql && go test -race -count=3 -v ./rowsspan)
(cd core && go build -o "$root/otelc" ./tool/cmd/otelc)
app=test/apps/dbclient
for v in baseline prototype pending; do
 if [[ $v == baseline ]]; then
 cp contrib-prototype/$app/{main.go,go.mod,go.sum,otel.instrumentation.go,rows_benchmark_test.go} contrib-baseline/$app/
 cp contrib-prototype/test/shared/testdb/testdb.go contrib-baseline/test/shared/testdb/
 fi
 (cd contrib-$v/$app
 sha256sum *.go go.mod go.sum ../../shared/testdb/testdb.go
 go mod edit -replace=go.opentelemetry.io/otelc-contrib/test/shared/testdb=../../shared/testdb -replace=go.opentelemetry.io/otelc-contrib/instrumentation/database/sql/otelcsql=../../../$sql
 GOCACHE=$RUNNER_TEMP/cache-$v "$root/otelc" go test -c -o "$root/$v" .
 go version -m "$root/$v" > "$out/$v.modules"
 "$root/$v" -test.run TestVariableSizeSQLDriver)
done
export OTEL_TRACES_EXPORTER=none OTEL_METRICS_EXPORTER=none OTEL_LOGS_EXPORTER=none
for mode in sampled unsampled disabled; do
 export OTEL_TRACES_SAMPLER=always_on OTEL_GO_DISABLED_INSTRUMENTATIONS=
 if [[ $mode == disabled ]]; then export OTEL_GO_DISABLED_INSTRUMENTATIONS=database; fi
 if [[ $mode == unsampled ]]; then export OTEL_TRACES_SAMPLER=always_off; fi
 i=0
 for order in abc abc bca cab cba bac acb abc bca cab cba bac acb; do
 for k in 0 1 2; do
 case ${order:k:1} in a) v=baseline;; b) v=prototype;; c) v=pending;; esac
 ./$v -test.run '^$' -test.bench BenchmarkSQLRows -test.benchmem -test.benchtime 150ms > "$out/$mode-$i-$v.txt"
 done
 i=$((i+1))
 done
 for v in baseline prototype pending; do
 ./$v -test.run '^$' -test.bench 'BenchmarkSQLRows/rows-10000$' -test.benchtime 2s -test.cpuprofile "$out/$mode-$v.cpu"
 go tool pprof -top ./$v "$out/$mode-$v.cpu" > "$out/$mode-$v.top"
 done
done
