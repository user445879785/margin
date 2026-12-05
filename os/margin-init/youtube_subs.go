package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"time"
)

// YouTube's captions (2026-12-05, bridge orders 0022-0023): their timedtext addresses answer
// 429 "Too Many Requests" to Margin's plain fetch and to yt-dlp through Margin's proxy, while
// yt-dlp going straight over Wi-Fi downloads them in seconds. So a caption is fetched straight,
// with a browser's name; if YouTube still refuses, yt-dlp downloads it (one more run, ~45 s on
// the Atom, as it solves YouTube's puzzle again).

// isYtCaption: a subtitle address on YouTube's timedtext.
func isYtCaption(u string) bool {
	return strings.Contains(u, "youtube.com/api/timedtext")
}

// ytCaptionHook lets tests stand in for the yt-dlp download.
var ytCaptionHook func(id, lang string, auto bool) ([]byte, error)

var ytIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{6,20}$`)

// ytCaptionBytes fetches a YouTube caption file.
func ytCaptionBytes(ctx context.Context, s addonSubtitle) ([]byte, error) {
	b, err := ytCaptionDirect(ctx, s.URL)
	if err == nil {
		return b, nil
	}
	u, _ := url.Parse(s.URL)
	id := ""
	if u != nil {
		id = u.Query().Get("v")
	}
	auto := strings.HasPrefix(s.ID, "yt-auto:")
	lang := strings.TrimPrefix(strings.TrimPrefix(s.ID, "yt-auto:"), "yt:")
	if !ytIDRe.MatchString(id) || lang == "" || strings.ContainsAny(lang, " /,") {
		return nil, err
	}
	log.Printf("youtube: caption %s %s: %v; asking yt-dlp", id, lang, err)
	if ytCaptionHook != nil {
		return ytCaptionHook(id, lang, auto)
	}
	return ytCaptionByYtdlp(ctx, id, lang, auto)
}

// ytCaptionDirect asks YouTube straight (not through the proxy) as a browser would.
func ytCaptionDirect(ctx context.Context, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/157.0.0.0 Safari/537.36")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	resp, err := relayClient().Do(req.WithContext(cctx))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("YouTube answered %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err == nil && len(b) == 0 {
		err = fmt.Errorf("YouTube sent an empty caption")
	}
	return b, err
}

// ytCaptionByYtdlp has yt-dlp download one caption file into Alpine's /var/tmp.
func ytCaptionByYtdlp(ctx context.Context, id, lang string, auto bool) ([]byte, error) {
	dir := "/var/tmp/margin-yt/subs"
	if err := os.MkdirAll(alpineRoot+dir, 0o755); err != nil {
		return nil, err
	}
	write := "--write-subs"
	if auto {
		write = "--write-auto-subs"
	}
	out := path.Join(dir, id+"."+lang+".vtt")
	defer os.Remove(alpineRoot + out)
	if _, err := runYtdlp(ctx, "--skip-download", write, "--sub-langs", lang, "--sub-format", "vtt",
		"-o", path.Join(dir, id+".%(ext)s"), "https://www.youtube.com/watch?v="+id); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(alpineRoot + out)
	if err != nil {
		return nil, fmt.Errorf("yt-dlp wrote no caption: %v", err)
	}
	return b, nil
}
