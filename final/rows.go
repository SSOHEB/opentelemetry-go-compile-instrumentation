// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package db

import (
	"context"
	"database/sql"
	"time"

	"go.opentelemetry.io/otelc/pkg/hook"

	"go.opentelemetry.io/otelc-contrib/instrumentation/database/sql/otelcsql/rowsspan"
	"go.opentelemetry.io/otelc-contrib/instrumentation/database/sql/otelcsql/semconv"
)

// initRowsRead publishes the query's already-allocated lifecycle state before
// database/sql starts its awaitDone goroutine.
func initRowsRead(_ hook.HookContext, rows *sql.Rows, ctx, _ context.Context) {
	state, ok := ctx.Value(queryStateContextKey{}).(*queryState)
	if !ok || state.rows == nil {
		return
	}
	rows.OtelcRead = state.rows
}

func rowsState(rows *sql.Rows) *rowsspan.Read {
	if rows == nil {
		return nil
	}
	state, _ := rows.OtelcRead.(*rowsspan.Read)
	return state
}

// startRowsRead attaches a read to rows returned by a sampled query.
func startRowsRead(ictx hook.HookContext, rows *sql.Rows, err error) {
	if rows == nil || err != nil {
		return
	}
	state, ok := ictx.GetData().(*queryState)
	if !ok || state.span == nil || !state.span.SpanContext().IsSampled() {
		return
	}
	read := rowsState(rows)
	if read == nil {
		return
	}
	read.Publish(state.ctx, tracer, "rows "+semconv.SpanName(state.req), time.Now())
	state.rows = nil
}

// beforeRowsNextInstrumentation records an in-flight Next operation so a
// concurrent automatic close waits for its row count update before finalizing.
func beforeRowsNextInstrumentation(ictx hook.HookContext, rows *sql.Rows) {
	if state := rowsState(rows); state != nil && state.BeginNext() {
		ictx.SetData(rows)
	}
}

func afterRowsNextInstrumentation(ictx hook.HookContext, ok bool) {
	rows, found := ictx.GetData().(*sql.Rows)
	if !found {
		return
	}
	state := rowsState(rows)
	state.FinishNext(ok)
}

func beforeRowsCloseInstrumentation(ictx hook.HookContext, rows *sql.Rows) {
	if rowsState(rows) != nil {
		ictx.SetData(rows)
	}
}

func afterRowsCloseInstrumentation(ictx hook.HookContext, err error) {
	rows, ok := ictx.GetData().(*sql.Rows)
	if !ok {
		return
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		err = rowsErr
	}
	rowsState(rows).End(err)
}

// beforeRowsAwaitDone retains Rows in hook data while database/sql waits for
// context cancellation or completion of its internal close path.
func beforeRowsAwaitDone(ictx hook.HookContext, rows *sql.Rows, _, _, _ context.Context) {
	ictx.SetData(rows)
}

// afterRowsAwaitDone observes context-driven closure without requiring the
// application to call Next or Close again.
func afterRowsAwaitDone(ictx hook.HookContext) {
	rows, ok := ictx.GetData().(*sql.Rows)
	if !ok {
		return
	}
	if state := rowsState(rows); state != nil {
		if err := rows.Err(); err != nil {
			state.End(err)
		}
	}
}
