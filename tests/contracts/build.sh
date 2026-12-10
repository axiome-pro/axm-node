#!/bin/sh
# Builds the test contract of the node, axm-probe, into app/testdata/axm_probe.wasm.gz. Needs cargo with the wasm32-unknown-unknown target and
# wasm-opt (binaryen); the build of axm-probe downloads cosmwasm-std from crates.io the first time.
#
# CosmWasm 2.x refuses bulk memory operations, and Rust emits them since 1.87. Contracts for a network are built
# with cosmwasm/optimizer, whose toolchain predates that. Here the contract is compiled for the MVP CPU, which
# leaves the few memory.copy and memory.fill of the precompiled std; lower_bulk_memory replaces them with loops, and
# wasm-opt lowers the sign extension operators and writes MVP bytecode.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
out=$here/../../app/testdata
mkdir -p "$out"

lower_bulk_memory() { # lower_bulk_memory <in.wasm> <out.wasm>
	wat=$(mktemp)
	wasm-opt --all-features "$1" --print -o /dev/null >"$wat"
	# the folded text of binaryen keeps the operands of an instruction inside its parentheses, in the order of the
	# parameters of the functions below
	sed -i -e 's/(memory\.copy$/(call $axm_memmove/' -e 's/(memory\.fill$/(call $axm_memset/' "$wat"
	if grep -q '(memory\.\(copy\|fill\|init\)\|(data\.drop' "$wat"; then
		echo "bulk memory operations left in $1" >&2
		exit 1
	fi
	# the closing parenthesis of the module is the last line
	sed -i '$ d' "$wat"
	cat >>"$wat" <<'WAT'
 (func $axm_memmove (param $d i32) (param $s i32) (param $n i32)
  (if (i32.lt_u (local.get $d) (local.get $s))
   (then
    (block $done
     (loop $next
      (br_if $done (i32.eqz (local.get $n)))
      (i32.store8 (local.get $d) (i32.load8_u (local.get $s)))
      (local.set $d (i32.add (local.get $d) (i32.const 1)))
      (local.set $s (i32.add (local.get $s) (i32.const 1)))
      (local.set $n (i32.sub (local.get $n) (i32.const 1)))
      (br $next))))
   (else
    (block $done
     (loop $next
      (br_if $done (i32.eqz (local.get $n)))
      (local.set $n (i32.sub (local.get $n) (i32.const 1)))
      (i32.store8 (i32.add (local.get $d) (local.get $n)) (i32.load8_u (i32.add (local.get $s) (local.get $n))))
      (br $next))))))
 (func $axm_memset (param $d i32) (param $v i32) (param $n i32)
  (block $done
   (loop $next
    (br_if $done (i32.eqz (local.get $n)))
    (local.set $n (i32.sub (local.get $n) (i32.const 1)))
    (i32.store8 (i32.add (local.get $d) (local.get $n)) (local.get $v))
    (br $next))))
)
WAT
	wasm-opt --all-features "$wat" --signext-lowering -Os -aimfs 0 -fimfs 0 -ocimfs 0 -o "$wat.wasm"
	# fails if anything but MVP instructions is left
	wasm-opt --mvp-features "$wat.wasm" --strip-debug --strip-producers -o "$2"
	# the text form drops custom sections: cw_migrate_version, which tells the chain the migrate version of the code
	python3 -I - "$1" "$2" <<'PY'
import sys

def sections(data):
    pos = 8
    while pos < len(data):
        start, kind, size, shift = pos, data[pos], 0, 0
        pos += 1
        while True:
            byte = data[pos]
            pos += 1
            size |= (byte & 0x7F) << shift
            shift += 7
            if byte < 0x80:
                break
        yield kind, data[pos:pos + size], data[start:pos + size]
        pos += size

source, target = open(sys.argv[1], "rb").read(), open(sys.argv[2], "rb").read()
kept = b"".join(raw for kind, body, raw in sections(source) if kind == 0 and body[1:1 + body[0]].startswith(b"cw_"))
if not kept:
    sys.exit("no cw_ custom section in " + sys.argv[1])
open(sys.argv[2], "wb").write(target + kept)
PY
	rm -f "$wat" "$wat.wasm"
}

# panic messages carry source paths: without the directories of this machine, so the file is the same everywhere
flags="-C target-cpu=mvp --remap-path-prefix=${CARGO_HOME:-$HOME/.cargo}=/cargo --remap-path-prefix=$here=/contracts"
flags="$flags --remap-path-prefix=$(rustc --print sysroot)=/rust"
(cd "$here/axm-probe" && RUSTFLAGS="$flags" cargo build --release --locked --target wasm32-unknown-unknown)
wasm=$(mktemp)
lower_bulk_memory "$here/axm-probe/target/wasm32-unknown-unknown/release/axm_probe.wasm" "$wasm"
# wasmd takes gzipped code as it is
gzip -n -9 -c "$wasm" >"$out/axm_probe.wasm.gz"
echo "axm_probe.wasm: $(sha256sum <"$wasm" | cut -d' ' -f1), $(wc -c <"$wasm") bytes, $(wc -c <"$out/axm_probe.wasm.gz") gzipped"
rm -f "$wasm"
