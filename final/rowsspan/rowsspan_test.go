// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package rowsspan

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func setup(t *testing.T) (*tracetest.SpanRecorder, trace.Tracer) {
	t.Helper()
	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	return sr, tp.Tracer("test")
}

func attrs(s sdktrace.ReadOnlySpan) map[attribute.Key]attribute.Value {
	m := map[attribute.Key]attribute.Value{}
	for _, kv := range s.Attributes() {
		m[kv.Key] = kv.Value
	}
	return m
}

// read drives r the way the hooks do for a result of n rows read to its end.
func read(r *Read, n int) {
	for range n {
		r.Next()
		r.Row()
	}
	r.Next()
}

func TestReadToEnd(t *testing.T) {
	sr, tracer := setup(t)
	ctx, query := tracer.Start(context.Background(), "SELECT testdb")
	query.End()

	r := Start(ctx, tracer, "rows SELECT testdb")
	time.Sleep(time.Millisecond)
	read(r, 116)
	r.End(nil)
	r.End(nil) // the caller's Close after Next closed the rows

	spans := sr.Ended()
	require.Len(t, spans, 2)
	s := spans[1]
	assert.Equal(t, "rows SELECT testdb", s.Name())
	assert.Equal(t, trace.SpanKindInternal, s.SpanKind())
	assert.Equal(t, query.SpanContext().SpanID(), s.Parent().SpanID(), "child of the query span")
	assert.Equal(t, query.SpanContext().TraceID(), s.SpanContext().TraceID())
	assert.False(t, s.StartTime().Before(spans[0].EndTime()), "starts when the query returns")
	assert.GreaterOrEqual(t, s.EndTime().Sub(s.StartTime()), time.Millisecond)
	assert.Equal(t, int64(116), attrs(s)["db.response.returned_rows"].AsInt64())
	assert.Equal(t, codes.Unset, s.Status().Code)
	_, hasErr := attrs(s)["error.type"]
	assert.False(t, hasErr)
}

func TestCloseBeforePublicationIsRetained(t *testing.T) {
	sr, tracer := setup(t)
	var r Read // embedded in queryState and published before awaitDone starts
	closedAt := time.Now()
	r.End(context.Canceled)
	r.End(nil) // duplicate close must not replace the first event
	r.Publish(context.Background(), tracer, "rows SELECT", closedAt.Add(time.Millisecond))

	// The caller cannot invoke Next until QueryContext returns. A cancellation
	// before that point closes unread rows, so there is no rows span to emit.
	assert.Empty(t, sr.Ended())
	assert.False(t, r.BeginNext(), "closed state must remain closed after publication")
	assert.Nil(t, r.ctx)
	assert.Nil(t, r.tracer)
	assert.Empty(t, r.name)
	assert.Nil(t, r.err)
	assert.Zero(t, r.rows)
	assert.True(t, r.start.IsZero())
	assert.True(t, r.ended.IsZero())
}

func TestPublicationBeforeCloseFinalizesExactlyOnce(t *testing.T) {
	sr, tracer := setup(t)
	var r Read
	r.Publish(context.Background(), tracer, "rows SELECT", time.Now())
	require.True(t, r.BeginNext())
	r.FinishNext(true)
	r.End(context.Canceled)
	r.End(nil)

	require.Len(t, sr.Ended(), 1)
	assert.Equal(t, int64(1), attrs(sr.Ended()[0])["db.response.returned_rows"].AsInt64())
	assert.Equal(t, codes.Error, sr.Ended()[0].Status().Code)
	assert.Nil(t, r.ctx)
	assert.Nil(t, r.tracer)
	assert.Empty(t, r.name)
	assert.Nil(t, r.err)
	assert.Zero(t, r.rows)
	assert.True(t, r.start.IsZero())
	assert.True(t, r.ended.IsZero())
}

func TestCloseDoesNotFinalizeBeforeActiveNextCompletes(t *testing.T) {
	sr, tracer := setup(t)
	r := Pending()
	r.Publish(context.Background(), tracer, "rows SELECT", time.Now())
	require.True(t, r.BeginNext())

	closeDone := make(chan struct{})
	go func() {
		r.End(context.Canceled)
		close(closeDone)
	}()
	<-closeDone
	assert.Empty(t, sr.Ended(), "closure must wait for the in-flight row update without blocking")

	r.FinishNext(true)
	r.End(nil)
	require.Len(t, sr.Ended(), 1)
	assert.Equal(t, int64(1), attrs(sr.Ended()[0])["db.response.returned_rows"].AsInt64())
	assert.Equal(t, codes.Error, sr.Ended()[0].Status().Code)
}

func TestEmptyResult(t *testing.T) {
	sr, tracer := setup(t)

	r := Start(context.Background(), tracer, "rows SELECT")
	read(r, 0)
	r.End(nil)

	require.Len(t, sr.Ended(), 1)
	assert.Equal(t, int64(0), attrs(sr.Ended()[0])["db.response.returned_rows"].AsInt64())
}

func TestClosedEarly(t *testing.T) {
	sr, tracer := setup(t)

	r := Start(context.Background(), tracer, "rows SELECT")
	r.Next()
	r.Row()
	r.Next()
	r.Row()
	r.End(nil)

	require.Len(t, sr.Ended(), 1)
	assert.Equal(t, int64(2), attrs(sr.Ended()[0])["db.response.returned_rows"].AsInt64())
}

func TestClosedUnread(t *testing.T) {
	sr, tracer := setup(t)

	r := Start(context.Background(), tracer, "rows SELECT")
	r.End(nil)
	// A Next after Close does not bring the span back.
	r.Next()
	r.End(nil)

	assert.Empty(t, sr.Ended())
}

func TestReadError(t *testing.T) {
	sr, tracer := setup(t)

	r := Start(context.Background(), tracer, "rows SELECT")
	r.Next()
	r.Row()
	r.Next()
	r.End(context.Canceled)

	require.Len(t, sr.Ended(), 1)
	s := sr.Ended()[0]
	assert.Equal(t, codes.Error, s.Status().Code)
	assert.Equal(t, context.Canceled.Error(), s.Status().Description)
	a := attrs(s)
	assert.Equal(t, int64(1), a["db.response.returned_rows"].AsInt64())
	assert.Equal(t, "*errors.errorString", a["error.type"].AsString())
	require.Len(t, s.Events(), 1)
	assert.Equal(t, "exception", s.Events()[0].Name)
}

type driverError struct{}

func (driverError) Error() string { return "bad connection" }

func TestReadErrorType(t *testing.T) {
	sr, tracer := setup(t)

	r := Start(context.Background(), tracer, "rows SELECT")
	r.Next()
	r.End(fmt.Errorf("reading rows: %w", driverError{}))

	require.Len(t, sr.Ended(), 1)
	// The type of the error itself, as semconv.ErrorType names it.
	assert.Equal(t, "*fmt.wrapError", attrs(sr.Ended()[0])["error.type"].AsString())

	r = Start(context.Background(), tracer, "rows SELECT")
	r.Next()
	r.End(driverError{})

	require.Len(t, sr.Ended(), 2)
	assert.Equal(t,
		"go.opentelemetry.io/otelc-contrib/instrumentation/database/sql/otelcsql/rowsspan.driverError",
		attrs(sr.Ended()[1])["error.type"].AsString())
}

func TestConcurrentCloseAndNext(t *testing.T) {
	sr, tracer := setup(t)

	r := Start(context.Background(), tracer, "rows SELECT")
	done := make(chan struct{})
	go func() {
		defer close(done)
		read(r, 1000)
	}()
	r.Next()
	r.End(nil)
	<-done
	r.End(nil)

	assert.Len(t, sr.Ended(), 1)
}

func TestNoAllocationPerRow(t *testing.T) {
	_, tracer := setup(t)
	r := Start(context.Background(), tracer, "rows SELECT")

	allocs := testing.AllocsPerRun(1000, func() {
		r.Next()
		r.Row()
	})
	assert.Zero(t, allocs)
}

func TestHolderAllocationCounts(t *testing.T) {
	legacySampled := testing.AllocsPerRun(1000, func() {
		legacySlotSink, legacyReadSink = &Slot{}, Pending()
	})
	earlySampled := testing.AllocsPerRun(1000, func() { earlyReadSink = Pending() })
	legacyUnsampled := testing.AllocsPerRun(1000, func() { legacySlotSink = &Slot{} })
	earlyUnsampledOrDisabled := testing.AllocsPerRun(1000, func() {})
	assert.Equal(t, float64(2), legacySampled)
	assert.Equal(t, float64(1), earlySampled)
	assert.Equal(t, float64(1), legacyUnsampled)
	assert.Zero(t, earlyUnsampledOrDisabled)
}

func BenchmarkLegacySlotHolder(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		legacySlotSink = &Slot{}
	}
}

func BenchmarkEarlyPendingHolder(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		earlyReadSink = Pending()
	}
}

func BenchmarkLegacySampledHolders(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		legacySlotSink, legacyReadSink = &Slot{}, Pending()
	}
}

func BenchmarkEarlySampledHolder(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		earlyReadSink = Pending()
	}
}

func BenchmarkEarlyDisabledOrUnsampledHolder(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		// The sampled-only branch that assigns Pending is not taken.
	}
}

var legacySlotSink *Slot
var legacyReadSink *Read
var earlyReadSink *Read
