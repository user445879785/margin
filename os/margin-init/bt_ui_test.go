package main

import (
	"io"
	"strings"
	"testing"
)

// The pane's reading of the helper's lines, and its commands back (a fake helper).
func TestBluetoothEvents(t *testing.T) {
	c := testConsole(t)
	btFile = t.TempDir() + "/bt.json"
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

func TestBluetoothAutoConnectKnown(t *testing.T) {
	c := testConsole(t)
	btFile = t.TempDir() + "/bt.json"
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
	bt.known = []btDev{{"11:22:33:44:55:66", "Buds"}}
	bt.noauto = nil
	bt.Unlock()
	defer func() {
		bt.Lock()
		bt.p, bt.on, bt.held, bt.known, bt.pending = nil, false, false, nil, ""
		bt.Unlock()
	}()

	c.btEvent(p, "found AA:BB:CC:DD:EE:FF 0 0 Other") // not known: nothing sent
	c.btEvent(p, "found 11:22:33:44:55:66 240404 -50 Buds")
	if l := <-got; l != "stop" {
		t.Fatalf("auto: %q", l)
	}
	if l := <-got; l != "connect 11:22:33:44:55:66" {
		t.Fatalf("auto: %q", l)
	}
	rows, nKnown := btRows(btSnapshot())
	if nKnown != 1 || len(rows) != 2 || rows[0].mac != "11:22:33:44:55:66" {
		t.Fatalf("rows: %+v known %d", rows, nKnown)
	}
}

// Known earbuds are called directly as soon as the chip is on (earbuds out of pairing mode never
// show up in a scan), the player's Sound switch moves the sound, and a disconnect puts it back
// on the speaker.
func TestBluetoothCallsKnownAtOnce(t *testing.T) {
	c := testConsole(t)
	btFile = t.TempDir() + "/bt.json"
	pr, pw := io.Pipe()
	got := make(chan string, 32)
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
	bt.known = []btDev{{"11:22:33:44:55:66", "Buds"}}
	bt.noauto = nil
	bt.Unlock()
	defer func() {
		bt.Lock()
		bt.p, bt.on, bt.held, bt.known, bt.pending, bt.conn, bt.speaker = nil, false, false, nil, "", "", false
		bt.Unlock()
	}()
	c.btEvent(p, "state 1")
	want := []string{"scan", "stop", "connect 11:22:33:44:55:66"}
	for _, w := range want {
		if l := <-got; l != w {
			t.Fatalf("after the chip came on: %q, want %q", l, w)
		}
	}
	bt.Lock()
	bt.conn, bt.pending = "11:22:33:44:55:66", ""
	bt.Unlock()
	btSetSpeaker(true)
	if l := <-got; l != "unroute 11:22:33:44:55:66" || !btSpeaker() {
		t.Fatalf("speaker: %q", l)
	}
	btSetSpeaker(false)
	if l := <-got; l != "route 11:22:33:44:55:66" {
		t.Fatalf("earbuds: %q", l)
	}
	c.btEvent(p, "a2dp 11:22:33:44:55:66 0")
	if l := <-got; l != "unroute 11:22:33:44:55:66" {
		t.Fatalf("disconnect: %q", l)
	}
	// Forget: its pairing deleted, out of My Devices.
	drawMu.Lock()
	c.btTap("bt:forget:0")
	drawMu.Unlock()
	if l := <-got; l != "unbond 11:22:33:44:55:66" {
		t.Fatalf("forget: %q", l)
	}
	if v := btSnapshot(); len(v.known) != 0 {
		t.Fatalf("still known: %+v", v.known)
	}
}
