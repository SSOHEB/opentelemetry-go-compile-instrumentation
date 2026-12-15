for mode in sampled unsampled disabled; do
 export OTEL_TRACES_SAMPLER=always_on OTEL_GO_DISABLED_INSTRUMENTATIONS=
 if [[ $mode == disabled ]]; then export OTEL_GO_DISABLED_INSTRUMENTATIONS=database; fi
 if [[ $mode == unsampled ]]; then export OTEL_TRACES_SAMPLER=always_off; fi
 i=0
 for order in 'baseline frozen revised' 'baseline frozen revised' 'revised frozen baseline' 'frozen revised baseline' 'baseline revised frozen' 'revised baseline frozen' 'frozen baseline revised'; do
 for v in $order; do
 ./$v.bin -test.run '^$' -test.bench 'Benchmark(SQLRows|CancellableRows)$' -test.benchmem -test.benchtime 100ms > "$out/$mode-$i-$v.txt"
 done
 i=$((i+1))
 done
done
