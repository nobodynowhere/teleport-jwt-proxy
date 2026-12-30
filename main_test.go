package main

import (
	"runtime"
	"testing"
)

func TestVersionInfo(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"0.4.0", "v0.4.0"},
		{"v0.4.0", "v0.4.0"},
		{"dev", "dev"},
	} {
		want := "teleport-jwt-proxy Version: " + tc.want +
			"\nGo Version: " + runtime.Version() +
			"\nGo OS/ARch:  " + runtime.GOOS + " " + runtime.GOARCH
		if got := versionInfo(tc.input); got != want {
			t.Errorf("versionInfo(%q) = %q, want %q", tc.input, got, want)
		}
	}
}
