//go:build ignore

package sql

import "io"

type otelRead interface {
	Next()
	Attempted() bool
	Row()
	End(error)
}

func OtelAttachRead(rs *Rows, r otelRead) {
	rs.closemu.Lock()
	defer rs.closemu.Unlock()
	if !rs.closed || rs.contextDone.Load() != nil || rs.lasterr != nil {
		rs.otelcRead = r
	}
}

func (rs *Rows) otelFinishRead(auto, attempt bool) {
	rs.closemu.Lock()
	r, _ := rs.otelcRead.(otelRead)
	if r == nil || (auto && !r.Attempted()) || (attempt && ((!rs.closed && rs.contextDone.Load() == nil) || r.Attempted())) {
		rs.closemu.Unlock()
		return
	}
	if attempt {
		r.Next()
	}
	rs.otelcRead = nil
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
