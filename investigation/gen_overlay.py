"""Generate a Go toolchain overlay of database/sql/sql.go from ../rows.patch.

Applies ../rows.patch onto an isolated scratch copy under .generated/applied/
(leaving all production/baseline checkouts untouched) and mirrors otelc's
add_struct_fields, add_file (rows_read.go), and inject_code (prepend) rules
onto $(go env GOROOT)/src/database/sql/sql.go.
"""

from __future__ import annotations

import hashlib
import json
import pathlib
import shutil
import subprocess

EXPECTED_PATCH_SHA256 = (
    "05da25eeb563f01277cf35822d456acd9e52d94d01e6f1d638308b5125e74ffd"
)


def main() -> None:
    here = pathlib.Path(__file__).resolve().parent
    patch_path = here.parent / "rows.patch"
    digest = hashlib.sha256(patch_path.read_bytes()).hexdigest()
    if digest != EXPECTED_PATCH_SHA256:
        raise SystemExit(
            f"unexpected rows.patch sha256: got {digest}, want {EXPECTED_PATCH_SHA256}"
        )

    gen_dir = here / ".generated"
    if gen_dir.exists():
        shutil.rmtree(gen_dir)
    applied_dir = gen_dir / "applied"
    applied_dir.mkdir(parents=True)

    baseline_root = here.parent.parent / ".contrib-baseline-validation"
    rel_paths = (
        "instrumentation/database/sql/otelcsql",
        "test/apps/dbclient",
        "test/integration",
    )
    for rel in rel_paths:
        shutil.copytree(baseline_root / rel, applied_dir / rel)

    subprocess.run(
        ["git", "apply", "--whitespace=error", str(patch_path)],
        cwd=applied_dir,
        check=True,
    )

    goroot = subprocess.check_output(["go", "env", "GOROOT"], text=True).strip()
    sql_src = pathlib.Path(goroot) / "src" / "database" / "sql" / "sql.go"
    src_text = sql_src.read_text(encoding="utf-8")

    # 1. Mirror add_struct_fields on sql.Rows.
    target_struct = "type Rows struct {"
    if src_text.count(target_struct) != 1:
        raise SystemExit("expected exactly one 'type Rows struct {' in database/sql/sql.go")
    src_text = src_text.replace(
        target_struct,
        "type Rows struct {\n\totelcNextCalled bool\n\totelcRead any",
        1,
    )

    # 2. Mirror inject_code (prepend to function body) for each raw rule in otelc.yaml.
    otelc_yaml = (
        applied_dir / "instrumentation" / "database" / "sql" / "otelcsql" / "otelc.yaml"
    ).read_text(encoding="utf-8")
    raw_blocks = otelc_yaml.split("raw: |")[1:]
    hooked_methods = ("nextLocked", "Close", "awaitDone", "Next")
    if len(raw_blocks) != len(hooked_methods):
        raise SystemExit(
            f"expected {len(hooked_methods)} raw blocks, got {len(raw_blocks)}"
        )

    for method_name, raw_block in zip(hooked_methods, raw_blocks):
        lines = [line for line in raw_block.splitlines() if line.startswith("          ")]
        injected = "\n".join(lines)
        sig_anchor = f"func (rs *Rows) {method_name}("
        sig_idx = src_text.index(sig_anchor)
        brace_idx = src_text.index("{", sig_idx) + 1
        src_text = src_text[:brace_idx] + "\n" + injected + "\n" + src_text[brace_idx:]

    # 3. Mirror add_file (rows_read.go) and expose a test-only attachment bridge
    # equivalent to rows.go's //go:linkname attachRowsRead -> otelcAttachRowsRead.
    rows_read = (
        applied_dir
        / "instrumentation"
        / "database"
        / "sql"
        / "otelcsql"
        / "rows_read.go"
    ).read_text(encoding="utf-8")
    rows_read_body = rows_read.split('import _ "unsafe"', 1)[1].replace(
        "//go:linkname otelcAttachRowsRead", ""
    )
    src_text += (
        "\n"
        + rows_read_body
        + "\nfunc OtelAttachRead(rs *Rows, r any) { otelcAttachRowsRead(rs, r) }\n"
    )

    overlay_go = gen_dir / "sql_overlay.go"
    overlay_json = gen_dir / "overlay.json"
    overlay_go.write_text(src_text, encoding="utf-8")
    overlay_json.write_text(
        json.dumps({"Replace": {str(sql_src): str(overlay_go)}}, indent=2) + "\n",
        encoding="utf-8",
    )
    print(f"verified rows.patch sha256={digest}")
    print(f"generated overlay: {overlay_json}")


if __name__ == "__main__":
    main()
