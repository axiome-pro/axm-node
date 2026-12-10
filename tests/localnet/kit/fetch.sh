#!/usr/bin/env bash
# fetch.sh [options]: downloads the binaries and the test contract the harness needs into bin/ and checks their sha256.
#   ./fetch.sh                     the release builds that fit the glibc of this machine, libwasmvm, the test contract
#   ./fetch.sh --build all         both release builds: default (glibc 2.34+) and glibc2.31 (Ubuntu 20.04)
#   ./fetch.sh --ibc               also rly, hermes and osmosisd (S29, S34, S35)
#   ./fetch.sh --js                also the CosmJS packages of S32 (npm ci, needs node and npm)
#   ./fetch.sh --from <dir>        no network: take the files from a directory, by the names of the table below
#   ./fetch.sh --base-url <url>    take every file from <url>/<name> (a mirror of bin/dl) instead of its source
# A file that is already there with the right hash is not fetched again. A file with another hash is refused and
# removed, and the script exits with 1. Nothing is installed outside bin/: the wrappers bin/axmd-* point the
# binaries to their own libwasmvm.
set -uo pipefail
. "$(dirname "$0")/env.sh"

CDN=https://axiome.fra1.cdn.digitaloceanspaces.com/axmd
GH=https://github.com
WASMD_RAW=https://raw.githubusercontent.com/CosmWasm/wasmd/v0.60.11/x/wasm/keeper/testdata

# group, name (in bin/dl and in a mirror), sha256, source. Groups: new-<build> and old-<build> are the release
# binaries of v2.3.0 and v2.2.1 for a build, lib and wasm are always fetched, ibc with --ibc. A source
# "archive:<name>:<member>" is a file extracted from a fetched archive into bin/.
# hackatom, from the testdata of the wasmd version in go.mod, is the contract the harness stores (the load and the
# scenarios).
TABLE="
new-default    axmd-linux-amd64-2.3.0                 dca2355e1e6cb1fd636523325a8010be99c3fb8fad63ed6a509685dd03653bd9 $CDN/axmd-linux-amd64-2.3.0
new-glibc2.31  axmd-linux-amd64-2.3.0-glibc2.31       f0dc1525845a484da48ee962b6b83f2277bf1eb69f74faa35999fa8f948d884b $CDN/axmd-linux-amd64-2.3.0-glibc2.31
old-default    axmd-linux-amd64-2.2.1                 f9c265ff378cafca146ee083c03e7be8573c09ac4df66671ca665d732bbb44aa $CDN/axmd-linux-amd64-2.2.1
old-glibc2.31  axmd-linux-amd64-2.2.1-glibc2.3.2      191a6fa88a8152a9c79edff7d8ad66e948ce5f1acfd0cdf765197873f1101ea3 $CDN/axmd-linux-amd64-2.2.1-glibc2.3.2
lib            libwasmvm.x86_64.so-2.3.7              359d90f8f3bc06793f634566b8c0f784b4ce50e1bf6a2f66dd0388dc6ba4f59f $CDN/libwasmvm.x86_64.so-2.3.7
lib            libwasmvm.x86_64.so-1.5.0              372c4fe957549939d1b2f6368628e38c9abfa85b9b93cfc5eeebbeaa3a2ababf $GH/CosmWasm/wasmvm/releases/download/v1.5.0/libwasmvm.x86_64.so
wasm           wasmd/hackatom.wasm                    3f4cd47c39c57fe1733fb41ed176eebd9d5c67baf5df8a1eeda1455e758f8514 $WASMD_RAW/hackatom.wasm
ibc            Cosmos.Relayer_2.5.2_linux_amd64.tar.gz ea4d1c6770b7f24c41f09e3b33a8c1d1da6acfc46cebe1f6d1d110f976304cc6 $GH/cosmos/relayer/releases/download/v2.5.2/Cosmos.Relayer_2.5.2_linux_amd64.tar.gz
ibc            rly                                    d95cbdbb35c19d7870b623424d6013e11c2b9087f289887a858ba054f4fa3750 archive:Cosmos.Relayer_2.5.2_linux_amd64.tar.gz:*/rly
ibc            hermes-v1.13.2-x86_64-unknown-linux-gnu.tar.gz 795c4a218d285470953865d7daafaefd4540b2a5a01ba4ddd4aa021d6811d91a $GH/informalsystems/hermes/releases/download/v1.13.2/hermes-v1.13.2-x86_64-unknown-linux-gnu.tar.gz
ibc            hermes                                 78517df9c9778db230abe9ba41100a89a2d855ee49e6ef9aeafa55d6947d3245 archive:hermes-v1.13.2-x86_64-unknown-linux-gnu.tar.gz:hermes
ibc            osmosisd-32.0.1-linux-amd64            31e32c18374016f7a703a306eb5552e9106460273c94cfaee60a8f38eee33a95 $GH/osmosis-labs/osmosis/releases/download/v32.0.1/osmosisd-32.0.1-linux-amd64
"

# more rows of the same form, for scenarios of your own in ../extra
for t in "$HARNESS"/extra/*.table; do
	[ -f "$t" ] && TABLE+=$(grep -v '^#' "$t")$'\n'
done

builds=$(host_build) ibc=0 js=0 from= base=
while [ $# -gt 0 ]; do
	case $1 in
	--build) builds=${2:?--build default|glibc2.31|all}; shift ;;
	--ibc) ibc=1 ;;
	--js) js=1 ;;
	--from) from=${2:?--from <dir>}; shift ;;
	--base-url) base=${2:?--base-url <url>}; base=${base%/}; shift ;;
	-h | --help) sed -n '2,11p' "$0"; exit 0 ;;
	*) echo "unknown option $1" >&2; sed -n '2,11p' "$0" >&2; exit 1 ;;
	esac
	shift
done
case $builds in default | glibc2.31) ;; all) builds="default glibc2.31" ;; *) echo "--build: default, glibc2.31 or all" >&2; exit 1 ;; esac
[ -z "$from" ] || [ -d "$from" ] || { echo "--from $from: not a directory" >&2; exit 1; }
for c in curl sha256sum tar; do command -v $c >/dev/null || { echo "$c not found" >&2; exit 1; }; done

DL=$KIT/bin/dl
# a progress bar on a terminal, nothing but errors in a log
progress=-sS
[ -t 2 ] && progress=--progress-bar
mkdir -p "$DL"
# what an interrupted extraction left
rm -rf "$KIT/bin"/.x.*
failed=0

sha() { sha256sum "$1" | cut -c1-64; }
# refuse <file> <want> <what>: a file with another hash goes away, it is never run or used
refuse() {
	echo "REFUSED $3: sha256 $(sha "$1"), expected $2" >&2
	rm -f "$1"
	failed=1
}

# get <name> <sha256> <url>: bin/dl/<name>, unless it is there with the right hash
get() {
	local name=$1 want=$2 url=$3 f=$DL/$1 part src
	if [ -f "$f" ]; then
		[ "$(sha "$f")" = "$want" ] && { echo "ok       $name"; return 0; }
		echo "$name: the file in bin/dl has another sha256, fetching it again" >&2
		rm -f "$f"
	fi
	mkdir -p "$(dirname "$f")"
	part=$f.part
	rm -f "$part"
	if [ -n "$from" ]; then
		src=$from/$name
		[ -f "$src" ] || { echo "MISSING  $name: no $src" >&2; failed=1; return 1; }
		cp "$src" "$part" || { failed=1; return 1; }
	else
		[ -n "$base" ] && url=$base/$name
		echo "fetch    $name <- $url"
		# a download that stalls (a broken route, a path MTU hole) fails instead of hanging
		curl -fL --retry 3 --connect-timeout 30 --speed-limit 1024 --speed-time 60 $progress -o "$part" "$url" || { echo "FAILED   $name: $url" >&2; rm -f "$part"; failed=1; return 1; }
	fi
	[ "$(sha "$part")" = "$want" ] || { refuse "$part" "$want" "$name"; return 1; }
	mv "$part" "$f"
	echo "ok       $name (new)"
}

# extract <name> <sha256> <archive> <member>: bin/<name> from an archive in bin/dl
extract() {
	local name=$1 want=$2 archive=$3 member=$4 f=$KIT/bin/$1 tmp got
	[ -f "$f" ] && [ "$(sha "$f")" = "$want" ] && { echo "ok       $name"; return 0; }
	rm -f "$f"
	[ -f "$DL/$archive" ] || { echo "MISSING  $name: no $archive in bin/dl" >&2; failed=1; return 1; }
	tmp=$(mktemp -d "$KIT/bin/.x.XXXXXX")
	tar -xzf "$DL/$archive" -C "$tmp" --no-same-owner --wildcards "$member" 2>/dev/null
	got=$(find "$tmp" -type f -path "$tmp/$member" | head -n 1)
	if [ -z "$got" ]; then
		echo "MISSING  $name: no $member in $archive" >&2
		failed=1
	elif [ "$(sha "$got")" = "$want" ]; then
		mv "$got" "$f"
		echo "ok       $name (from $archive)"
	else
		refuse "$got" "$want" "$name in $archive"
	fi
	rm -rf "$tmp"
}

want_group() {
	local b
	case $1 in lib | wasm) return 0 ;; ibc) [ $ibc = 1 ]; return ;; esac
	for b in $builds; do [ "$1" = "new-$b" ] || [ "$1" = "old-$b" ] && return 0; done
	return 1
}

while read -r group name hash src; do
	[ -n "$group" ] && want_group "$group" || continue
	case $src in
	archive:*) src=${src#archive:}; extract "$name" "$hash" "${src%%:*}" "${src#*:}" ;;
	*) get "$name" "$hash" "$src" ;;
	esac
done <<<"$TABLE"

# wrapper <file> <binary in bin/dl> <libwasmvm dir> <comment>: runs the binary with its own libwasmvm, whatever is in /lib
wrapper() {
	printf '#!/bin/sh\n# %s\nd=$(dirname "$(readlink -f "$0")")\nLD_LIBRARY_PATH=$d/%s exec "$d/dl/%s" "$@"\n' "$4" "$3" "$2" >"$KIT/bin/$1"
	chmod +x "$KIT/bin/$1" "$DL/$2"
}
# the release binaries look for libwasmvm.x86_64.so; each version gets a directory of its own
for v in 2.3.7 1.5.0; do
	[ -f "$DL/libwasmvm.x86_64.so-$v" ] || continue
	mkdir -p "$KIT/bin/libwasmvm-$v"
	ln -sfn "../dl/libwasmvm.x86_64.so-$v" "$KIT/bin/libwasmvm-$v/libwasmvm.x86_64.so"
done
[ -f "$DL/axmd-linux-amd64-2.3.0" ] &&
	wrapper axmd-new-default axmd-linux-amd64-2.3.0 libwasmvm-2.3.7 "v2.3.0, the release build for glibc 2.34 or later, with libwasmvm 2.3.7"
[ -f "$DL/axmd-linux-amd64-2.3.0-glibc2.31" ] &&
	wrapper axmd-new-glibc2.31 axmd-linux-amd64-2.3.0-glibc2.31 libwasmvm-2.3.7 "v2.3.0, the release build for glibc 2.31 (Ubuntu 20.04), with libwasmvm 2.3.7"
[ -f "$DL/axmd-linux-amd64-2.2.1" ] &&
	wrapper axmd-old-default axmd-linux-amd64-2.2.1 libwasmvm-1.5.0 "v2.2.1, the release binary of axiome-1 for glibc 2.34 or later, with libwasmvm 1.5.0"
[ -f "$DL/axmd-linux-amd64-2.2.1-glibc2.3.2" ] &&
	wrapper axmd-old-glibc2.31 axmd-linux-amd64-2.2.1-glibc2.3.2 libwasmvm-1.5.0 "v2.2.1, the release binary of axiome-1 for older glibc, with libwasmvm 1.5.0"
if [ -f "$DL/osmosisd-32.0.1-linux-amd64" ]; then
	chmod +x "$DL/osmosisd-32.0.1-linux-amd64"
	ln -sfn dl/osmosisd-32.0.1-linux-amd64 "$KIT/bin/osmosisd"
fi

if [ $js = 1 ]; then
	# the packages of jscheck/sign.cjs, pinned with their integrity hashes by the lock file; no install scripts run
	if ! command -v npm >/dev/null || ! command -v node >/dev/null; then
		echo "FAILED   --js needs node and npm" >&2
		failed=1
	elif cmp -s "$HARNESS/jscheck/package-lock.json" "$KIT/bin/js/package-lock.json" &&
		[ -f "$KIT/bin/js/node_modules/.package-lock.json" ]; then
		echo "ok       CosmJS in bin/js/node_modules"
	else
		mkdir -p "$KIT/bin/js"
		cp "$HARNESS/jscheck/package.json" "$HARNESS/jscheck/package-lock.json" "$KIT/bin/js/"
		if (cd "$KIT/bin/js" && npm ci --ignore-scripts --no-audit --no-fund --loglevel=error); then
			echo "ok       CosmJS in bin/js/node_modules"
		else
			echo "FAILED   npm ci in bin/js" >&2
			failed=1
		fi
	fi
fi

# what is in bin/: the versions the binaries report and the hashes, for a report of a run.
# v2.2.1 creates ./data wherever it runs, even for `version`: ask from a directory that goes away
vdir=$(mktemp -d "$KIT/bin/.x.XXXXXX")
{
	echo "fetched  $(date '+%F %T'), host $(host_glibc | sed 's/^/glibc /')"
	echo
	for w in axmd-new-default axmd-new-glibc2.31 axmd-old-default axmd-old-glibc2.31; do
		[ -x "$KIT/bin/$w" ] || continue
		r=$(sed -n 's/.*"$d\/dl\/\([^"]*\)".*/\1/p' "$KIT/bin/$w")
		printf '%-20s %-8s %s  %s\n' "$w" "$(cd "$vdir" && "$KIT/bin/$w" version 2>/dev/null || echo '?')" "$(sha "$DL/$r")" "$r"
	done
	for v in 2.3.7 1.5.0; do
		[ -f "$DL/libwasmvm.x86_64.so-$v" ] && printf '%-20s %-8s %s\n' "libwasmvm-$v" "$v" "$(sha "$DL/libwasmvm.x86_64.so-$v")"
	done
	for b in rly:v2.5.2 hermes:v1.13.2 osmosisd:v32.0.1; do
		[ -f "$KIT/bin/${b%:*}" ] && printf '%-20s %-8s %s\n' "${b%:*}" "${b#*:}" "$(sha "$(readlink -f "$KIT/bin/${b%:*}")")"
	done
	[ -d "$KIT/bin/js/node_modules/@cosmjs/stargate" ] &&
		printf '%-20s %-8s\n' "@cosmjs/stargate" "$(sed -n 's/.*"version": *"\([^"]*\)".*/\1/p' "$KIT/bin/js/node_modules/@cosmjs/stargate/package.json")"
} >"$KIT/bin/VERSIONS.txt"
rm -rf "$vdir"
echo
cat "$KIT/bin/VERSIONS.txt"
if [ -x "$KIT/bin/hermes" ] && ! "$KIT/bin/hermes" version >/dev/null 2>&1; then
	echo
	echo "note: hermes $( "$KIT/bin/hermes" version 2>&1 | sed -n 's/.*\(GLIBC_[0-9.]*\).*/needs \1/p' | head -n 1) and does not start here: the runs skip S34 and S35 (S29, with rly, runs)"
fi
[ $failed = 0 ] || { echo; echo "fetch.sh: some files were refused or are missing, see above" >&2; exit 1; }
