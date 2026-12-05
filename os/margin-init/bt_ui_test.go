package main

import (
	"io"
	"strings"
	"testing"
)

// The pane's reading of the helper's lines, and its commands back (a fake helper).
func TestBluetoothEvents(t *testing.T) {
	c := testConsole(t)
	pr, pw := io.Pipe()
	got := make(chan string, 16)
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := pr.Read(buf)
			if err != nil {
				return
			}
			for _, l := range strings.Split(strings.TrimSpace(string(buf[:n])), "\n") {
				got <- l
			}
		}
	}()
	p := &btProc{in: pw, lines: make(chan string)}
	bt.Lock()
	bt.p, bt.on, bt.devs, bt.pending, bt.conn, bt.held = p, true, nil, "", "", true
	bt.Unlock()
	defer func() { bt.Lock(); bt.p, bt.on, bt.held = nil, false, false; bt.Unlock() }()

	c.btEvent(p, "ready")
	if l := <-got; l != "enable" {
		t.Fatalf("after ready: %q", l)
	}
	c.btEvent(p, "state 1")
	if l := <-got; l != "scan" {
		t.Fatalf("after state 1: %q", l)
	}
	c.btEvent(p, "found 11:22:33:44:55:66 240404 -50 Soundcore K20i")
	c.btEvent(p, "found AA:BB:CC:DD:EE:FF 0 0 -")
	c.btEvent(p, "found 11:22:33:44:55:66 0 0 -") // the same device again keeps its name
	v := btSnapshot()
	if len(v.devs) != 2 || v.devs[0].name != "Soundcore K20i" || v.devs[1].name != "" {
		t.Fatalf("devices: %+v", v.devs)
	}

	drawMu.Lock()
	c.mode, c.setPane = modeSettings, "bluetooth"
	c.btTap("bt:dev:0")
	drawMu.Unlock()
	if l := <-got; l != "stop" {
		t.Fatalf("tap: %q", l)
	}
	if l := <-got; l != "bond 11:22:33:44:55:66" {
		t.Fatalf("tap: %q", l)
	}
	c.btEvent(p, "bond 11:22:33:44:55:66 2")
	if l := <-got; l != "connect 11:22:33:44:55:66" {
		t.Fatalf("after bond: %q", l)
	}
	c.btEvent(p, "a2dp 11:22:33:44:55:66 2")
	if l := <-got; l != "route 11:22:33:44:55:66" {
		t.Fatalf("after connect: %q", l)
	}
	if v := btSnapshot(); v.conn != "11:22:33:44:55:66" || v.pending != "" {
		t.Fatalf("state: %+v", v)
	}
	shot(t, c, "bluetooth")
}
