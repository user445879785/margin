package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Likes and dislikes (2026-12-11, the user: "see how many liked and disliked the video, on search
// and Home too"). YouTube hides dislike counts; the Return YouTube Dislike project keeps them
// (its public API: /votes?videoId=…, likes from YouTube, dislikes estimated from its users).
// Asked for the videos on screen only, a few at a time, kept 6 hours; a card that was drawn
// before its counts came is repainted in place when they do ("votes:<id>", like a cover).

var rydBase = "https://returnyoutubedislikeapi.com"

type ytVotes struct {
	Likes    int64 `json:"likes"`
	Dislikes int64 `json:"dislikes"`
	Views    int64 `json:"viewCount"`
	at       time.Time
	failed   bool
}

var votes = struct {
	mu      sync.Mutex
	m       map[string]*ytVotes
	pending map[string]bool
	queue   []string
	running int
	arrived func(id string) // called (no lock held) when counts come for id
}{m: map[string]*ytVotes{}, pending: map[string]bool{}}

const (
	votesKeep    = 6 * time.Hour
	votesWorkers = 3
	votesMax     = 3000 // kept in memory at most
)

// votesFor is what's known of a video's likes (nil: not yet). Any lock.
func votesFor(id string) *ytVotes {
	votes.mu.Lock()
	defer votes.mu.Unlock()
	v := votes.m[id]
	if v == nil || v.failed {
		return nil
	}
	return v
}

// votesNeed asks for a video's counts in the background if they're missing or old. Any lock.
func votesNeed(id string) {
	if len(id) != 11 || runYtdlpHook != nil && !votesInTests {
		return
	}
	votes.mu.Lock()
	defer votes.mu.Unlock()
	if v := votes.m[id]; v != nil && time.Since(v.at) < votesKeep || votes.pending[id] {
		return
	}
	votes.pending[id] = true
	votes.queue = append(votes.queue, id)
	if votes.running < votesWorkers {
		votes.running++
		go votesWorker()
	}
}

// votesInTests: tests with a fake yt-dlp still ask (with rydBase on a fake server).
var votesInTests bool

func votesWorker() {
	for {
		votes.mu.Lock()
		if len(votes.queue) == 0 {
			votes.running--
			votes.mu.Unlock()
			return
		}
		// Newest asked first: what's on screen now, not what was scrolled past.
		id := votes.queue[len(votes.queue)-1]
		votes.queue = votes.queue[:len(votes.queue)-1]
		votes.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		v, err := fetchVotes(ctx, id)
		cancel()
		votes.mu.Lock()
		delete(votes.pending, id)
		if err != nil {
			log.Printf("youtube: likes of %s: %v", id, err)
			v = &ytVotes{failed: true}
		}
		v.at = time.Now()
		if len(votes.m) >= votesMax {
			for k, o := range votes.m { // the oldest of a few: a bounded map, no order kept
				if time.Since(o.at) > time.Hour || len(votes.m) >= votesMax {
					delete(votes.m, k)
					break
				}
			}
		}
		votes.m[id] = v
		cb := votes.arrived
		votes.mu.Unlock()
		if err == nil && cb != nil {
			cb(id)
		}
		if err != nil {
			time.Sleep(2 * time.Second) // the API limits how often it's asked
		}
	}
}

func fetchVotes(ctx context.Context, id string) (*ytVotes, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", rydBase+"/votes?videoId="+id, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", ytInnerUA)
	resp, err := relayClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("answered %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	var v ytVotes
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// ytCount is a count as YouTube writes it: 950, 12K, 1.2M.
func ytCount(n int64) string {
	switch {
	case n >= 1e9:
		return trimZero(fmt.Sprintf("%.1f", float64(n)/1e9)) + "B"
	case n >= 1e6:
		return trimZero(fmt.Sprintf("%.1f", float64(n)/1e6)) + "M"
	case n >= 1e4:
		return fmt.Sprintf("%dK", n/1000)
	case n >= 1e3:
		return trimZero(fmt.Sprintf("%.1f", float64(n)/1e3)) + "K"
	}
	return fmt.Sprint(n)
}

func trimZero(s string) string { return strings.TrimSuffix(s, ".0") }

// votesText: "12K likes · 300 dislikes" ("" while not known).
func votesText(id string) string {
	v := votesFor(id)
	if v == nil || v.Likes == 0 && v.Dislikes == 0 {
		return ""
	}
	return ytCount(v.Likes) + " likes · " + ytCount(v.Dislikes) + " dislikes"
}

// ytCardSub is a card's second line: channel · views · when · likes.
func ytCardSub(v ytVideo, channel bool) string {
	views := v.Views
	if vt := votesFor(v.ID); vt != nil && views == 0 {
		views = vt.Views
	}
	var parts []string
	if channel && v.Channel != "" {
		parts = append(parts, v.Channel)
	}
	for _, s := range []string{ytViews(views), ytAgo(v.Uploaded)} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " · ")
}

// votesWatch has counts that come in repainted where they're shown (like covers). Caller holds
// drawMu.
func (c *console) votesWatch() {
	votes.mu.Lock()
	defer votes.mu.Unlock()
	if votes.arrived != nil {
		return
	}
	votes.arrived = func(id string) {
		drawMu.Lock()
		defer drawMu.Unlock()
		if c.mode == modePlaybox && c.pb.view == "youtube" && c.screenOn && !c.locked {
			c.coverArrived("votes:" + id)
		}
		if v := c.vid; v != nil && strings.TrimPrefix(v.req.item.ID, "yt:") == id {
			c.videoRedraw()
		}
	}
}
