package wasm

import (
	"errors"
	"runtime/debug"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCheckLibwasmvm(t *testing.T) {
	built := func(deps ...*debug.Module) *debug.BuildInfo { return &debug.BuildInfo{Deps: deps} }
	wasmvm := &debug.Module{Path: wasmvmModule, Version: "v1.5.9"}
	other := &debug.Module{Path: "github.com/CosmWasm/wasmd", Version: "v0.50.0"}
	loaded := func(v string) func() (string, error) { return func() (string, error) { return v, nil } }

	for _, tc := range []struct {
		name   string
		info   *debug.BuildInfo
		loaded func() (string, error)
		err    string
	}{
		{"the same version", built(other, wasmvm), loaded("1.5.9"), ""},
		{"an older library", built(other, wasmvm), loaded("1.5.0"), "libwasmvm 1.5.0 is loaded, this binary needs 1.5.9"},
		{"a newer library", built(wasmvm), loaded("1.5.10"), "libwasmvm 1.5.10 is loaded, this binary needs 1.5.9"},
		{"unreadable version", built(wasmvm), func() (string, error) { return "", errors.New("no cgo") }, "cannot read the version of libwasmvm"},
		{"replaced module", built(&debug.Module{Path: wasmvmModule, Version: "v1.5.0", Replace: &debug.Module{Path: wasmvmModule, Version: "v1.5.2"}}), loaded("1.5.2"), ""},
		{"replaced by a directory", built(&debug.Module{Path: wasmvmModule, Version: "v1.5.9", Replace: &debug.Module{Path: "../wasmvm"}}), loaded("1.5.0"), ""},
		{"no versions of dependencies", built(), loaded("1.5.0"), ""},
		{"no build info", nil, loaded("1.5.0"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkLibwasmvm(tc.info, tc.loaded)
			if tc.err == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.err)
			}
		})
	}
}
