// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	_ "go.opentelemetry.io/otelc-contrib/test/shared/testdb"
)

func BenchmarkCancellableRows(b *testing.B) {
	for _, n := range []int{1, 10, 100, 1000, 10000} {
		b.Run(fmt.Sprintf("rows-%d", n), func(b *testing.B) {
			db, err := sql.Open("testdb", "benchmark")
			if err != nil {
				b.Fatal(err)
			}
			defer db.Close()
			query := fmt.Sprintf("SELECT benchmark_rows=%d", n)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				ctx, cancel := context.WithCancel(context.Background())
				rows, err := db.QueryContext(ctx, query)
				if err != nil {
					cancel()
					b.Fatal(err)
				}
				var id int64
				var name string
				count := 0
				for rows.Next() {
					if err := rows.Scan(&id, &name); err != nil {
						cancel()
						b.Fatal(err)
					}
					count++
				}
				err = rows.Err()
				closeErr := rows.Close()
				cancel()
				if err != nil || closeErr != nil || count != n {
					b.Fatalf("read %d/%d rows, iteration error %v, close error %v", count, n, err, closeErr)
				}
			}
			b.StopTimer()
			b.ReportMetric(float64(n)*float64(b.N)/b.Elapsed().Seconds(), "rows/s")
		})
	}
}
