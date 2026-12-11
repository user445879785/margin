package main

import "testing"

func TestDefaultGatewayParses(t *testing.T) {
	// whatever this machine has, the answer is "" or a dotted address, and it never panics
	if gw := defaultGateway(); gw != "" && len(gw) < 7 {
		t.Fatalf("odd gateway %q", gw)
	}
}
