package main

import (
	"errors"
	"strings"
	"testing"
)

// The failure screen shows no whole addresses (2026-12-05: a YouTube address filled it).
func TestVideoErrCutsAddresses(t *testing.T) {
	e := errors.New("http://127.0.0.1:48060/r?chunk=1&u=https%3A%2F%2Frr3.googlevideo.com%2Fx" + strings.Repeat("a", 1500) + ": Server returned 5XX Server Error reply")
	got := videoErr(e)
	if got != "the stream: Server returned 5XX Server Error reply" {
		t.Fatalf("%q", got)
	}
}
