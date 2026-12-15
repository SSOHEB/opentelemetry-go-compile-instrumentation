import pathlib as p,json,subprocess
here=p.Path(__file__).resolve().parent
sql=p.Path('contrib-revised/instrumentation/database/sql/otelcsql')
src=p.Path(subprocess.check_output(['go','env','GOROOT'],text=True).strip())/'src/database/sql/sql.go'
s=src.read_text()
for required in ['func (rs *Rows) nextLocked() (doClose, ok bool)', 'func (rs *Rows) Next() bool','func (rs *Rows) Close() error','func (rs *Rows) awaitDone(', 'rs.closemu.RLock()', 'rs.contextDone.Load()', 'rs.close(ctx.Err())','rs.nextLocked()']:
 assert required in s, required
assert s.count('rows.initContextClose(ctx, txctx)')==3
s=s.replace('type Rows struct {','type Rows struct {\n otelcRead any; otelcNextCalled, otelcHitEOF bool')
for name,raw in zip(['nextLocked','close','Next','eof'],(sql/'otelc.yaml').read_text().split('raw: |')[1:]):
 if name=='eof':
  pos=s.index('rs.hitEOF = true',s.index('func (rs *Rows) Next('))
  s=s[:pos]+'\n'+'\n'.join(x for x in raw.splitlines() if x.startswith('          '))+'\n'+s[pos:]
  continue
 pos=s.index('{',s.index('func (rs *Rows) '+name+'('))+1
 if name=='close': pos=s.index('defer rs.closemu.Unlock()',pos)
 s=s[:pos]+'\n'+'\n'.join(x for x in raw.splitlines() if x.startswith('          '))+'\n'+s[pos:]
s+='\n'+(sql/'rows_read.go').read_text().split('import _ "unsafe"')[1].replace('//go:linkname otelcAttachRowsRead','')
s+='\nfunc OtelAttachRead(rs *Rows,r any){otelcAttachRowsRead(rs,r)}\nfunc OtelHeld(rs *Rows)bool{rs.closemu.Lock(); defer rs.closemu.Unlock();return rs.otelcRead!=nil}\n'
out=here/'overlay.go'
out.write_text(s)
(here/'overlay.json').write_text(json.dumps({'Replace':{str(src):str(out)}}))
