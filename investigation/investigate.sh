set -euo pipefail
root=$PWD
out=$PWD/artifacts/go-$GO_VERSION
mkdir -p "$out"
exec > >(tee "$out/log") 2>&1
go version
sha256sum rows.patch
ln -s contrib-baseline .contrib-baseline-validation
mkdir -p verify/repro
cp rows.patch verify/
cp investigation/{go.mod,repro_test.go,gen_overlay.py} verify/repro/
(cd verify/repro && GIT_CEILING_DIRECTORIES="$root/verify" python3 gen_overlay.py)
(cd verify/repro && go test -overlay .generated/overlay.json -count=1 -v .) || echo "overlay diagnostic exit $?"
cp -a contrib-baseline contrib-frozen
git -C contrib-frozen apply "$root/rows.patch"
(cd core && go build -o "$root/otelc" ./tool/cmd/otelc)
app=test/apps/dbclient
sql=instrumentation/database/sql/otelcsql
export OTEL_TRACES_EXPORTER=none OTEL_METRICS_EXPORTER=none OTEL_LOGS_EXPORTER=none OTEL_TRACES_SAMPLER=always_on
for v in baseline frozen; do
 cp contrib-prototype/$app/{main.go,go.mod,go.sum,otel.instrumentation.go,rows_benchmark_test.go} contrib-$v/$app/
 cp contrib-prototype/test/shared/testdb/testdb.go contrib-$v/test/shared/testdb/
 cp investigation/{actual_test.go,cancellable_test.go} contrib-$v/$app/
 (cd contrib-$v/$app
 go mod edit -replace=go.opentelemetry.io/otelc-contrib/test/shared/testdb=../../shared/testdb -replace=go.opentelemetry.io/otelc-contrib/instrumentation/database/sql/otelcsql=../../../$sql
 GOCACHE=$RUNNER_TEMP/cache-$v "$root/otelc" go test -c -o "$root/$v.bin" .)
 echo "actual $v"
 ./$v.bin -test.run '^TestObserved$' -test.v
done
