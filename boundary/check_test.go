package main

import (
	"context"
	"database/sql"
	_ "go.opentelemetry.io/otelc-contrib/test/shared/testdb"
	"sync/atomic"
	"testing"
	"time"
)

type probe struct {
	asked            atomic.Bool
	n, ends          atomic.Int32
	done             chan error
	entered, release chan struct{}
}

func (p *probe) Attempted() bool { return p.asked.Load() }
func (p *probe) Next()           { p.asked.Store(true) }
func (p *probe) Row() {
	if p.entered != nil {
		close(p.entered)
		<-p.release
	}
	p.n.Add(1)
}
func (p *probe) End(e error) { p.ends.Add(1); p.done <- e }
func TestBoundary(t *testing.T) {
	db, e := sql.Open("testdb", "test")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	for _, mode := range []string{"before", "during", "raw", "rollback", "eof", "unread", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var rows *sql.Rows
			var tx *sql.Tx
			if mode == "rollback" {
				tx, e = db.BeginTx(ctx, nil)
				if e != nil {
					t.Fatal(e)
				}
				rows, e = tx.QueryContext(context.Background(), "SELECT 1")
			} else {
				rows, e = db.QueryContext(ctx, "SELECT 1")
			}
			if e != nil {
				t.Fatal(e)
			}
			p := &probe{done: make(chan error, 3)}
			if mode == "before" {
				rows.Close()
				sql.OtelAttachRead(rows, p)
				if sql.OtelHeld(rows) {
					t.Fatal("retained")
				}
				return
			}
			sql.OtelAttachRead(rows, p)
			switch mode {
			case "during":
				p.entered = make(chan struct{})
				p.release = make(chan struct{})
				next := make(chan bool)
				go func() { next <- rows.Next() }()
				<-p.entered
				cancel()
				close(p.release)
				if !<-next {
					t.Fatal()
				}
			case "unread":
				rows.Close()
			default:
				if !rows.Next() {
					t.Fatal()
				}
				switch mode {
				case "raw":
					var id int
					var b sql.RawBytes
					if rows.Scan(&id, &b) != nil {
						t.Fatal()
					}
					cancel()
					if string(b) != "alice" {
						t.Fatal()
					}
					rows.Close()
				case "rollback":
					if tx.Rollback() != nil {
						t.Fatal()
					}
				case "eof":
					if rows.Next() {
						t.Fatal()
					}
				default:
					cancel()
				}
			}
			select {
			case err := <-p.done:
				if (mode == "cancel" || mode == "rollback" || mode == "during") && err != context.Canceled {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("lost")
			}
			rows.Close()
			if sql.OtelHeld(rows) || p.ends.Load() != 1 || mode != "unread" && p.n.Load() != 1 {
				t.Fatal("lifetime")
			}
		})
	}
}
