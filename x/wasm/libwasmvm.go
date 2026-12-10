package wasm

import (
	"fmt"
	"runtime/debug"
	"strings"
)

const wasmvmModule = "github.com/CosmWasm/wasmvm/v2"

// checkLibwasmvm refuses a libwasmvm other than the one of the wasmvm module the
// binary is built with.
//
// Release binaries load the library from /lib, so after an upgrade of wasmvm the
// node still starts with the old library if the operator did not replace it. The
// library computes the gas of contracts, and its versions price it differently
// (wasmvm 1.5.9 against 1.5.0, CWA-2024-004), so such a node leaves consensus on
// the first contract transaction; the Go side of a newer wasmvm also calls the
// library with arguments an older one does not take.
//
// info is the build info of the binary, loaded reads the version of the library.
// Test binaries carry no versions of their dependencies: then there is nothing
// to compare with, as with a wasmvm replaced by a local directory.
func checkLibwasmvm(info *debug.BuildInfo, loaded func() (string, error)) error {
	want := requiredLibwasmvm(info)
	if want == "" {
		return nil
	}
	got, err := loaded()
	if err != nil {
		return fmt.Errorf("cannot read the version of libwasmvm: %w", err)
	}
	if got != want {
		return fmt.Errorf("libwasmvm %s is loaded, this binary needs %s: install libwasmvm %s "+
			"(release binaries load /lib/libwasmvm.x86_64.so); with another version the node computes "+
			"other gas for contracts and leaves consensus", got, want, want)
	}
	return nil
}

// requiredLibwasmvm is the version of the wasmvm module in info, without the "v".
func requiredLibwasmvm(info *debug.BuildInfo) string {
	if info == nil {
		return ""
	}
	for _, dep := range info.Deps {
		if dep.Path != wasmvmModule {
			continue
		}
		if dep.Replace != nil {
			dep = dep.Replace
		}
		return strings.TrimPrefix(dep.Version, "v")
	}
	return ""
}
