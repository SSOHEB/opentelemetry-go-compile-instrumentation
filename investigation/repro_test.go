package reproducers

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// memDriver is a minimal zero-sleep in-memory SQL driver returning 3 rows.
type memDriver struct{}
type memConn struct{}
type memStmt struct{}
type memRows struct{ total, index int }

func (memDriver) Open(string) (driver.Conn, error)           { return memConn{}, nil }
func (memConn) Prepare(string) (driver.Stmt, error)          { return memStmt{}, nil }
func (memConn) Close() error                                 { return nil }
func (memConn) Begin() (driver.Tx, error)                    { return nil, driver.ErrSkip }
func (memStmt) Close() error                                 { return nil }
func (memStmt) NumInput() int                                { return -1 }
func (memStmt) Exec([]driver.Value) (driver.Result, error)   { return nil, driver.ErrSkip }
func (memStmt) Query([]driver.Value) (driver.Rows, error)    { return &memRows{total: 3}, nil }
func (*memRows) Columns() []string                           { return []string{"id"} }
func (*memRows) Close() error                                { return nil }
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

func currentGoroutineID() uint64 {
	buf := make([]byte, 64)
	buf = buf[:runtime.Stack(buf, false)]
	buf = bytes.TrimPrefix(buf, []byte("goroutine "))
	buf = buf[:bytes.IndexByte(buf, ' ')]
	id, _ := strconv.ParseUint(string(buf), 10, 64)
	return id
}

// rowsReadProbe implements database/sql.otelcRowsRead (matching rowsspan.Read).
type rowsReadProbe struct {
	attempted atomic.Bool
	rows      atomic.Int64
	ends      atomic.Int32
	endG      atomic.Uint64
	endErr    atomic.Value
}

func (p *rowsReadProbe) Next()           { p.attempted.Store(true) }
func (p *rowsReadProbe) Row()            { p.rows.Add(1) }
func (p *rowsReadProbe) Attempted() bool { return p.attempted.Load() }
func (p *rowsReadProbe) End(err error) {
	p.endG.Store(currentGoroutineID())
	if err != nil {
		p.endErr.Store(err)
	}
	p.ends.Add(1)
}

// TestCD1_EOFCloseAsyncStealRace proves Confirmed Defect CD-1 on normal EOF reads:
// when a query has a cancellable context, EOF auto-close calls rs.cancel(), waking
// awaitDone via <-closectx.Done() (where rs.contextDone.Load() == nil). Because
// otelcAwaitDone does not guard against rs.contextDone.Load() == nil, awaitDone
// races Close() for rs.closemu.Lock(), steals rs.otelcRead, and lets rows.Next()
// return false at EOF BEFORE r.End() has executed.
func TestCD1_EOFCloseAsyncStealRace(t *testing.T) {
	db, err := sql.Open("repro-mem", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	callerG := currentGoroutineID()
	const iterations = 200000
	var stolenByAwaitDone, unendedOnNextReturn, lost int

	for i := 0; i < iterations; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		rs, err := db.QueryContext(ctx, "SELECT id FROM items")
		if err != nil {
			t.Fatal(err)
		}
		p := &rowsReadProbe{}
		sql.OtelAttachRead(rs, p)

		for rs.Next() {
		}
		// At EOF, Next() has already run rs.Close(); the rows span must already be ended.
		if p.ends.Load() == 0 {
			unendedOnNextReturn++
		}
		_ = rs.Close()
		cancel()

		for spin := 0; p.ends.Load() == 0 && spin < 2000; spin++ {
			runtime.Gosched()
		}
		if p.ends.Load() == 0 {
			lost++
		} else if p.endG.Load() != callerG {
			stolenByAwaitDone++
		}
	}

	t.Logf("CD-1 EOF summary: iterations=%d stolenByAwaitDone=%d unendedOnNextReturn=%d lost=%d",
		iterations, stolenByAwaitDone, unendedOnNextReturn, lost)
	if unendedOnNextReturn > 0 || stolenByAwaitDone > 0 {
		t.Errorf("CD-1 reproduced: awaitDone stole finalization %d times; Next() returned at EOF before End() completed %d times",
			stolenByAwaitDone, unendedOnNextReturn)
	}
}

// TestCD1_ExplicitCloseAsyncStealRace proves Confirmed Defect CD-1 on explicit rows.Close().
func TestCD1_ExplicitCloseAsyncStealRace(t *testing.T) {
	db, err := sql.Open("repro-mem", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	callerG := currentGoroutineID()
	const iterations = 200000
	var stolenByAwaitDone, unendedOnCloseReturn int

	for i := 0; i < iterations; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		rs, err := db.QueryContext(ctx, "SELECT id FROM items")
		if err != nil {
			t.Fatal(err)
		}
		p := &rowsReadProbe{}
		sql.OtelAttachRead(rs, p)

		if !rs.Next() {
			t.Fatal("expected first row")
		}
		if err := rs.Close(); err != nil {
			t.Fatal(err)
		}
		// rows.Close() has returned synchronously to the caller; End() must have completed.
		if p.ends.Load() == 0 {
			unendedOnCloseReturn++
		}
		for spin := 0; p.ends.Load() == 0 && spin < 2000; spin++ {
			runtime.Gosched()
		}
		if p.endG.Load() != callerG {
			stolenByAwaitDone++
		}
		cancel()
	}

	t.Logf("CD-1 explicit Close summary: iterations=%d stolenByAwaitDone=%d unendedOnCloseReturn=%d",
		iterations, stolenByAwaitDone, unendedOnCloseReturn)
	if unendedOnCloseReturn > 0 || stolenByAwaitDone > 0 {
		t.Errorf("CD-1 reproduced: awaitDone stole finalization %d times; Close() returned before End() completed %d times",
			stolenByAwaitDone, unendedOnCloseReturn)
	}
}

// TestCD2_CleanEOFMarkedAsErrorWhenCtxCancelsDuringClose proves Confirmed Defect CD-2
// when all rows are read cleanly to io.EOF (rows.Err() == nil && rows.Close() == nil)
// and ctx cancels while driver.Rows.Close() is tearing down the cursor.
func TestCD2_CleanEOFMarkedAsErrorWhenCtxCancelsDuringClose(t *testing.T) {
	db, err := sql.Open("repro-hookclose", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	const trials = 20
	var falseErrors int

	for trial := 0; trial < trials; trial++ {
		ctx, cancel := context.WithCancel(context.Background())
		driverCloseHook.Store(func() {
			cancel()
			time.Sleep(time.Millisecond)
		})

		rs, err := db.QueryContext(ctx, "SELECT id FROM items")
		if err != nil {
			t.Fatal(err)
		}
		p := &rowsReadProbe{}
		sql.OtelAttachRead(rs, p)

		var scanned int
		for rs.Next() {
			var id int64
			if err := rs.Scan(&id); err != nil {
				t.Fatal(err)
			}
			scanned++
		}
		rowsErr := rs.Err()
		closeErr := rs.Close()
		cancel()

		if scanned != 2 || rowsErr != nil || closeErr != nil {
			t.Fatalf("unexpected SQL failure: scanned=%d rowsErr=%v closeErr=%v", scanned, rowsErr, closeErr)
		}
		for spin := 0; p.ends.Load() == 0 && spin < 2000; spin++ {
			runtime.Gosched()
		}
		if spanErr, _ := p.endErr.Load().(error); spanErr != nil {
			falseErrors++
		}
	}

	t.Logf("CD-2 clean EOF summary: trials=%d falseErrorSpans=%d (with rows.Err()==nil && rows.Close()==nil)",
		trials, falseErrors)
	if falseErrors > 0 {
		t.Errorf("CD-2 reproduced: %d/%d clean EOF reads (rows.Err()==nil, rows.Close()==nil) recorded span error %v",
			falseErrors, trials, context.Canceled)
	}
}

// TestCD2_QueryRowSuccessMarkedAsErrorWhenCtxCancelsDuringClose proves Confirmed Defect CD-2
// on the QueryRowContext(...).Scan(...) pattern (read 1 row, then explicit Close()), where
// Close() acquires closemu.Lock() before cancellation, returns nil, and yet otelcEndRead
// overwrites nil with *rs.contextDone.Load().
func TestCD2_QueryRowSuccessMarkedAsErrorWhenCtxCancelsDuringClose(t *testing.T) {
	db, err := sql.Open("repro-hookclose", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	const trials = 20
	var falseErrors int

	for trial := 0; trial < trials; trial++ {
		ctx, cancel := context.WithCancel(context.Background())
		driverCloseHook.Store(func() {
			cancel()
			time.Sleep(time.Millisecond)
		})

		rs, err := db.QueryContext(ctx, "SELECT id FROM items")
		if err != nil {
			t.Fatal(err)
		}
		p := &rowsReadProbe{}
		sql.OtelAttachRead(rs, p)

		if !rs.Next() {
			t.Fatal("expected row")
		}
		var id int64
		scanErr := rs.Scan(&id)
		closeErr := rs.Close()
		cancel()

		if id != 1 || scanErr != nil || closeErr != nil {
			t.Fatalf("unexpected SQL failure: id=%d scanErr=%v closeErr=%v", id, scanErr, closeErr)
		}
		for spin := 0; p.ends.Load() == 0 && spin < 2000; spin++ {
			runtime.Gosched()
		}
		if spanErr, _ := p.endErr.Load().(error); spanErr != nil {
			falseErrors++
		}
	}

	t.Logf("CD-2 QueryRow/explicit Close summary: trials=%d falseErrorSpans=%d (with Scan()==nil && Close()==nil)",
		trials, falseErrors)
	if falseErrors > 0 {
		t.Errorf("CD-2 reproduced: %d/%d clean explicit-Close reads (Scan()==nil, Close()==nil) recorded span error %v",
			falseErrors, trials, context.Canceled)
	}
}

// TestNilRowsCloseNestedPanic demonstrates the minor nil-receiver observation:
// (*sql.Rows)(nil).Close() registers defer rs.otelcEndRead(otelcClose) before
// panicking in closemuRUnlockIfHeldByScan, causing a second nested nil-pointer
// panic inside otelcEndRead during stack unwinding.
func TestNilRowsCloseNestedPanic(t *testing.T) {
	var stack string
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				buf := make([]byte, 4096)
				stack = string(buf[:runtime.Stack(buf, false)])
			}
		}()
		var rs *sql.Rows
		_ = rs.Close()
	}()

	if strings.Contains(stack, "otelcEndRead") {
		t.Logf("Observed nested panic inside otelcEndRead on (*sql.Rows)(nil).Close()")
	}
}
