package main

import (
	"context"
	"database/sql"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

type first struct {
	requested atomic.Bool
	end       chan bool
}

func (p *first) Attempted() bool         { return p.requested.Load() }
func (p *first) Next()                   { p.requested.Store(true) }
func (p *first) Row()                    {}
func (p *first) End(error)               { p.end <- p.requested.Load() }
func TestFirstCanceled(t *testing.T)     { firstCase(t, false) }
func TestFirstCanceledLate(t *testing.T) { firstCase(t, true) }
func firstCase(t *testing.T, late bool) {
	db, _ := sql.Open("testdb", "test")
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rows, e := db.QueryContext(ctx, "SELECT 1")
	if e != nil {
		t.Fatal(e)
	}
	p := &first{end: make(chan bool, 1)}
	if !late {
		sql.OtelAttachRead(rows, p)
	}
	cancel()
	for db.Stats().InUse != 0 {
		runtime.Gosched()
	}
	select {
	case <-p.end:
		t.Fatal("premature")
	default:
	}
	if late {
		sql.OtelAttachRead(rows, p)
	}
	if rows.Next() || rows.Err() != context.Canceled {
		t.Fatal()
	}
	select {
	case read := <-p.end:
		if !read {
			t.Fatal("unread")
		}
	case <-time.After(time.Second):
		t.Fatal("timeout", sql.OtelHeld(rows), p.requested.Load())
	}
	rows.Next()
	rows.Close()
	if sql.OtelHeld(rows) || len(p.end) != 0 {
		t.Fatal("retention or duplicate")
	}
	if !p.requested.Load() {
		t.Fatal("first canceled Next bypassed read marker")
	}
}
