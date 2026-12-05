//go:build linux

package main

import (
	"context"
	"fmt"
	"os"
	"time"
)

// runYtInfo is `margin-init ytinfo <id>...`: asks YouTube for each video's page the way the
// player does (warm yt-dlp, kept player, no HLS) and prints how long each took, for testing
// from the bridge without touching the screen. It runs its own warm yt-dlp on another socket,
// so Margin's is left alone, and stops it at the end.
func runYtInfo(ids []string) int {
	if len(ids) == 0 {
		fmt.Fprintln(os.Stderr, "usage: margin-init ytinfo <video id>...")
		return 2
	}
	if _, err := os.Stat("/etc/alpine-release"); err == nil { // run from inside Alpine
		alpineRoot = ""
		ytzygOff = func() bool { return false }
	}
	ytzygSock = "/run/margin-ytd-test.sock"
	defer func() {
		ytz.mu.Lock()
		ytzygStopLocked()
		ytz.mu.Unlock()
		os.Remove(alpineRoot + ytzygSock)
	}()
	t0 := time.Now()
	ctx := context.Background()
	if !ytzygGet(ctx) {
		fmt.Println("warm yt-dlp: NOT started (see the lines above)")
	} else {
		fmt.Printf("warm yt-dlp ready in %.1f s\n", time.Since(t0).Seconds())
	}
	code := 0
	for _, id := range ids {
		t := time.Now()
		ctx, cancel := context.WithTimeout(ctx, 150*time.Second)
		in, err := ytVideoInfo(ctx, id)
		cancel()
		if err != nil {
			fmt.Printf("%s: FAILED after %.1f s: %v\n", id, time.Since(t).Seconds(), err)
			code = 1
			continue
		}
		p, ok := pickFormats(in.Formats, 1080, false)
		fmt.Printf("%s: %.1f s, %d formats, plays %dp (%v), heights %v\n", id, time.Since(t).Seconds(), len(in.Formats), p.height, ok, ytHeights(in.Formats))
	}
	return code
}
