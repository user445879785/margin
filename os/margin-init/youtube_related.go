package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// The videos YouTube itself puts next to one (its watch page's "up next" column), for the
// player's More videos (2026-12-11, user: "the recommended videos don't have any correlation
// with the current video": they were a search for the title's first words). From the same
// /youtubei/v1/next answer as the comments, kept a few minutes so both ask once.

// ytNextCache keeps the last few /next answers by video.
var ytNextCache = struct {
	sync.Mutex
	m map[string]ytNextEntry
}{m: map[string]ytNextEntry{}}

type ytNextEntry struct {
	b  []byte
	at time.Time
}

// ytWatchNext is YouTube's /next answer for a video, from the cache when it's fresh.
func ytWatchNext(ctx context.Context, id string) ([]byte, error) {
	ytNextCache.Lock()
	e, ok := ytNextCache.m[id]
	ytNextCache.Unlock()
	if ok && time.Since(e.at) < 10*time.Minute {
		return e.b, nil
	}
	b, err := ytInnerNext(ctx, map[string]any{"videoId": id})
	if err != nil {
		return nil, err
	}
	ytNextCache.Lock()
	if len(ytNextCache.m) >= 6 {
		old, oldAt := "", time.Now()
		for k, x := range ytNextCache.m {
			if x.at.Before(oldAt) {
				old, oldAt = k, x.at
			}
		}
		delete(ytNextCache.m, old)
	}
	ytNextCache.m[id] = ytNextEntry{b, time.Now()}
	ytNextCache.Unlock()
	return b, nil
}

// ytRelated: the videos YouTube shows beside id, in its order (not id itself, no Shorts, no
// playlists or mixes).
func ytRelated(ctx context.Context, id string) ([]ytVideo, error) {
	b, err := ytWatchNext(ctx, id)
	if err != nil {
		return nil, err
	}
	vs := parseRelated(b, time.Now())
	out := vs[:0]
	for _, v := range vs {
		if v.ID != id {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("YouTube sent no videos beside this one")
	}
	return out, nil
}

// parseRelated reads both forms YouTube sends the column in: the older compactVideoRenderer
// and the newer lockupViewModel.
func parseRelated(b []byte, now time.Time) []ytVideo {
	var root any
	if json.Unmarshal(b, &root) != nil {
		return nil
	}
	var out []ytVideo
	seen := map[string]bool{}
	add := func(v ytVideo, raw any) {
		// Views and age, wherever this form keeps them (bridge 0003: every related video
		// came with 0 views): the first text with "views" in it, the first with " ago".
		if v.Views == 0 || v.Uploaded == "" {
			eachString(raw, func(t string) {
				l := strings.ToLower(t)
				for _, part := range strings.Split(l, "•") {
					part = strings.TrimSpace(part)
					if m := viewsRe.FindString(part); v.Views == 0 && m != "" {
						v.Views = parseViews(m)
					}
					if v.Uploaded == "" && strings.HasSuffix(part, " ago") {
						v.Uploaded = agoToDate(part, now)
					}
				}
			})
		}
		if len(v.ID) != 11 || seen[v.ID] || v.Title == "" || v.Duration > 0 && v.Duration <= 60 {
			return
		}
		seen[v.ID] = true
		out = append(out, v)
	}
	var walk func(o any)
	walk = func(o any) {
		switch o := o.(type) {
		case map[string]any:
			if cv, ok := o["compactVideoRenderer"].(map[string]any); ok {
				add(compactVideo(cv, now), cv)
				return
			}
			if lv, ok := o["lockupViewModel"].(map[string]any); ok {
				if t, _ := lv["contentType"].(string); t == "" || t == "LOCKUP_CONTENT_TYPE_VIDEO" {
					add(lockupVideo(lv, now), lv["metadata"])
				}
				return
			}
			for _, k := range sortedAnyKeys(o) {
				walk(o[k])
			}
		case []any:
			for _, x := range o {
				walk(x)
			}
		}
	}
	// The column first (its order is YouTube's); anything else after.
	if col := jpath(root, "contents", "twoColumnWatchNextResults", "secondaryResults"); col != nil {
		walk(col)
	}
	walk(root)
	return out
}

// sortedAnyKeys: a map's keys in a fixed order (arrays keep theirs either way).
func sortedAnyKeys(m map[string]any) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// compactVideo reads a compactVideoRenderer.
func compactVideo(cv map[string]any, now time.Time) ytVideo {
	s := func(k string) string { return innerString(cv[k]) }
	v := ytVideo{ID: s("videoId"), Title: s("title"), Duration: parseClock(s("lengthText")),
		Views: parseViews(s("viewCountText")), Uploaded: agoToDate(s("publishedTimeText"), now)}
	if v.ID == "" {
		v.ID, _ = cv["videoId"].(string)
	}
	v.Channel = s("longBylineText")
	if v.Channel == "" {
		v.Channel = s("shortBylineText")
	}
	if id, ok := jpath(cv, "longBylineText", "runs").([]any); ok && len(id) > 0 {
		if b, ok := jpath(id[0], "navigationEndpoint", "browseEndpoint", "browseId").(string); ok {
			v.ChannelID = b
		}
	}
	v.Live = v.Duration == 0 && strings.Contains(s("viewCountText"), "watching")
	return v
}

// lockupVideo reads a lockupViewModel: title in metadata, channel and "1.2M views • 3 days
// ago" in its rows, the length on the thumbnail's badge.
func lockupVideo(lv map[string]any, now time.Time) ytVideo {
	v := ytVideo{}
	v.ID, _ = lv["contentId"].(string)
	md := jpath(lv, "metadata", "lockupMetadataViewModel")
	v.Title, _ = jpath(md, "title", "content").(string)
	if rows, ok := jpath(md, "metadata", "contentMetadataViewModel", "metadataRows").([]any); ok {
		var texts []string
		for _, r := range rows {
			parts, _ := jpath(r, "metadataParts").([]any)
			for _, p := range parts {
				if t, ok := jpath(p, "text", "content").(string); ok && t != "" {
					texts = append(texts, t)
				}
			}
		}
		for i, t := range texts {
			l := strings.ToLower(t)
			switch {
			case strings.Contains(l, "view") || strings.Contains(l, "watching"):
				v.Views = parseViews(t)
				v.Live = v.Live || strings.Contains(l, "watching")
			case strings.Contains(l, " ago"):
				v.Uploaded = agoToDate(t, now)
			case i == 0 && v.Channel == "":
				v.Channel = t
			}
		}
	}
	// The length: a badge on the thumbnail ("12:34").
	var find func(o any)
	find = func(o any) {
		if v.Duration > 0 {
			return
		}
		switch o := o.(type) {
		case map[string]any:
			if b, ok := o["thumbnailBadgeViewModel"].(map[string]any); ok {
				if t, ok := b["text"].(string); ok {
					v.Duration = parseClock(t)
				}
				return
			}
			for _, x := range o {
				find(x)
			}
		case []any:
			for _, x := range o {
				find(x)
			}
		}
	}
	find(lv["contentImage"])
	return v
}

// viewsRe finds "1.8b views", "12,345 views" inside a longer text.
var viewsRe = regexp.MustCompile(`[0-9][0-9.,]*\s*[kmb]?\s+views`)

// eachString calls f with every string in a decoded JSON value, depth first.
func eachString(o any, f func(string)) {
	switch o := o.(type) {
	case string:
		f(o)
	case map[string]any:
		for _, k := range sortedAnyKeys(o) {
			eachString(o[k], f)
		}
	case []any:
		for _, x := range o {
			eachString(x, f)
		}
	}
}
