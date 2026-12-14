package rowsspan

// Attempted reports whether the caller has requested a row.
func (r *Read) Attempted() bool { return r.read.Load() }
