package main

import (
	"context"
	"fmt"
	"os"
	"time"
)

// runYtSocial is `margin-init ytsocial <video id> [channel id]`: asks YouTube for the video's
// comments (two pages), its likes and dislikes, and the channel's feed dates, the way the
// player and the YouTube tab do, and prints what came and how long it took. For testing from
// the bridge without touching the screen.
func runYtSocial(args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: margin-init ytsocial <video id> [channel id]")
		return 2
	}
	id := args[0]
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	code := 0
	t0 := time.Now()
	if rel, err := ytRelated(ctx, id); err != nil {
		fmt.Printf("related: FAILED after %.1f s: %v\n", time.Since(t0).Seconds(), err)
	} else {
		fmt.Printf("related: %d in %.1f s\n", len(rel), time.Since(t0).Seconds())
		for i, r := range rel[:min(len(rel), 6)] {
			fmt.Printf("  %d. %s | %s | %s | %d views | %s\n", i+1, r.ID, r.Title, r.Channel, r.Views, clockText(r.Duration))
		}
	}
	t0 = time.Now()
	cs, err := ytCommentsFirst(ctx, id)
	if err != nil {
		fmt.Printf("comments: FAILED after %.1f s: %v\n", time.Since(t0).Seconds(), err)
		code = 1
	} else {
		fmt.Printf("comments: %d in %.1f s, count %q, more: %v\n", len(cs.List), time.Since(t0).Seconds(), cs.Count, cs.Next != "")
		for i, cm := range cs.List[:min(len(cs.List), 5)] {
			text := []rune(cm.Text)
			fmt.Printf("  %d. %s · %s · likes %q replies %q pinned %v: %s\n", i+1, cm.Author, cm.When, cm.Likes, cm.Replies, cm.Pinned, string(text[:min(len(text), 80)]))
		}
		if cs.Next != "" {
			t1 := time.Now()
			more, err := ytCommentsMore(ctx, cs.Next)
			if err != nil {
				fmt.Printf("comments page 2: FAILED: %v\n", err)
				code = 1
			} else {
				fmt.Printf("comments page 2: %d in %.1f s\n", len(more.List), time.Since(t1).Seconds())
			}
		}
	}
	t0 = time.Now()
	v, err := fetchVotes(ctx, id)
	if err != nil {
		fmt.Printf("likes: FAILED: %v\n", err)
		code = 1
	} else {
		fmt.Printf("likes: %d, dislikes %d, views %d (%.1f s)\n", v.Likes, v.Dislikes, v.Views, time.Since(t0).Seconds())
	}
	if len(args) > 1 {
		t0 = time.Now()
		dates, views := map[string]string{}, map[string]int64{}
		ytChannelDatesInto(ctx, args[1], dates, views)
		fmt.Printf("channel feed: %d videos with dates (%.1f s)\n", len(dates), time.Since(t0).Seconds())
		n := 0
		for k, d := range dates {
			if n == 3 {
				break
			}
			fmt.Printf("  %s %s %d views\n", k, d, views[k])
			n++
		}
		if len(dates) == 0 {
			code = 1
		}
	}
	return code
}
