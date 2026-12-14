import pathlib as p,json,subprocess
here=p.Path(__file__).resolve().parent
src=p.Path(subprocess.check_output(['go','env','GOROOT'],text=True).strip())/'src/database/sql/sql.go'
s=src.read_text()
s=s.replace('type Rows struct {','type Rows struct {\n OtelcRead any')
for name,raw in zip(['nextLocked','close'],(here/'otelc.yaml').read_text().split('raw: |')[1:]):
 pos=s.index('{',s.index('func (rs *Rows) '+name+'('))+1
 s=s[:pos]+raw.split('\nfinish_close:')[0]+'\n'+s[pos:]
s+='\n'+(here/'boundary.go').read_text().split('import "io"')[1]
out=here/'overlay.go'
out.write_text(s)
(here/'overlay.json').write_text(json.dumps({'Replace':{str(src):str(out)}}))
