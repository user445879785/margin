package main

import (
	"context"
	"io"
	"log"
	"net/http"
	"sync"
	"time"
)

// YouTube's starting quality by the internet's speed (2026-12-05, user: "Auto by my speed":
// the best quality that won't stop to load; still changeable in the player). Before a video
// plays, the first MB of a small picture stream is fetched and timed (kept 10 minutes, so the
// next video starts at once); the tallest height whose stream needs at most 70% of that speed
// is picked, within what the tablet plays smoothly.

var (
	ytSpeedMu   sync.Mutex
	ytSpeedBps  float64   // bytes a second, last measured
	ytSpeedAt   time.Time // when
	ytSpeedBusy bool      // measuring again behind a stale value
)

// ytSpeedProbe fetches up to 1 MB of f and returns bytes a second (0 if nothing came); tests
// replace it.
var ytSpeedProbe = func(ctx context.Context, f ytFormat) float64 {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", f.URL, nil)
	if err != nil {
		return 0
	}
	req.Header.Set("Range", "bytes=0-1048575")
	if ua := f.Headers["User-Agent"]; ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	t0 := time.Now()
	resp, err := relayClient().Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	n, _ := io.Copy(io.Discard, resp.Body)
	d := time.Since(t0).Seconds()
	if n < 64<<10 || d <= 0 {
		return 0
	}
	return float64(n) / d
}

// ytMeasuredSpeed is the speed measured in the last 10 minutes, else measures it on fs's
// smallest picture stream. 0 = unknown.
func ytMeasuredSpeed(ctx context.Context, fs []ytFormat) float64 {
	ytSpeedMu.Lock()
	s, fresh := ytSpeedBps, time.Since(ytSpeedAt) < 30*time.Minute
	again := s > 0 && !fresh && !ytSpeedBusy
	if again {
		ytSpeedBusy = true
	}
	ytSpeedMu.Unlock()
	if s > 0 {
		if again { // older: used at once, measured again behind it (a tap never waits)
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				ytMeasureNow(ctx, fs)
				ytSpeedMu.Lock()
				ytSpeedBusy = false
				ytSpeedMu.Unlock()
			}()
		}
		return s
	}
	return ytMeasureNow(ctx, fs)
}

// ytMeasureNow times the first MB of fs's smallest picture stream and keeps the speed.
func ytMeasureNow(ctx context.Context, fs []ytFormat) float64 {
	var probe *ytFormat
	for i := range fs {
		f := &fs[i]
		if f.web() && f.video() && f.Height > 0 && (probe == nil || f.Height < probe.Height && f.Height >= 240) {
			probe = f
		}
	}
	if probe == nil {
		return 0
	}
	t0 := time.Now()
	s := ytSpeedProbe(ctx, *probe)
	log.Printf("youtube: internet speed %.2f MB/s (measured in %.1f s on %dp)", s/(1<<20), time.Since(t0).Seconds(), probe.Height)
	if s > 0 {
		ytSpeedMu.Lock()
		ytSpeedBps, ytSpeedAt = s, time.Now()
		ytSpeedMu.Unlock()
	}
	return s
}

// ytNeeds is the bytes a second height h plays at: the streams' own rates when yt-dlp gives
// them, else typical H.264 rates.
func ytNeeds(fs []ytFormat, h int) float64 {
	if p, ok := pickFormats(fs, h, false); ok && p.height == h {
		kbps := p.video.TBR
		if p.audio.URL != "" {
			kbps += max(p.audio.TBR, p.audio.ABR)
		}
		if kbps > 0 {
			return kbps * 1000 / 8
		}
	}
	typical := map[int]float64{1080: 4500, 720: 2500, 480: 1200, 360: 750, 240: 400, 144: 200}
	k, ok := typical[h]
	if !ok {
		k = float64(h) * 4
	}
	return k * 1000 / 8
}

// ytAutoHeight: the tallest height up to maxH that the speed carries with room to spare (its
// rate at most 70% of the speed). speed 0 (unknown) = maxH, as before.
func ytAutoHeight(fs []ytFormat, maxH int, speed float64) int {
	if speed <= 0 {
		return maxH
	}
	best := 0
	for _, h := range ytHeights(fs) {
		if h <= maxH && ytNeeds(fs, h) <= speed*0.7 && h > best {
			best = h
		}
	}
	if best == 0 { // nothing fits: the smallest there is
		hs := ytHeights(fs)
		if len(hs) == 0 {
			return maxH
		}
		return hs[len(hs)-1]
	}
	return best
}
