package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// YouTube's own search, asked straight from Go (2026-12-05, bridge 0025): yt-dlp's flat search
// took 12 s on the Atom and gives no date; YouTube's web search answers in ~5 s with each
// video's length, views and "7 days ago". yt-dlp stays the fallback.

// ytInnerBase is YouTube's address; tests replace it.
var ytInnerBase = "https://www.youtube.com"

const ytInnerUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/157.0.0.0 Safari/537.36"

// ytInnerSearch asks YouTube's web search for q.
func ytInnerSearch(ctx context.Context, q string, n int) ([]ytVideo, error) {
	body, _ := json.Marshal(map[string]any{
		"context": map[string]any{"client": map[string]any{"clientName": "WEB", "clientVersion": "2.20251201.01.00", "hl": "en", "gl": "US"}},
		"query":   q,
	})
	cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, "POST", ytInnerBase+"/youtubei/v1/search?prettyPrint=false", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", ytInnerUA)
	resp, err := relayClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("YouTube's search answered %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	vs, err := parseInnerSearch(b, time.Now())
	if err != nil {
		return nil, err
	}
	return vs[:min(len(vs), n)], nil
}

type innerText struct {
	SimpleText string `json:"simpleText"`
	Runs       []struct {
		Text string `json:"text"`
	} `json:"runs"`
}

func (t innerText) String() string {
	if t.SimpleText != "" {
		return t.SimpleText
	}
	var b strings.Builder
	for _, r := range t.Runs {
		b.WriteString(r.Text)
	}
	return b.String()
}

type innerVideo struct {
	VideoID   string    `json:"videoId"`
	Title     innerText `json:"title"`
	Length    innerText `json:"lengthText"`
	Views     innerText `json:"viewCountText"`
	Published innerText `json:"publishedTimeText"`
	Owner     struct {
		Runs []struct {
			Text string `json:"text"`
			Nav  struct {
				Browse struct {
					ID string `json:"browseId"`
				} `json:"browseEndpoint"`
			} `json:"navigationEndpoint"`
		} `json:"runs"`
	} `json:"ownerText"`
	Badges []struct {
		M struct {
			Style string `json:"style"`
		} `json:"metadataBadgeRenderer"`
	} `json:"badges"`
}

// parseInnerSearch finds every videoRenderer in YouTube's answer, in order (Shorts, which
// come as other renderers or last a minute or less, are left out).
func parseInnerSearch(b []byte, now time.Time) ([]ytVideo, error) {
	var root any
	if err := json.Unmarshal(b, &root); err != nil {
		return nil, err
	}
	var raws []json.RawMessage
	var walk func(o any)
	walk = func(o any) {
		switch o := o.(type) {
		case map[string]any:
			if vr, ok := o["videoRenderer"]; ok {
				if rb, err := json.Marshal(vr); err == nil {
					raws = append(raws, rb)
				}
				return
			}
			for _, v := range o {
				walk(v)
			}
		case []any:
			for _, v := range o {
				walk(v)
			}
		}
	}
	walk(root)
	if len(raws) == 0 {
		return nil, fmt.Errorf("YouTube's search had no videos")
	}
	var out []ytVideo
	seen := map[string]bool{}
	for _, rb := range raws {
		var iv innerVideo
		if json.Unmarshal(rb, &iv) != nil || len(iv.VideoID) != 11 || seen[iv.VideoID] {
			continue
		}
		seen[iv.VideoID] = true
		live := false
		for _, bd := range iv.Badges {
			live = live || strings.Contains(bd.M.Style, "LIVE")
		}
		dur := parseClock(iv.Length.String())
		if dur > 0 && dur <= 60 {
			continue // a Short
		}
		v := ytVideo{ID: iv.VideoID, Title: iv.Title.String(), Duration: dur, Views: parseViews(iv.Views.String()),
			Uploaded: agoToDate(iv.Published.String(), now), Live: live || (dur == 0 && strings.Contains(iv.Views.String(), "watching"))}
		if len(iv.Owner.Runs) > 0 {
			v.Channel, v.ChannelID = iv.Owner.Runs[0].Text, iv.Owner.Runs[0].Nav.Browse.ID
		}
		out = append(out, v)
	}
	return out, nil
}

// parseClock reads "49:40" or "1:02:03" as seconds.
func parseClock(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	t := 0.0
	for _, p := range strings.Split(s, ":") {
		n, err := strconv.Atoi(p)
		if err != nil {
			return 0
		}
		t = t*60 + float64(n)
	}
	return t
}

var digitsRe = regexp.MustCompile(`[0-9]`)

// parseViews reads "119,570,923 views" (or "1.2M views") as a number.
func parseViews(s string) int64 {
	s = strings.ToLower(strings.TrimSpace(s))
	f := strings.Fields(s)
	if len(f) == 0 {
		return 0
	}
	w := strings.ReplaceAll(f[0], ",", "")
	mult := 1.0
	switch {
	case strings.HasSuffix(w, "k"):
		mult, w = 1e3, strings.TrimSuffix(w, "k")
	case strings.HasSuffix(w, "m"):
		mult, w = 1e6, strings.TrimSuffix(w, "m")
	case strings.HasSuffix(w, "b"):
		mult, w = 1e9, strings.TrimSuffix(w, "b")
	}
	n, err := strconv.ParseFloat(w, 64)
	if err != nil || !digitsRe.MatchString(w) {
		return 0
	}
	return int64(n * mult)
}

var agoRe = regexp.MustCompile(`(\d+)\s+(second|minute|hour|day|week|month|year)s?\s+ago`)

// agoToDate turns "7 days ago" (or "Streamed 2 weeks ago") into the day it was, YYYYMMDD.
func agoToDate(s string, now time.Time) string {
	m := agoRe.FindStringSubmatch(strings.ToLower(s))
	if m == nil {
		return ""
	}
	n, _ := strconv.Atoi(m[1])
	t := now
	switch m[2] {
	case "second", "minute", "hour":
	case "day":
		t = now.AddDate(0, 0, -n)
	case "week":
		t = now.AddDate(0, 0, -7*n)
	case "month":
		t = now.AddDate(0, -n, 0)
	case "year":
		t = now.AddDate(-n, 0, 0)
	}
	return t.Format("20060102")
}

// ytSearchFast is YouTube's own search, else yt-dlp's.
func ytSearchFast(ctx context.Context, q string, n int) ([]ytVideo, error) {
	if runYtdlpHook == nil || ytInnerInTests {
		vs, err := ytInnerSearch(ctx, q, n)
		if err == nil && len(vs) > 0 {
			return vs, nil
		}
		if ctx.Err() != nil {
			return nil, err
		}
		log.Printf("youtube: search %q straight: %v; asking yt-dlp", q, err)
	}
	return ytSearchYtdlp(ctx, q, n)
}

// ytInnerInTests lets a test use YouTube's search (with ytInnerBase on a fake server) though
// yt-dlp is faked.
var ytInnerInTests bool
