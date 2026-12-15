package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdk "go.opentelemetry.io/otel/sdk/trace"
	"io"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type observe struct{ ends, errs, async atomic.Int64 }

func (o *observe) Shutdown(context.Context) error { return nil }
func (o *observe) ExportSpans(_ context.Context, spans []sdk.ReadOnlySpan) error {
	for _, s := range spans {
		if !strings.HasPrefix(s.Name(), "rows ") {
			continue
		}
		var buf [4096]byte
		if strings.Contains(string(buf[:runtime.Stack(buf[:], false)]), "database/sql.(*Rows).awaitDone") {
			o.async.Add(1)
		}
		if s.Status().Code == codes.Error {
			o.errs.Add(1)
		}
		o.ends.Add(1)
	}
	return nil
}

func TestObserved(t *testing.T) {
	o := new(observe)
	tp := sdk.NewTracerProvider(sdk.WithSyncer(o))
	otel.SetTracerProvider(tp)
	defer tp.Shutdown(context.Background())
	db, err := sql.Open("repro-hookclose", "test")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, mode := range []string{"EOF", "Close", "LateEOF", "LateClose", "LateQueryRow"} {
		n := 50000
		late := strings.HasPrefix(mode, "Late")
		if late {
			n = 100
		}
		before := o.ends.Load()
		async := o.async.Load()
		errs := o.errs.Load()
		missing := 0
		for i := 0; i < n; i++ {
			ctx, cancel := context.WithCancel(context.Background())
			fn := func() {}
			if late {
				fn = func() { cancel(); time.Sleep(time.Millisecond) }
			}
			driverCloseHook.Store(fn)
			var id int64
			if mode == "LateQueryRow" {
				if err := db.QueryRowContext(ctx, "SELECT id FROM items").Scan(&id); err != nil || id != 1 {
					t.Fatal(err, id)
				}
			} else {
				rs, e := db.QueryContext(ctx, "SELECT id FROM items")
				if e != nil {
					t.Fatal(e)
				}
				if !rs.Next() {
					t.Fatal(rs.Err())
				}
				if e := rs.Scan(&id); e != nil || id != 1 {
					t.Fatal(e, id)
				}
				if strings.HasSuffix(mode, "EOF") {
					if !rs.Next() || rs.Next() {
						t.Fatal("EOF")
					}
				} else if e := rs.Close(); e != nil {
					t.Fatal(e)
				}
				if o.ends.Load() == before+int64(i) {
					missing++
				}
				if strings.HasSuffix(mode, "EOF") && rs.Err() != nil {
					t.Fatal(rs.Err())
				}
			}
			cancel()
			if o.ends.Load() != before+int64(i+1) {
				deadline := time.Now().Add(time.Second)
				for o.ends.Load() != before+int64(i+1) {
					if time.Now().After(deadline) {
						t.Fatalf("missing or duplicate span %s %d ends=%d", mode, i, o.ends.Load())
					}
					runtime.Gosched()
				}
			}
		}
		t.Logf("%s N=%d missingAtReturn=%d background=%d errors=%d", mode, n, missing, o.async.Load()-async, o.errs.Load()-errs)
	}
}

// memDriver is a minimal zero-sleep in-memory SQL driver returning 3 rows.
type memDriver struct{}
type memConn struct{}
type memStmt struct{}
type memRows struct{ total, index int }

func (memDriver) Open(string) (driver.Conn, error)         { return memConn{}, nil }
func (memConn) Prepare(string) (driver.Stmt, error)        { return memStmt{}, nil }
func (memConn) Close() error                               { return nil }
func (memConn) Begin() (driver.Tx, error)                  { return nil, driver.ErrSkip }
func (memStmt) Close() error                               { return nil }
func (memStmt) NumInput() int                              { return -1 }
func (memStmt) Exec([]driver.Value) (driver.Result, error) { return nil, driver.ErrSkip }
func (memStmt) Query([]driver.Value) (driver.Rows, error)  { return &memRows{total: 3}, nil }
func (*memRows) Columns() []string                         { return []string{"id"} }
func (*memRows) Close() error                              { return nil }
func (r *memRows) Next(dest []driver.Value) error {
	if r.index >= r.total {
		return io.EOF
	}
	r.index++
	dest[0] = int64(r.index)
	return nil
}

// hookCloseDriver invokes closeHook during driver.Rows.Close(), modeling a
// network cursor teardown during which a request deadline or peer cancel fires.
type hookCloseDriver struct{}
type hookCloseConn struct{}
type hookCloseStmt struct{}
type hookCloseRows struct {
	total, index int
	onClose      func()
}

var driverCloseHook atomic.Value // func()

func (hookCloseDriver) Open(string) (driver.Conn, error)         { return hookCloseConn{}, nil }
func (hookCloseConn) Prepare(string) (driver.Stmt, error)        { return hookCloseStmt{}, nil }
func (hookCloseConn) Close() error                               { return nil }
func (hookCloseConn) Begin() (driver.Tx, error)                  { return nil, driver.ErrSkip }
func (hookCloseStmt) Close() error                               { return nil }
func (hookCloseStmt) NumInput() int                              { return -1 }
func (hookCloseStmt) Exec([]driver.Value) (driver.Result, error) { return nil, driver.ErrSkip }
func (hookCloseStmt) Query([]driver.Value) (driver.Rows, error) {
	fn, _ := driverCloseHook.Load().(func())
	return &hookCloseRows{total: 2, onClose: fn}, nil
}
func (*hookCloseRows) Columns() []string { return []string{"id"} }
func (r *hookCloseRows) Close() error {
	if r.onClose != nil {
		r.onClose()
	}
	return nil
}
func (r *hookCloseRows) Next(dest []driver.Value) error {
	if r.index >= r.total {
		return io.EOF
	}
	r.index++
	dest[0] = int64(r.index)
	return nil
}

func init() {
	sql.Register("repro-mem", memDriver{})
	sql.Register("repro-hookclose", hookCloseDriver{})
}
