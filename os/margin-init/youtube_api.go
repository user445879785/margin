package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// YouTube's lists straight from Go (2026-12-03, user: "YouTube isn't loading nor searching"):
// starting Python + yt-dlp for each list costs many seconds on the Atom before YouTube is even
// asked. Search, a channel's videos and a video's related videos ("Up next": YouTube's own
// recommendations) are one request to YouTube's web API (InnerTube, the one youtube.com itself
// calls), parsed here. yt-dlp is kept for what needs YouTube's player code: playing and saving.
// If this API fails, the lists fall back to yt-dlp.

var (
	ytiBase       = "https://www.youtube.com/youtubei/v1"
	ytSuggestBase = "https://suggestqueries-clients6.youtube.com/complete/search"
)

const (
	ytiClientVersion = "2.20251120.01.00"
	ytiUA            = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	ytiVideosOnly    = "EgIQAQ==" // search filter: videos
	ytiLongVideos    = "EgQQARgC" // search filter: videos over 20 minutes
	ytiChannelVideos = "EgZ2aWRlb3PyBgQKAjoA"
)

// ytiPost asks one InnerTube endpoint and walks its answer for videos, in the order YouTube gave.
func ytiPost(ctx context.Context, endpoint string, body map[string]any) ([]ytVideo, error) {
	body["context"] = map[string]any{"client": map[string]any{
		"clientName": "WEB", "clientVersion": ytiClientVersion, "hl": "en", "gl": "US",
	}}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, "POST", ytiBase+"/"+endpoint+"?prettyPrint=false", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", ytiUA)
	req.Header.Set("X-Youtube-Client-Name", "1")
	req.Header.Set("X-Youtube-Client-Version", ytiClientVersion)
	req.Header.Set("Origin", "https://www.youtube.com")
	t0 := time.Now()
	resp, err := webClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &httpStatusError{"youtube " + endpoint, resp.Status}
	}
	vs, err := ytiVideos(io.LimitReader(resp.Body, 16<<20))
	log.Printf("youtube: %s: %d videos in %.1f s (%v)", endpoint, len(vs), time.Since(t0).Seconds(), err)
	return vs, err
}

func ytiSearch(ctx context.Context, q string, long bool) ([]ytVideo, error) {
	params := ytiVideosOnly
	if long {
		params = ytiLongVideos
	}
	return ytiPost(ctx, "search", map[string]any{"query": q, "params": params})
}

func ytiChannel(ctx context.Context, id string) ([]ytVideo, error) {
	return ytiPost(ctx, "browse", map[string]any{"browseId": id, "params": ytiChannelVideos})
}

// ytiRelated: the videos YouTube puts next to id ("Up next").
func ytiRelated(ctx context.Context, id string) ([]ytVideo, error) {
	vs, err := ytiPost(ctx, "next", map[string]any{"videoId": id})
	out := vs[:0]
	for _, v := range vs {
		if v.ID != id {
			out = append(out, v)
		}
	}
	return out, err
}

// ytiVideos reads an InnerTube answer token by token, so the videos keep YouTube's order (a
// map would lose it), and turns every video renderer it meets into a ytVideo. Shorts, upcoming
// premieres and channels/playlists are left out.
func ytiVideos(r io.Reader) ([]ytVideo, error) {
	dec := json.NewDecoder(r)
	dec.UseNumber()
	var out []ytVideo
	seen := map[string]bool{}
	add := func(v ytVideo, ok bool) {
		if ok && len(v.ID) == 11 && !seen[v.ID] && !(v.Duration > 0 && v.Duration <= 60) {
			seen[v.ID] = true
			out = append(out, v)
		}
	}
	var walk func() error
	walk = func() error {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		d, ok := tok.(json.Delim)
		if !ok {
			return nil
		}
		switch d {
		case '{':
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return err
				}
				k, _ := kt.(string)
				switch k {
				case "videoRenderer", "compactVideoRenderer", "gridVideoRenderer", "videoWithContextRenderer":
					var m map[string]any
					if err := dec.Decode(&m); err != nil {
						return err
					}
					add(ytiFromRenderer(m))
				case "lockupViewModel":
					var m map[string]any
					if err := dec.Decode(&m); err != nil {
						return err
					}
					add(ytiFromLockup(m))
				case "reelItemRenderer", "shortsLockupViewModel", "reelShelfRenderer":
					var skip json.RawMessage
					if err := dec.Decode(&skip); err != nil {
						return err
					}
				default:
					if err := walk(); err != nil {
						return err
					}
				}
			}
			_, err = dec.Token()
			return err
		case '[':
			for dec.More() {
				if err := walk(); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		}
		return nil
	}
	if err := walk(); err != nil && err != io.EOF {
		return out, err
	}
	return out, nil
}

// ytText is the words of an InnerTube text: simpleText, runs or content.
func ytText(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		s, _ := v.(string)
		return s
	}
	if s, ok := m["simpleText"].(string); ok {
		return s
	}
	if s, ok := m["content"].(string); ok {
		return s
	}
	var b strings.Builder
	if runs, ok := m["runs"].([]any); ok {
		for _, r := range runs {
			if rm, ok := r.(map[string]any); ok {
				s, _ := rm["text"].(string)
				b.WriteString(s)
			}
		}
	}
	return b.String()
}

// dig follows keys (and array indexes as numbers in text) through decoded JSON.
func dig(v any, path ...string) any {
	for _, k := range path {
		switch t := v.(type) {
		case map[string]any:
			v = t[k]
		case []any:
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i >= len(t) {
				return nil
			}
			v = t[i]
		default:
			return nil
		}
	}
	return v
}

// findKey is the first value under key anywhere inside v (depth first, in array order).
func findKey(v any, key string) any {
	switch t := v.(type) {
	case map[string]any:
		if x, ok := t[key]; ok {
			return x
		}
		for _, x := range t {
			if r := findKey(x, key); r != nil {
				return r
			}
		}
	case []any:
		for _, x := range t {
			if r := findKey(x, key); r != nil {
				return r
			}
		}
	}
	return nil
}

func ytiFromRenderer(m map[string]any) (ytVideo, bool) {
	id, _ := m["videoId"].(string)
	if id == "" || m["upcomingEventData"] != nil {
		return ytVideo{}, false
	}
	v := ytVideo{ID: id, Title: ytText(m["title"])}
	for _, k := range []string{"ownerText", "longBylineText", "shortBylineText"} {
		if s := ytText(m[k]); s != "" {
			v.Channel = s
			v.ChannelID, _ = dig(m[k], "runs", "0", "navigationEndpoint", "browseEndpoint", "browseId").(string)
			break
		}
	}
	v.Duration = parseClock(ytText(m["lengthText"]))
	views := ytText(m["viewCountText"])
	if strings.Contains(strings.ToLower(views), "watching") {
		v.Live = true
	}
	v.Views = parseViews(views)
	if v.Views == 0 {
		v.Views = parseViews(ytText(m["shortViewCountText"]))
	}
	v.Uploaded = agoToDate(ytText(m["publishedTimeText"]), time.Now())
	return v, v.Title != ""
}

var clockRE = regexp.MustCompile(`^\d{1,2}(:\d{2}){1,2}$`)

func ytiFromLockup(m map[string]any) (ytVideo, bool) {
	if t, _ := m["contentType"].(string); t != "LOCKUP_CONTENT_TYPE_VIDEO" {
		return ytVideo{}, false
	}
	id, _ := m["contentId"].(string)
	meta := dig(m, "metadata", "lockupMetadataViewModel")
	v := ytVideo{ID: id, Title: ytText(dig(meta, "title"))}
	rows, _ := dig(meta, "metadata", "contentMetadataViewModel", "metadataRows").([]any)
	for i, r := range rows {
		parts, _ := dig(r, "metadataParts").([]any)
		for j, p := range parts {
			s := ytText(dig(p, "text"))
			ls := strings.ToLower(s)
			switch {
			case i == 0 && j == 0 && v.Channel == "":
				v.Channel = s
			case strings.Contains(ls, "view"):
				v.Views = parseViews(s)
			case strings.Contains(ls, "watching"):
				v.Live = true
			case strings.HasSuffix(ls, " ago"):
				v.Uploaded = agoToDate(s, time.Now())
			}
		}
	}
	if b, ok := findKey(meta, "browseId").(string); ok && strings.HasPrefix(b, "UC") {
		v.ChannelID = b
	}
	if badges, ok := findKey(dig(m, "contentImage"), "thumbnailBadges").([]any); ok {
		for _, b := range badges {
			s := strings.TrimSpace(ytText(dig(b, "thumbnailBadgeViewModel", "text")))
			if clockRE.MatchString(s) {
				v.Duration = parseClock(s)
			} else if strings.EqualFold(s, "live") {
				v.Live = true
			}
		}
	}
	if findKey(m, "upcomingEventData") != nil {
		return ytVideo{}, false
	}
	return v, v.Title != ""
}

// parseClock reads "1:02:03" or "12:34" as seconds.
func parseClock(s string) float64 {
	s = strings.TrimSpace(s)
	if !clockRE.MatchString(s) {
		return 0
	}
	t := 0
	for _, p := range strings.Split(s, ":") {
		n, _ := strconv.Atoi(p)
		t = t*60 + n
	}
	return float64(t)
}

// parseViews reads "1,234,567 views", "1.2M views", "12K views", "No views".
func parseViews(s string) int64 {
	s = strings.TrimSpace(strings.ToLower(s))
	f := strings.Fields(s)
	if len(f) == 0 {
		return 0
	}
	n := strings.ReplaceAll(f[0], ",", "")
	mul := 1.0
	switch {
	case strings.HasSuffix(n, "k"):
		mul, n = 1e3, strings.TrimSuffix(n, "k")
	case strings.HasSuffix(n, "m"):
		mul, n = 1e6, strings.TrimSuffix(n, "m")
	case strings.HasSuffix(n, "b"):
		mul, n = 1e9, strings.TrimSuffix(n, "b")
	}
	x, err := strconv.ParseFloat(n, 64)
	if err != nil {
		return 0
	}
	return int64(x * mul)
}

var agoRE = regexp.MustCompile(`(\d+)\s+(second|minute|hour|day|week|month|year)s?\s+ago`)

// agoToDate turns "3 days ago" (or "Streamed 2 weeks ago") into YYYYMMDD, roughly.
func agoToDate(s string, now time.Time) string {
	m := agoRE.FindStringSubmatch(strings.ToLower(s))
	if m == nil {
		return ""
	}
	n, _ := strconv.Atoi(m[1])
	d := map[string]time.Duration{"second": time.Second, "minute": time.Minute, "hour": time.Hour,
		"day": 24 * time.Hour, "week": 7 * 24 * time.Hour, "month": 30 * 24 * time.Hour, "year": 365 * 24 * time.Hour}[m[2]]
	return now.Add(-time.Duration(n) * d).Format("20060102")
}

// ytSuggest: what YouTube offers while a search is typed.
func ytSuggest(ctx context.Context, q string) ([]string, error) {
	u := ytSuggestBase + "?client=youtube&ds=yt&hl=en&gl=us&q=" + url.QueryEscape(q)
	resp, err := webGetCtx(ctx, u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	return parseSuggest(b)
}

// parseSuggest reads ["q",[["one",0],["two",0]],...] whether bare or wrapped in a callback.
func parseSuggest(b []byte) ([]string, error) {
	if i, j := bytes.IndexByte(b, '('), bytes.LastIndexByte(b, ')'); i >= 0 && j > i && bytes.IndexByte(b, '[') > i {
		b = b[i+1 : j]
	}
	var top []json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil || len(top) < 2 {
		return nil, errors.New("suggestions: unexpected answer")
	}
	var items []json.RawMessage
	if err := json.Unmarshal(top[1], &items); err != nil {
		return nil, err
	}
	var out []string
	for _, it := range items {
		var s string
		if json.Unmarshal(it, &s) == nil {
			out = append(out, s)
			continue
		}
		var arr []any
		if json.Unmarshal(it, &arr) == nil && len(arr) > 0 {
			if s, ok := arr[0].(string); ok {
				out = append(out, s)
			}
		}
	}
	return out, nil
}
