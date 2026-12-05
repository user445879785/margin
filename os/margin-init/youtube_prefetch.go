package main

import (
	"context"
	"log"
	"sync"
	"testing"
	"time"
)

// Videos opened at once (2026-12-05, the user: "it should open instantly, my Wi-Fi is fast").
// The wait isn't the Wi-Fi: yt-dlp (Python + Node solving YouTube's puzzle) takes ~40 s of the
// Atom's time per video. So while YouTube is on screen and nothing plays, the videos on it are
// asked for ahead, one at a time, in page order (the first few of each row, the first search
// results); a tap then finds their addresses ready (kept 2 h, ytInfoCache). A tap on a video
// that isn't ready stops the one being asked for, so it gets the whole processor.

var ytPf struct {
	mu      sync.Mutex
	want    []string
	cur     string
	cancel  context.CancelFunc
	started bool
	kick    chan struct{}
}

// ytPrefetchAllowed says whether asking ahead may run now (YouTube on screen, nothing playing).
var ytPrefetchAllowed = func() bool { return false }

// ytPrefetchInTests turns the loop on in a test (off by default: tests count yt-dlp's calls).
var ytPrefetchInTests bool

// ytPrefetchSet replaces the videos to ask for ahead, best first.
func ytPrefetchSet(ids []string) {
	ytzygWarm() // YouTube is on screen: have yt-dlp loaded before the first tap
	ytPf.mu.Lock()
	defer ytPf.mu.Unlock()
	ytPf.want = ytPf.want[:0]
	seen := map[string]bool{}
	for _, id := range ids {
		if id != "" && !seen[id] && len(ytPf.want) < 16 {
			seen[id] = true
			ytPf.want = append(ytPf.want, id)
		}
	}
	if !ytPf.started {
		ytPf.started = true
		ytPf.kick = make(chan struct{}, 1)
		go ytPrefetchLoop()
	}
	select {
	case ytPf.kick <- struct{}{}:
	default:
	}
}

// ytUserWants: the user asked for id; whatever else is being asked for ahead gives way.
func ytUserWants(id string) {
	ytPf.mu.Lock()
	defer ytPf.mu.Unlock()
	if ytPf.cancel != nil && ytPf.cur != id {
		ytPf.cancel()
	}
}

func ytInfoReady(id string) bool {
	ytInfoMu.Lock()
	defer ytInfoMu.Unlock()
	in := ytInfoCache[id]
	return in != nil && time.Since(in.At) < 90*time.Minute
}

func ytPrefetchLoop() {
	for {
		select {
		case <-ytPf.kick:
		case <-time.After(3 * time.Second):
		}
		if testing.Testing() && !ytPrefetchInTests {
			continue
		}
		if !ytPrefetchAllowed() {
			continue
		}
		ytPf.mu.Lock()
		id := ""
		for _, w := range ytPf.want {
			if !ytInfoReady(w) {
				id = w
				break
			}
		}
		if id == "" {
			ytPf.mu.Unlock()
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
		ytPf.cur, ytPf.cancel = id, cancel
		ytPf.mu.Unlock()
		t0 := time.Now()
		in, err := ytVideoInfo(ctx, id)
		if err == nil {
			if runYtdlpHook == nil {
				ytMeasuredSpeed(ctx, in.Formats) // measured now, not after the tap
			}
			log.Printf("youtube: %s ready ahead in %.1f s", id, time.Since(t0).Seconds())
		} else if ctx.Err() == nil {
			log.Printf("youtube: %s ahead: %v", id, err)
			ytPf.mu.Lock() // not again this time round
			for i, w := range ytPf.want {
				if w == id {
					ytPf.want = append(ytPf.want[:i:i], ytPf.want[i+1:]...)
					break
				}
			}
			ytPf.mu.Unlock()
		}
		ytPf.mu.Lock()
		ytPf.cur, ytPf.cancel = "", nil
		ytPf.mu.Unlock()
		cancel()
	}
}
