package rowsspan

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestPublishRace(t *testing.T) {
	for i := 0; i < 100; i++ {
		sr, tr := setup(t)
		r := Pending()
		start := time.Now()
		if !r.BeginNext() {
			t.Fatal("begin")
		}
		var w sync.WaitGroup
		gate := make(chan struct{})
		for _, fn := range []func(){func() { r.Publish(context.Background(), tr, "rows", start) }, func() { r.End(context.Canceled) }, func() { r.End(nil) }, func() { r.FinishNext(true) }} {
			w.Add(1)
			go func() { defer w.Done(); <-gate; fn() }()
		}
		close(gate)
		w.Wait()
		if len(sr.Ended()) != 1 || attrs(sr.Ended()[0])["db.response.returned_rows"].AsInt64() != 1 || r.ctx != nil || r.err != nil || r.tracer != nil || r.BeginNext() {
			t.Fatal("termination")
		}
	}
}
