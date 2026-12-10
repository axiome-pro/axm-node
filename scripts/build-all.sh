#!/usr/bin/env sh
# Release build inside a container (make build-all, make build-all-ff):
#
#   build-all.sh <variant>
#
# The binary goes to builds/<variant>/axmd; only that directory is replaced, the
# other builds in builds/ (such as the old release the localnet tests run) stay.
# The variant names the platform: linux_amd64 is built in the golang image
# (Debian bookworm), linux_amd64-glibc2.31 in ubuntu:20.04 for Ubuntu 20.04 (the
# Debian with glibc 2.31, bullseye, is out of support and its packages are gone).
# That image has no Go, so GO_VERSION and GO_SHA256 name the release to install
# from go.dev. libwasmvm v2.3 needs glibc 2.30.
set -eu

variant=${1:?usage: build-all.sh <variant>}

export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y git make gcc ${GO_VERSION:+curl ca-certificates}
if [ -n "${GO_VERSION:-}" ]; then
  curl -fsSL -o /tmp/go.tar.gz "https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz"
  echo "${GO_SHA256:?GO_SHA256 is required with GO_VERSION}  /tmp/go.tar.gz" | sha256sum -c -
  tar -C /usr/local -xzf /tmp/go.tar.gz
  PATH=/usr/local/go/bin:$PATH
  export PATH
fi
go version

git config --global --add safe.directory /axm-node
cd /axm-node
out=builds/$variant
rm -rf "$out"
mkdir -p "$out"
# wasmvm asks the linker for an rpath to its directory in the module cache of
# this container: a path of the build machine in the binary, and a directory
# another library would be loaded from before /lib. Removing the tag afterwards
# (patchelf, chrpath) leaves the path in the string table, so the compiler
# driver runs through a wrapper that drops the option. A release binary loads
# /lib/libwasmvm.x86_64.so.
cat >/usr/local/bin/cc-no-rpath <<'EOF'
#!/bin/sh
for a in "$@"; do
  shift
  case $a in -Wl,-rpath,*) ;; *) set -- "$@" "$a" ;; esac
done
exec gcc "$@"
EOF
chmod 755 /usr/local/bin/cc-no-rpath
CC=cc-no-rpath CGO_ENABLED=1 GOOS=linux GOARCH=amd64 GOFLAGS="-trimpath -o=$out/" make build
if readelf -d "$out/axmd" | grep -Eq 'RPATH|RUNPATH'; then
  echo "an rpath is left in $out/axmd" >&2
  exit 1
fi
for dir in "$(go env GOMODCACHE)" "$(go env GOROOT)"; do
  if grep -qF "$dir/" "$out/axmd"; then
    echo "$out/axmd names $dir, a path of the build machine" >&2
    exit 1
  fi
done
echo "built $out/axmd, needs glibc $(objdump -T "$out/axmd" 2>/dev/null | grep -o 'GLIBC_[0-9.]*' | sort -uV | tail -1)"
