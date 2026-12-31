package main

import (
	"errors"
	"testing"
	"time"
)

func TestWifiKeepRepairsDeadLink(t *testing.T) {
	var k wifiKeep
	now := time.Now()
	var at []int
	for s := 0; s < 1800; s += 30 { // half an hour with the router gone
		if k.see(now.Add(time.Duration(s)*time.Second), 0, 5) {
			at = append(at, s)
		}
	}
	if len(at) < 3 || len(at) > 5 || at[0] != 60 {
		t.Fatalf("repairs at %v", at)
	}
	if k.see(now.Add(time.Hour), 1, 5) || k.dead != 0 || k.fixes != 0 {
		t.Fatal("one answer is a live link")
	}
}

func TestWifiKeepLeavesTheUserAlone(t *testing.T) {
	c := testConsole(t)
	old := wifiCmd
	defer func() { wifiCmd = old }()
	var ran []string
	reply, fail := "check 0 5 COMPLETED -60 5.5", error(nil)
	wifiCmd = func(args ...string) ([]byte, error) {
		ran = append(ran, args[0])
		return []byte(reply + "\n"), fail
	}
	c.screenOn = true
	var k wifiKeep
	now := time.Now()
	run := func(n int) {
		for i := 0; i < n; i++ {
			c.wifiKeepOnce(&k, now)
		}
	}
	c.wifi.off = true
	if run(5); len(ran) != 0 {
		t.Fatalf("switched off, but ran %v", ran)
	}
	c.wifi.off = false
	if run(3); len(ran) != 4 || ran[3] != "repair" || c.wifiBusy {
		t.Fatalf("dead link: ran %v, busy %v", ran, c.wifiBusy)
	}
	ran, k, fail = nil, wifiKeep{}, errors.New("exit 1")
	if run(5); len(ran) != 5 {
		t.Fatalf("no saved network, but ran %v", ran)
	}
}

func TestParseRx(t *testing.T) {
	dev := "Inter-|   Receive\n face |bytes\n    lo:  10 1\n wlan0:51049974   50843    0\n"
	if n, ok := parseRx(dev, "wlan0"); !ok || n != 51049974 {
		t.Fatal(n, ok)
	}
	if _, ok := parseRx(dev, "eth0"); ok {
		t.Fatal("no eth0 there")
	}
}
