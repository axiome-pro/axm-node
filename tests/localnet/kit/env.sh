# Settings of the kit, sourced by its scripts. Every variable can be set in the environment instead.
# shellcheck shell=bash

KIT=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)
# the harness this kit drives: the directory above it
HARNESS=$(cd "$KIT/.." && pwd -P)

# where the runs live: one directory per run. A fork run (G4, F2) takes up to 45 GB; not on tmpfs
RUNS_DIR=${RUNS_DIR:-$KIT/runs}
# an export of mainnet axiome-1 made by v2.2.1, for G4, F2 and `devnet.sh fork` (README.md, "Rehearsal on a
# mainnet export"). No default: a few hundred MB of the data of the members of the network
FORK_EXPORT=${FORK_EXPORT:-}
# a node_modules with the CosmJS packages of jscheck/package.json for S32, made by fetch.sh --js
JS_MODULES=${JS_MODULES:-$KIT/bin/js/node_modules}
# the name of the upgrade plan with which S12 halts the old network before the move through an export
FORK_PLAN=${FORK_PLAN:-2.3.0-fork}
# runs matrix.sh keeps going at once; each one holds about 4 GB of memory and one to two cores on average (a fork of
# a mainnet export more; README.md, "Requirements")
JOBS=${JOBS:-2}
# the binary of S28, built from this checkout by build-next.sh (needs Go); without it S28 is skipped
NEXT_BIN_KIT=$KIT/bin/next/bin/axmd-next

# host_glibc: the version of the glibc of this machine, e.g. 2.35
host_glibc() {
	getconf GNU_LIBC_VERSION 2>/dev/null | awk '{print $2}' | grep . ||
		ldd --version 2>/dev/null | head -1 | grep -oE '[0-9]+\.[0-9]+$'
}
# host_build: the release build that runs here: default needs glibc 2.34 or later, glibc2.31 runs on 2.31 too
host_build() {
	local v
	v=$(host_glibc)
	if [ -n "$v" ] && [ "$(printf '%s\n2.34\n' "$v" | sort -V | head -1)" = 2.34 ]; then echo default; else echo glibc2.31; fi
}
# default_port <variant>: 500 ports per run, all below 32768 (the ephemeral ports of Linux begin there)
default_port() {
	case $1 in G1) echo 28000 ;; G2) echo 28500 ;; G3) echo 29000 ;; G4) echo 29500 ;; F1) echo 30000 ;; F2) echo 30500 ;; DEV) echo 31000 ;; esac
}

# run_dir <run>: G1 → $RUNS_DIR/g1, F2-b → $RUNS_DIR/f2-b
run_dir() { echo "$RUNS_DIR/$(echo "$1" | tr 'A-Z' 'a-z')"; }
# run_variant_of <run>: F2-b → F2, dev → DEV
run_variant_of() { echo "${1%%-*}" | tr 'a-z' 'A-Z'; }
saved() { [ -f "$1/kit.env" ] && grep -E "^$2=" "$1/kit.env" | tail -n 1 | cut -d= -f2-; }

# no_export <what>: G4, F2 and a devnet on mainnet state need FORK_EXPORT
no_export() {
	cat >&2 <<EOF
$1 needs an export of mainnet axiome-1: set FORK_EXPORT to the file.
Make it with v2.2.1 on a node that is stopped and is not your validator (a non-validator node, or a copy of
its data):  axmd export --home <home> --output-document export.json   (README.md, "Rehearsal on a mainnet export")
EOF
}

# kit_env <run>: the environment of the harness for one run. The build and the port base are taken from BUILD and
# PORT_BASE, else from what the run was started with, else the build that fits this machine and the port of the variant
kit_env() {
	local run=$1 v dir build port
	v=$(run_variant_of "$run")
	case $v in G1 | G2 | G3 | G4 | F1 | F2 | DEV) ;; *) echo "unknown run $run: G1..G4, F1, F2, with an optional -suffix" >&2; return 1 ;; esac
	dir=$(run_dir "$run")
	build=${BUILD:-$(saved "$dir" BUILD)}
	build=${build:-$(host_build)}
	port=${PORT_BASE:-$(saved "$dir" PORT_BASE)}
	port=${port:-$(default_port "$v")}
	case $build in default | glibc2.31) ;; *) echo "BUILD=$build: default or glibc2.31" >&2; return 1 ;; esac
	[ -x "$KIT/bin/axmd-new-$build" ] && [ -x "$KIT/bin/axmd-old-$build" ] ||
		{ echo "no build $build in bin/: ./fetch.sh$([ "$build" = "$(host_build)" ] || echo ' --build all')" >&2; return 1; }
	[ -d "$KIT/bin/dl/wasmd" ] || { echo "no test contract in bin/dl: ./fetch.sh" >&2; return 1; }
	export LOCALNET_DIR=$dir PORT_BASE=$port FORK_PLAN FORK_EXPORT
	export OLD_BIN=$KIT/bin/axmd-old-$build NEW_BIN=$KIT/bin/axmd-new-$build
	export WASM_TESTDATA=$KIT/bin/dl
	unset MIXED_BIN RLY HERMES OSMOSISD NEXT_BIN
	# without NEXT_BIN the harness looks for a build in the directory of the run, which a kit run does not have
	[ -x "$NEXT_BIN_KIT" ] && export NEXT_BIN=$NEXT_BIN_KIT
	[ -x "$KIT/bin/rly" ] && export RLY=$KIT/bin/rly
	# the release of hermes needs glibc 2.38: where it does not start, its scenarios (S34, S35) are skipped
	[ -x "$KIT/bin/hermes" ] && "$KIT/bin/hermes" version >/dev/null 2>&1 && export HERMES=$KIT/bin/hermes
	[ -x "$KIT/bin/osmosisd" ] && export OSMOSISD=$KIT/bin/osmosisd
	if [ -d "$JS_MODULES/@cosmjs/stargate" ] && command -v node >/dev/null; then export JS_MODULES; else unset JS_MODULES; fi
	KIT_RUN=$run KIT_VARIANT=$v KIT_BUILD=$build
}
