//go:build ignore

package sql

import "io"

type otelRead interface {
	Next()
	Row()
	End(error)
}

func (rs *Rows) OtelAttachRead(r any) {
	rs.closemu.Lock()
	defer rs.closemu.Unlock()
	if !rs.closed {
		rs.OtelcRead = r
	}
}

func (rs *Rows) otelFinishRead() {
	rs.closemu.Lock()
	r, _ := rs.OtelcRead.(otelRead)
	if r == nil {
		rs.closemu.Unlock()
		return
	}
	rs.OtelcRead = nil
	err := rs.lasterr
	if err == io.EOF {
		err = nil
	}
	if e := rs.contextDone.Load(); e != nil {
		err = *e
	}
	rs.closemu.Unlock()
	defer func() { recover() }()
	r.End(err)
}
