// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package db

import (
	"database/sql"

	"go.opentelemetry.io/otelc/pkg/hook"

	"go.opentelemetry.io/otelc-contrib/instrumentation/database/sql/otelcsql/rowsspan"
	"go.opentelemetry.io/otelc-contrib/instrumentation/database/sql/otelcsql/semconv"
)

// These hooks give the rows of a traced query a rows span, see package
// rowsspan. The read state lives in the OtelcRead field added to sql.Rows, so
// counting a row costs a type assertion and an atomic add, and the state goes
// away with the rows.

// startRowsRead attaches a read to rows returned by a traced query. It runs in
// the after hook of each QueryContext, once the query span has ended, so the
// read starts where the query span ends.
func startRowsRead(ictx hook.HookContext, rows *sql.Rows, err error) {
	if rows == nil || err != nil {
		return
	}
	st, ok := ictx.GetData().(*queryState)
	if !ok || st.span == nil || !st.span.SpanContext().IsSampled() {
		return
	}
	sql.OtelAttachRead(rows, rowsspan.Start(st.ctx, tracer, "rows "+semconv.SpanName(st.req)))
}
