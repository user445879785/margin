package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// YouTube in Playbox (2026-12-03, the user's 30 answers in docs/MARGIN-BACKLOG.md batch 4):
// no Google sign-in; channels are followed on the tablet. Everything YouTube is asked through
// yt-dlp, run inside Alpine with Python and QuickJS (YouTube's player JavaScript must be run to
// get playable addresses; the yt-dlp release file carries the solver). Search and a channel's
// videos are flat lists (fast); a video's page asks for its formats, captions and chapters.
// SponsorBlock (a public list of sponsor segments) is asked by the first 4 hex digits of the
// video id's SHA-256, so the video watched isn't sent.

const (
	ytdlpPath = "/usr/local/bin/yt-dlp" // inside Alpine
	ytdlpURL  = "https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp"
)

// ytVideo is a video in a list or on its page.
type ytVideo struct {
	ID        string  `json:"id"`
	Title     string  `json:"title"`
	Channel   string  `json:"channel,omitempty"`
	ChannelID string  `json:"channelId,omitempty"`
	Duration  float64 `json:"duration,omitempty"`
	Views     int64   `json:"views,omitempty"`
	Uploaded  string  `json:"uploaded,omitempty"` // YYYYMMDD
	Live      bool    `json:"live,omitempty"`
	Img       string  `json:"img,omitempty"` // a picture other than YouTube's thumbnail (films in More like this)
}

func (v ytVideo) thumb() string {
	if v.Img != "" { // a film in the player's More like this sheet
		return v.Img
	}
	return "https://i.ytimg.com/vi/" + v.ID + "/mqdefault.jpg"
}
func (v ytVideo) bigThumb() string { return "https://i.ytimg.com/vi/" + v.ID + "/hqdefault.jpg" }
func (v ytVideo) watchURL() string { return "https://www.youtube.com/watch?v=" + v.ID }

// item is the video as Playbox's library keeps it (Continue Watching, downloads).
func (v ytVideo) item() metaItem {
	return metaItem{ID: "yt:" + v.ID, Type: "youtube", Name: v.Title, Poster: v.thumb(), ReleaseInfo: v.Channel}
}

// ytChapter is a named part of a video (or an episode).
type ytChapter struct {
	Start float64 `json:"start"`
	End   float64 `json:"end,omitempty"`
	Title string  `json:"title"`
}

// ytFormat is one way to get a video, as yt-dlp lists it.
type ytFormat struct {
	ID       string            `json:"format_id"`
	URL      string            `json:"url"`
	Ext      string            `json:"ext"`
	VCodec   string            `json:"vcodec"`
	ACodec   string            `json:"acodec"`
	Height   int               `json:"height"`
	Width    int               `json:"width"`
	FPS      float64           `json:"fps"`
	ABR      float64           `json:"abr"`
	TBR      float64           `json:"tbr"`
	Protocol string            `json:"protocol"`
	Headers  map[string]string `json:"http_headers"`
	// Storyboards (the seek bar's little pictures): format_note "storyboard", one fragment
	// per sheet of Rows x Columns pictures of Width x Height.
	Note      string       `json:"format_note"`
	Rows      int          `json:"rows"`
	Columns   int          `json:"columns"`
	Fragments []ytFragment `json:"fragments"`
}

func (f ytFormat) video() bool { return f.VCodec != "" && f.VCodec != "none" }
func (f ytFormat) audio() bool { return f.ACodec != "" && f.ACodec != "none" }
func (f ytFormat) web() bool   { return f.Protocol == "https" || f.Protocol == "http" }

// ytInfo is a video's page: what it is and how to play it.
type ytInfo struct {
	ytVideo
	Description string
	Chapters    []ytChapter
	Subs        []addonSubtitle // own captions first, then YouTube's automatic ones
	Formats     []ytFormat
	At          time.Time
	Full        bool // asked YouTube's web way (every height), not only the quick VR app's (360p)
	Likes       int64
}

// ytPick is what plays: a picture (with its sound, or a separate sound) at most maxH high.
type ytPick struct {
	video, audio ytFormat
	height       int
}

// ytProbe is what ffprobe would say about a picked YouTube stream, from yt-dlp's own answer,
// so the player skips reading the stream again before it starts (2026-12-11, user: "why does
// it open instant in YouTube but ours takes forever": "Reading the film's details" was a
// second network round of a few seconds, more on a slow line). nil when yt-dlp didn't say
// enough (then ffprobe reads it as before).
func ytProbe(pick ytPick, duration float64) *videoProbe {
	v := pick.video
	if v.Width <= 0 || v.Height <= 0 || v.FPS <= 0 || !strings.HasPrefix(v.VCodec, "avc1") {
		return nil
	}
	p := &videoProbe{duration: duration, w: v.Width, h: v.Height, sar: 1, audio: -1, videoCodec: "h264", pixFmt: "yuv420p"}
	switch v.Ext {
	case "mp4", "m4v":
		p.format = "mov,mp4,m4a,3gp,3g2,mj2"
	case "webm":
		p.format = "matroska,webm"
	default:
		return nil
	}
	fr := strconv.FormatFloat(v.FPS, 'f', -1, 64)
	if math.Abs(v.FPS-math.Round(v.FPS)) > 0.01 { // 29.97 and the like
		fr = strconv.Itoa(int(math.Round(v.FPS))*1000) + "/1001"
	}
	p.rate, p.rateVal = outputRate(fr, fr)
	if pick.audio.URL == "" && v.audio() { // one stream for both: its sound is stream 1
		p.audio = 1
		if strings.HasPrefix(v.ACodec, "mp4a") {
			p.audioCodec = "aac"
		} else {
			p.audioCodec = v.ACodec
		}
	}
	return p
}

// pickFormats chooses the smoothest picture that fits this processor: H.264 (the Atom decodes
// it best), at most maxH rows; a separate sound stream when the picture has none. audioOnly
// wants the sound alone (Listen).
func pickFormats(fs []ytFormat, maxH int, audioOnly bool) (ytPick, bool) {
	var bestA *ytFormat
	for i := range fs {
		f := &fs[i]
		if !f.web() || f.video() || !f.audio() {
			continue
		}
		score := func(f *ytFormat) float64 {
			s := f.ABR
			if strings.HasPrefix(f.ACodec, "mp4a") {
				s += 1000 // AAC is the cheapest to decode
			}
			if f.ABR > 160 {
				s -= 2000
			}
			return s
		}
		if bestA == nil || score(f) > score(bestA) {
			bestA = f
		}
	}
	if audioOnly {
		if bestA != nil {
			return ytPick{audio: *bestA}, true
		}
		for _, f := range fs { // a muxed one will do: its picture is ignored
			if f.web() && f.audio() {
				return ytPick{audio: f}, true
			}
		}
		return ytPick{}, false
	}
	rank := func(f ytFormat) int {
		r := 0
		if strings.HasPrefix(f.VCodec, "avc1") || strings.HasPrefix(f.VCodec, "h264") {
			r += 100000
		}
		if f.Height <= maxH {
			r += 10000 + f.Height
		} else {
			r -= f.Height
		}
		return r
	}
	var best *ytFormat
	for i := range fs {
		f := &fs[i]
		if !f.web() || !f.video() || f.Height <= 0 {
			continue
		}
		if !f.audio() && bestA == nil {
			continue
		}
		if best == nil || rank(*f) > rank(*best) || rank(*f) == rank(*best) && f.audio() && !best.audio() {
			best = f
		}
	}
	if best == nil {
		return ytPick{}, false
	}
	p := ytPick{video: *best, height: best.Height}
	if !best.audio() {
		p.audio = *bestA
	}
	return p, true
}

// --- yt-dlp ------------------------------------------------------------------------------------

var (
	ytdlpMu      sync.Mutex
	ytdlpChecked time.Time // last time a newer yt-dlp was fetched
)

func ytdlpReady() bool {
	_, e1 := os.Stat(alpineRoot + ytdlpPath)
	_, e2 := os.Stat(alpineRoot + "/usr/bin/python3")
	return e1 == nil && e2 == nil
}

// ensureYtdlp installs Python and QuickJS (once) and fetches yt-dlp; a yt-dlp older than a week
// is fetched again (YouTube changes often, and yt-dlp follows).
func ensureYtdlp(say func(string)) error {
	ytdlpMu.Lock()
	defer ytdlpMu.Unlock()
	if say == nil {
		say = func(string) {}
	}
	var pkgs []string
	if _, err := os.Stat(alpineRoot + "/usr/bin/python3"); err != nil {
		pkgs = append(pkgs, "python3")
	}
	if _, err := os.Stat(alpineRoot + "/usr/bin/qjs"); err != nil {
		pkgs = append(pkgs, "quickjs")
	}
	if len(pkgs) > 0 {
		say("Installing " + strings.Join(pkgs, " and ") + " for YouTube (once)…")
		out, err := apkOut(append([]string{"apk", "add"}, pkgs...)...)
		log.Printf("youtube: apk add %v: %v %s", pkgs, err, lastLines(string(out), 3))
		if _, err := os.Stat(alpineRoot + "/usr/bin/python3"); err != nil {
			return fmt.Errorf("Couldn't install Python for YouTube. Is Wi-Fi on? %s", lastLines(string(out), 1))
		}
	}
	st, err := os.Stat(alpineRoot + ytdlpPath)
	if err == nil && time.Since(st.ModTime()) < 7*24*time.Hour {
		return nil
	}
	say("Getting yt-dlp (once, about 3 MB)…")
	if err := fetchYtdlp(); err != nil && st == nil {
		return fmt.Errorf("Couldn't get yt-dlp: %v", shortErr(err))
	}
	return nil
}

// fetchYtdlp downloads the newest yt-dlp over the one there (kept if the download fails).
func fetchYtdlp() error {
	ytdlpChecked = time.Now()
	resp, err := webGetCtx(context.Background(), ytdlpURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	dst := alpineRoot + ytdlpPath
	os.MkdirAll(filepath.Dir(dst), 0o755)
	tmp := dst + ".new"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, resp.Body)
	f.Close()
	if err != nil || n < 500<<10 {
		os.Remove(tmp)
		if err == nil {
			err = errors.New("the download was too small")
		}
		return err
	}
	log.Printf("youtube: yt-dlp fetched (%d KB)", n>>10)
	return os.Rename(tmp, dst)
}

// ytdlpRetired: an error that a newer yt-dlp usually fixes (YouTube changed something).
func ytdlpRetired(msg string) bool {
	m := strings.ToLower(msg)
	for _, s := range []string{"unable to extract", "nsig", "signature", "player response", "update", "http error 403", "no video formats", "requested format is not available"} {
		if strings.Contains(m, s) {
			return true
		}
	}
	return false
}

// ytdlpArgs are the options every run takes.
func ytdlpArgs() []string {
	// The cache keeps YouTube's player code and the signature work done on it between runs:
	// without it (--no-cache-dir until 2026-12-05) every video fetched and solved them again,
	// ~30 s on the Atom before a video started (user's photo: "Asking YouTube… 0:36").
	args := []string{ytdlpPath, "--no-warnings", "--ignore-config", "--cache-dir", "/var/cache/margin-yt-dlp", "--socket-timeout", "20"}
	// Through Margin's proxy only when the PC gives the internet: over Wi-Fi yt-dlp goes
	// straight (bridge 0023, 2026-12-05: through the proxy YouTube answered captions with 429
	// "Too Many Requests", straight they came in seconds; the proxy was also slower).
	if proxyAddr != "" && pcTunnelUp() {
		args = append(args, "--proxy", "http://"+proxyAddr)
	}
	// Node.js (installed for Claude Code) solves YouTube's puzzle much faster than QuickJS
	// (~70 s on the Atom); yt-dlp takes the first of these that works.
	if _, err := os.Stat(alpineRoot + "/usr/bin/node"); err == nil {
		args = append(args, "--js-runtimes", "node")
	}
	if _, err := os.Stat(alpineRoot + "/usr/bin/qjs"); err == nil {
		args = append(args, "--js-runtimes", "quickjs")
	}
	return args
}

// runYtdlpHook lets tests answer instead of yt-dlp.
var runYtdlpHook func(args []string) ([]byte, error)

// runYtdlp runs yt-dlp and returns what it printed; an error carries its last message. A
// failure a newer yt-dlp would fix fetches it (at most once a day) and tries again.
func runYtdlp(ctx context.Context, args ...string) ([]byte, error) {
	if runYtdlpHook != nil {
		return runYtdlpHook(args)
	}
	if err := ensureYtdlp(nil); err != nil {
		return nil, err
	}
	run := func() ([]byte, error) {
		// The warm yt-dlp first (ytzyg_linux.go): no Python start, no import of yt-dlp.
		if out, errs, code, err := ytzygRun(ctx, append(ytdlpArgs()[1:], args...)); err != errYtzygUnreachable {
			if err == nil && code != 0 {
				msg := strings.TrimPrefix(lastLines(strings.TrimSpace(errs), 1), "ERROR: ")
				if msg == "" {
					msg = fmt.Sprintf("exit status %d", code)
				}
				err = errors.New(msg)
			}
			return out, err
		}
		cmd := alpineCtxCmd(ctx, "/usr/bin/python3", append(ytdlpArgs(), args...)...)
		var errb strings.Builder
		cmd.Stderr = &errb
		out, err := cmd.Output()
		if err != nil {
			msg := lastLines(strings.TrimSpace(errb.String()), 1)
			msg = strings.TrimPrefix(msg, "ERROR: ")
			if msg == "" {
				msg = err.Error()
			}
			return out, errors.New(msg)
		}
		return out, nil
	}
	t0 := time.Now()
	out, err := run()
	if err != nil && ctx.Err() == nil && ytdlpRetired(err.Error()) && time.Since(ytdlpChecked) > 24*time.Hour {
		log.Printf("youtube: %v: fetching a newer yt-dlp", err)
		ytdlpMu.Lock()
		ferr := fetchYtdlp()
		ytdlpMu.Unlock()
		if ferr == nil {
			out, err = run()
		}
	}
	log.Printf("youtube: yt-dlp %s: %d KB in %.1f s (%v)", ytArgsShort(args), len(out)>>10, time.Since(t0).Seconds(), err)
	return out, err
}

func ytArgsShort(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[len(args)-1]
}

// --- lists -------------------------------------------------------------------------------------

type ytFlat struct {
	Entries []ytFlatEntry `json:"entries"`
}

type ytFlatEntry struct {
	ID         string  `json:"id"`
	Title      string  `json:"title"`
	URL        string  `json:"url"`
	Duration   float64 `json:"duration"`
	Channel    string  `json:"channel"`
	ChannelID  string  `json:"channel_id"`
	Uploader   string  `json:"uploader"`
	ViewCount  int64   `json:"view_count"`
	LiveStatus string  `json:"live_status"`
	Type       string  `json:"ie_key"`
	UploadDate string  `json:"upload_date"`
	Timestamp  int64   `json:"timestamp"`
}

// parseFlat reads a flat list: videos only, Shorts and upcoming streams left out.
func parseFlat(b []byte) ([]ytVideo, error) {
	var fl ytFlat
	if err := json.Unmarshal(b, &fl); err != nil {
		return nil, err
	}
	var out []ytVideo
	for _, e := range fl.Entries {
		if len(e.ID) != 11 || strings.Contains(e.URL, "/shorts/") || e.LiveStatus == "is_upcoming" {
			continue
		}
		if e.Duration > 0 && e.Duration <= 60 { // a Short listed as a video
			continue
		}
		ch := e.Channel
		if ch == "" {
			ch = e.Uploader
		}
		up := e.UploadDate
		if up == "" && e.Timestamp > 0 {
			up = time.Unix(e.Timestamp, 0).Format("20060102")
		}
		out = append(out, ytVideo{ID: e.ID, Title: e.Title, Channel: ch, ChannelID: e.ChannelID, Duration: e.Duration,
			Views: e.ViewCount, Uploaded: up, Live: e.LiveStatus == "is_live"})
	}
	return out, nil
}

// ytSearch asks YouTube for videos matching q (its own search first, youtube_inner.go).
func ytSearch(ctx context.Context, q string, n int) ([]ytVideo, error) {
	return ytSearchFast(ctx, q, n)
}

// ytSearchYtdlp is yt-dlp's flat search (no dates).
func ytSearchYtdlp(ctx context.Context, q string, n int) ([]ytVideo, error) {
	out, err := runYtdlp(ctx, "-J", "--flat-playlist", fmt.Sprintf("ytsearch%d:%s", n, q))
	if err != nil {
		return nil, err
	}
	return parseFlat(out)
}

// ytForYouSeeds are the searches recommendations come from: the channels watched most
// recently (3) and the newest video's title; none = no history yet.
func ytForYouSeeds(hist []ytVideo, topics []string) []string {
	var seeds []string
	seen := map[string]bool{}
	for _, v := range hist {
		if len(seeds) == 3 {
			break
		}
		if ch := strings.TrimSpace(v.Channel); ch != "" && !seen[strings.ToLower(ch)] {
			seen[strings.ToLower(ch)] = true
			seeds = append(seeds, ch)
		}
	}
	if len(hist) > 0 {
		words := strings.Fields(hist[0].Title)
		if len(words) > 6 {
			words = words[:6]
		}
		if t := strings.Join(words, " "); t != "" {
			seeds = append(seeds, t)
		}
	}
	if len(seeds) < 3 && len(topics) > 0 {
		seeds = append(seeds, topics[0])
	}
	return seeds
}

// ytForYou: recommendations from the watch history (searches seeded by it, taken in turns,
// watched videos left out); with no history yet, the week's most watched.
func ytForYou(ctx context.Context) ([]ytVideo, error) {
	var hist []ytVideo
	var topics []string
	ytData.do(func() {
		hist = append(hist, ytData.History...)
		topics = append(topics, ytData.Topics...)
	})
	seeds := ytForYouSeeds(hist, topics)
	if len(seeds) == 0 {
		return ytTrending(ctx)
	}
	watched := map[string]bool{}
	for _, v := range hist {
		watched[v.ID] = true
	}
	var lists [][]ytVideo
	var lastErr error
	// What YouTube itself puts beside the videos watched last; searches only make up for it.
	if runYtdlpHook == nil || relatedInTests { // tests fake yt-dlp: no real YouTube calls
		n := 0
		for _, v := range hist[:min(len(hist), 5)] {
			vs, err := ytRelatedHook(ctx, v.ID)
			if err != nil {
				lastErr = err
				continue
			}
			lists = append(lists, vs)
			n += len(vs)
		}
		if n >= 20 {
			seeds = nil
		}
	}
	for _, q := range seeds {
		vs, err := ytSearch(ctx, q, 10)
		if err != nil {
			lastErr = err
			continue
		}
		lists = append(lists, vs)
	}
	var out []ytVideo
	seen := map[string]bool{}
	for i := 0; i < 10; i++ {
		for _, l := range lists {
			if i < len(l) && !watched[l[i].ID] && !seen[l[i].ID] {
				seen[l[i].ID] = true
				out = append(out, l[i])
			}
		}
	}
	if len(out) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return out[:min(len(out), 30)], nil
}

// ytTrending: YouTube's trending page; when YouTube has none, the most watched of this week.
func ytTrending(ctx context.Context) ([]ytVideo, error) {
	out, err := runYtdlp(ctx, "-J", "--flat-playlist", "--playlist-end", "30", "https://www.youtube.com/feed/trending")
	if err == nil {
		if vs, perr := parseFlat(out); perr == nil && len(vs) > 0 {
			return vs, nil
		}
	}
	out, err = runYtdlp(ctx, "-J", "--flat-playlist", "--playlist-end", "30",
		"https://www.youtube.com/results?search_query=%2A&sp=CAMSAggD") // sorted by views, this week
	if err != nil {
		return nil, err
	}
	return parseFlat(out)
}

// ytChannelVideos lists a channel's newest videos (its Videos tab: no Shorts).
func ytChannelVideos(ctx context.Context, channelID string, n int) ([]ytVideo, error) {
	out, err := runYtdlp(ctx, "-J", "--flat-playlist", "--playlist-end", strconv.Itoa(n),
		"https://www.youtube.com/channel/"+channelID+"/videos")
	if err != nil {
		return nil, err
	}
	vs, err := parseFlat(out)
	var head struct {
		Channel   string `json:"channel"`
		ChannelID string `json:"channel_id"`
		Title     string `json:"title"`
	}
	json.Unmarshal(out, &head)
	for i := range vs {
		if vs[i].Channel == "" {
			vs[i].Channel = head.Channel
		}
		if vs[i].ChannelID == "" {
			vs[i].ChannelID = channelID
		}
	}
	if err == nil && runYtdlpHook == nil {
		ytChannelDates(ctx, channelID, vs)
	}
	return vs, err
}

// ytChannelDates fills in when each video came out (yt-dlp's flat channel list has no dates;
// 2026-12-11, the user: "see how recent the video is") from the channel's own feed, which has
// its 15 newest with their dates and views. Older videos stay without.
func ytChannelDates(ctx context.Context, channelID string, vs []ytVideo) {
	need := false
	for _, v := range vs {
		need = need || v.Uploaded == ""
	}
	if !need {
		return
	}
	dates, views := map[string]string{}, map[string]int64{}
	ytChannelDatesInto(ctx, channelID, dates, views)
	for i := range vs {
		if d := dates[vs[i].ID]; d != "" && vs[i].Uploaded == "" {
			vs[i].Uploaded = d
		}
		if n := views[vs[i].ID]; n > 0 && vs[i].Views == 0 {
			vs[i].Views = n
		}
	}
}

// ytChannelDatesInto reads the channel's feed into dates and views, by video id.
func ytChannelDatesInto(ctx context.Context, channelID string, dates map[string]string, views map[string]int64) {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, "GET", ytInnerBase+"/feeds/videos.xml?channel_id="+url.QueryEscape(channelID), nil)
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", ytInnerUA)
	resp, err := relayClient().Do(req)
	if err != nil {
		log.Printf("youtube: channel feed: %v", err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Printf("youtube: channel feed answered %s", resp.Status)
		return
	}
	d, v := parseChannelFeed(io.LimitReader(resp.Body, 2<<20))
	for k := range d {
		dates[k], views[k] = d[k], v[k]
	}
}

// parseChannelFeed reads a channel's Atom feed: each video's date (YYYYMMDD) and views.
func parseChannelFeed(r io.Reader) (map[string]string, map[string]int64) {
	var feed struct {
		Entries []struct {
			ID        string `xml:"videoId"`
			Published string `xml:"published"`
			Group     struct {
				Community struct {
					Stats struct {
						Views int64 `xml:"views,attr"`
					} `xml:"statistics"`
				} `xml:"community"`
			} `xml:"group"`
		} `xml:"entry"`
	}
	dates, views := map[string]string{}, map[string]int64{}
	if err := xml.NewDecoder(r).Decode(&feed); err != nil {
		return dates, views
	}
	for _, e := range feed.Entries {
		if t, err := time.Parse(time.RFC3339, e.Published); err == nil {
			dates[e.ID] = t.Format("20060102")
		}
		views[e.ID] = e.Group.Community.Stats.Views
	}
	return dates, views
}

// --- a video's page ----------------------------------------------------------------------------

type ytFull struct {
	ID          string                     `json:"id"`
	Title       string                     `json:"title"`
	Channel     string                     `json:"channel"`
	ChannelID   string                     `json:"channel_id"`
	Uploader    string                     `json:"uploader"`
	Duration    float64                    `json:"duration"`
	ViewCount   int64                      `json:"view_count"`
	UploadDate  string                     `json:"upload_date"`
	Description string                     `json:"description"`
	LiveStatus  string                     `json:"live_status"`
	Chapters    []ytChapterJSON            `json:"chapters"`
	Formats     []ytFormat                 `json:"formats"`
	Subtitles   map[string][]ytSubtitleRef `json:"subtitles"`
	Automatic   map[string][]ytSubtitleRef `json:"automatic_captions"`
	Language    string                     `json:"language"`
	LikeCount   int64                      `json:"like_count"`
}

type ytChapterJSON struct {
	StartTime float64 `json:"start_time"`
	EndTime   float64 `json:"end_time"`
	Title     string  `json:"title"`
}

type ytSubtitleRef struct {
	Ext  string `json:"ext"`
	URL  string `json:"url"`
	Name string `json:"name"`
}

// parseInfo reads yt-dlp's answer for one video.
func parseInfo(b []byte) (*ytInfo, error) {
	var f ytFull
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	if f.ID == "" {
		return nil, errors.New("YouTube didn't say what this video is")
	}
	ch := f.Channel
	if ch == "" {
		ch = f.Uploader
	}
	in := &ytInfo{ytVideo: ytVideo{ID: f.ID, Title: f.Title, Channel: ch, ChannelID: f.ChannelID, Duration: f.Duration,
		Views: f.ViewCount, Uploaded: f.UploadDate, Live: f.LiveStatus == "is_live"},
		Description: f.Description, Formats: f.Formats, At: time.Now(), Likes: f.LikeCount}
	for _, c := range f.Chapters {
		in.Chapters = append(in.Chapters, ytChapter{Start: c.StartTime, End: c.EndTime, Title: c.Title})
	}
	in.Subs = append(subRefs(f.Subtitles, "", false), subRefs(f.Automatic, f.Language, true)...)
	return in, nil
}

// subRefs keeps one WebVTT file per language. Automatic captions come in every language
// YouTube can translate to: only the spoken one is kept (no translation, the user's choice).
func subRefs(m map[string][]ytSubtitleRef, spoken string, auto bool) []addonSubtitle {
	var langs []string
	for l := range m {
		langs = append(langs, l)
	}
	sort.Strings(langs)
	var out []addonSubtitle
	root := func(l string) string {
		r, _, _ := strings.Cut(strings.TrimSuffix(l, "-orig"), "-")
		return strings.ToLower(r)
	}
	// The spoken language, matched on its root ("en-US" spoken, "en" or "en-orig" captions).
	keep := func(l string) bool {
		if spoken != "" {
			return root(l) == root(spoken)
		}
		return strings.HasSuffix(l, "-orig")
	}
	if auto {
		found := false
		for _, l := range langs {
			found = found || keep(l)
		}
		if !found { // nothing matched: YouTube's original track, else English (2026-12-11, user:
			// "add the auto generated subtitles by YouTube when none are there")
			keep = func(l string) bool { return strings.HasSuffix(l, "-orig") }
			for _, l := range langs {
				found = found || keep(l)
			}
			if !found {
				keep = func(l string) bool { return l == "en" }
			}
		}
	}
	for _, l := range langs {
		if l == "live_chat" {
			continue
		}
		base := strings.TrimSuffix(l, "-orig")
		if auto && !keep(l) {
			continue
		}
		for _, r := range m[l] {
			if r.Ext != "vtt" || r.URL == "" || auto && strings.Contains(r.URL, "tlang=") {
				continue
			}
			id := "yt:" + l
			if auto {
				id = "yt-auto:" + l
			}
			sub := addonSubtitle{ID: id, URL: r.URL, Lang: base}
			dup := -1
			for k := range out {
				if auto && out[k].Lang == base {
					dup = k
				}
			}
			switch {
			case dup < 0:
				out = append(out, sub)
			case strings.HasSuffix(l, "-orig"): // the original track beats a copy of it
				out[dup] = sub
			}
			break
		}
	}
	return out
}

var (
	ytInfoMu    sync.Mutex
	ytInfoCache = map[string]*ytInfo{}
	ytInfoBusy  map[string]chan struct{} // being asked now, closed when the answer is in
)

// ytFastClient is the YouTube app yt-dlp poses as first for a video's addresses.
// Empty since 2026-12-05 (bridge 0020): without a PO token android_vr's addresses serve the
// first MB and then answer 403, so videos failed with "5XX" through the relay. The web way
// (Node solves the puzzle) is the one that plays.
var ytFastClient = ""

// ytVideoInfo is a video's page, the quickest way: YouTube's VR app's addresses need no
// JavaScript puzzle solved (12-30 s on the Atom, bridge orders 0007-0008, 2026-12-05) but only
// give 360p; the web way (every height) made yt-dlp solve a puzzle, ~84 s with QuickJS, past the
// player's limit: "Asking YouTube" for ever. So a video starts at 360p and ytFullInfo fetches
// the rest while it plays. Addresses expire after a few hours, so they're asked again then.
func ytVideoInfo(ctx context.Context, id string) (*ytInfo, error) {
	return ytInfoGet(ctx, id, false)
}

// ytFullInfo is the web way's page: every height.
func ytFullInfo(ctx context.Context, id string) (*ytInfo, error) {
	return ytInfoGet(ctx, id, true)
}

func ytInfoGet(ctx context.Context, id string, full bool) (*ytInfo, error) {
	key := id
	if full {
		key += "#full"
	}
	for {
		ytInfoMu.Lock()
		if in := ytInfoCache[id]; in != nil && time.Since(in.At) < 2*time.Hour && (in.Full || !full) {
			ytInfoMu.Unlock()
			return in, nil
		}
		// Already being asked (the video's page asks as it opens; Play right after it must not
		// start a second yt-dlp, which would halve the speed of both): wait for that answer.
		wait := ytInfoBusy[key]
		if wait == nil {
			if ytInfoBusy == nil {
				ytInfoBusy = map[string]chan struct{}{}
			}
			ytInfoBusy[key] = make(chan struct{})
			ytInfoMu.Unlock()
			break
		}
		ytInfoMu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	defer func() {
		ytInfoMu.Lock()
		close(ytInfoBusy[key])
		delete(ytInfoBusy, key)
		ytInfoMu.Unlock()
	}()
	watch := "https://www.youtube.com/watch?v=" + id
	var in *ytInfo
	err := errors.New("")
	if !full && ytFastClient != "" {
		var out []byte
		out, err = runYtdlp(ctx, "--extractor-args", "youtube:player_client="+ytFastClient, "-J", "--no-playlist", watch)
		if err == nil {
			in, err = parseInfo(out)
			if err == nil {
				if _, ok := pickFormats(in.Formats, 1080, false); !ok {
					err = errors.New("no playable picture from " + ytFastClient)
				}
			}
		}
		if err != nil && ctx.Err() == nil {
			log.Printf("youtube: %s: %v; asking the web way", id, err)
		}
	}
	if err != nil && ctx.Err() == nil {
		// Without YouTube's HLS lists: Margin plays the plain https formats only, and fetching
		// the m3u8 list cost ~2 s of a ~10 s open (bridge 0028). A live stream has nothing but
		// HLS, so a page with no playable picture is asked again the full way.
		for _, extra := range [][]string{{"--extractor-args", "youtube:skip=hls"}, nil} {
			var out []byte
			out, err = runYtdlp(ctx, append(extra, "-J", "--no-playlist", watch)...)
			if err == nil {
				in, err = parseInfo(out)
				if err == nil {
					in.Full = true
					if _, ok := pickFormats(in.Formats, 4320, false); !ok && extra != nil {
						err = errors.New("no plain formats")
					}
				}
			}
			if err == nil || ctx.Err() != nil {
				break
			}
		}
	}
	if err != nil {
		return nil, err
	}
	ytInfoMu.Lock()
	if len(ytInfoCache) > 40 {
		ytInfoCache = map[string]*ytInfo{}
	}
	if old := ytInfoCache[id]; old == nil || in.Full || !old.Full {
		ytInfoCache[id] = in
	}
	ytInfoMu.Unlock()
	return in, nil
}

// --- SponsorBlock ----------------------------------------------------------------------------

// sbSegment is a stretch to skip: a sponsor read, a self-promotion, a "like and subscribe".
type sbSegment struct {
	Start, End float64
	Category   string
}

var sbCategories = []string{"sponsor", "selfpromo", "interaction", "intro"}

var sponsorBase = "https://sponsor.ajay.app"

// sponsorSegments asks SponsorBlock by the first 4 hex digits of the id's SHA-256 (k-anonymity:
// the answer holds many videos; ours is picked out here).
func sponsorSegments(ctx context.Context, id string) ([]sbSegment, error) {
	h := sha256.Sum256([]byte(id))
	prefix := hex.EncodeToString(h[:])[:4]
	cats, _ := json.Marshal(sbCategories)
	u := sponsorBase + "/api/skipSegments/" + prefix + "?categories=" + url.QueryEscape(string(cats))
	resp, err := webGetCtx(ctx, u)
	if err != nil {
		var se *httpStatusError
		if errors.As(err, &se) && strings.Contains(se.status, "404") {
			return nil, nil // no segments for any video with that prefix
		}
		return nil, err
	}
	defer resp.Body.Close()
	return parseSponsor(io.LimitReader(resp.Body, 4<<20), id)
}

func parseSponsor(r io.Reader, id string) ([]sbSegment, error) {
	var list []struct {
		VideoID  string `json:"videoID"`
		Segments []struct {
			Segment    [2]float64 `json:"segment"`
			Category   string     `json:"category"`
			ActionType string     `json:"actionType"`
		} `json:"segments"`
	}
	if err := json.NewDecoder(r).Decode(&list); err != nil {
		return nil, err
	}
	var out []sbSegment
	for _, v := range list {
		if v.VideoID != id {
			continue
		}
		for _, s := range v.Segments {
			if s.ActionType != "" && s.ActionType != "skip" || s.Segment[1]-s.Segment[0] < 1 {
				continue
			}
			out = append(out, sbSegment{s.Segment[0], s.Segment[1], s.Category})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out, nil
}

// skipTo is where to jump if t is inside a segment (-1: not in one). A segment is skipped
// only in its first 2 seconds, so seeking back into one plays it (a choice made on purpose).
func skipTo(segs []sbSegment, t float64) (float64, string) {
	for _, s := range segs {
		if t >= s.Start && t < s.Start+2 && t < s.End-0.5 {
			return s.End, s.Category
		}
	}
	return -1, ""
}

var sbNames = map[string]string{"sponsor": "sponsor", "selfpromo": "self-promotion", "interaction": "reminder", "intro": "intro"}

// --- captions --------------------------------------------------------------------------------

// fixRollingCues turns YouTube's automatic captions into plain cues: each of its cues repeats
// the line before and the next one rolls in word by word (tags stripped by parseSubtitles),
// so each line would show twice. Keep each cue's new lines only, and drop the 10 ms joints.
func fixRollingCues(cues []subCue) []subCue {
	var out []subCue
	prev := map[string]bool{}
	for _, c := range cues {
		if c.end-c.start < 0.05 {
			continue
		}
		var keep []string
		for _, l := range strings.Split(c.text, "\n") {
			if !prev[l] {
				keep = append(keep, l)
			}
		}
		prev = map[string]bool{}
		for _, l := range strings.Split(c.text, "\n") {
			prev[l] = true
		}
		if len(keep) == 0 {
			if n := len(out); n > 0 && c.end > out[n-1].end {
				out[n-1].end = c.end // the same line stays up
			}
			continue
		}
		out = append(out, subCue{c.start, c.end, strings.Join(keep, "\n")})
	}
	// Rolling cues overlap: each ends when the next begins, so lines don't stack up.
	for i := 0; i+1 < len(out); i++ {
		if out[i].end > out[i+1].start {
			out[i].end = out[i+1].start
		}
	}
	return out
}

// --- what's kept -------------------------------------------------------------------------------

// ytChannel is a channel followed on the tablet.
type ytChannel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type ytStore struct {
	mu       sync.Mutex
	writer   laterWrite
	loaded   bool
	Channels []ytChannel           `json:"channels"`
	Topics   []string              `json:"topics"`
	Speeds   map[string]float64    `json:"speeds,omitempty"` // by channel id
	Lists    map[string]ytList     `json:"lists,omitempty"`  // rows kept for the next start
	History  []ytVideo             `json:"history,omitempty"`
	Files    map[string]ytDownload `json:"files,omitempty"` // downloaded videos, by id
}

type ytList struct {
	Videos []ytVideo `json:"videos"`
	At     time.Time `json:"at"`
}

type ytDownload struct {
	Path  string  `json:"path"`
	Video ytVideo `json:"video"`
}

var ytData = &ytStore{}

func (s *ytStore) path() string { return filepath.Join(playboxDir, "youtube.json") }

func (s *ytStore) loadLocked() {
	if s.loaded {
		return
	}
	s.loaded = true
	if b, err := os.ReadFile(s.path()); err == nil {
		json.Unmarshal(b, s)
	}
	if s.Speeds == nil {
		s.Speeds = map[string]float64{}
	}
	if s.Lists == nil {
		s.Lists = map[string]ytList{}
	}
	if s.Files == nil {
		s.Files = map[string]ytDownload{}
	}
}

// saveLocked writes it in the background (off the touch path).
func (s *ytStore) saveLocked() {
	b, _ := json.Marshal(s)
	s.writer.write(s.path(), b)
}

// laterWrite writes a file in the background, newest first: one writer per file, so an older
// version never lands after a newer one.
type laterWrite struct {
	mu      sync.Mutex
	pending []byte
	busy    bool
}

func (w *laterWrite) write(path string, b []byte) {
	w.mu.Lock()
	w.pending = b
	if w.busy {
		w.mu.Unlock()
		return
	}
	w.busy = true
	w.mu.Unlock()
	go func() {
		for {
			w.mu.Lock()
			b := w.pending
			w.pending = nil
			if b == nil {
				w.busy = false
				w.mu.Unlock()
				return
			}
			w.mu.Unlock()
			os.MkdirAll(filepath.Dir(path), 0o755)
			tmp := path + ".tmp"
			if os.WriteFile(tmp, b, 0o644) == nil {
				os.Rename(tmp, path)
			}
		}
	}()
}

func (s *ytStore) do(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	f()
}

func (s *ytStore) following(id string) bool {
	on := false
	s.do(func() {
		for _, c := range s.Channels {
			on = on || c.ID == id
		}
	})
	return on
}

// toggleFollow follows a channel, or stops. True if it's followed now.
func (s *ytStore) toggleFollow(id, name string) bool {
	on := false
	s.do(func() {
		for i, c := range s.Channels {
			if c.ID == id {
				s.Channels = append(s.Channels[:i], s.Channels[i+1:]...)
				delete(s.Lists, "ch:"+id)
				s.saveLocked()
				return
			}
		}
		s.Channels = append(s.Channels, ytChannel{id, name})
		on = true
		s.saveLocked()
	})
	return on
}

func (s *ytStore) speed(channel string) float64 {
	v := 1.0
	s.do(func() {
		if x := s.Speeds[channel]; x > 0 {
			v = x
		}
	})
	return v
}

func (s *ytStore) setSpeed(channel string, v float64) {
	if channel == "" {
		return
	}
	s.do(func() {
		if v == 1 {
			delete(s.Speeds, channel)
		} else {
			s.Speeds[channel] = v
		}
		s.saveLocked()
	})
}

func (s *ytStore) list(key string) (ytList, bool) {
	var l ytList
	var ok bool
	s.do(func() { l, ok = s.Lists[key] })
	return l, ok
}

func (s *ytStore) setList(key string, vs []ytVideo) {
	s.do(func() {
		s.Lists[key] = ytList{vs, time.Now()}
		s.saveLocked()
	})
}

// watched puts a video first in the history (100 kept).
func (s *ytStore) watched(v ytVideo) {
	s.do(func() {
		h := []ytVideo{v}
		for _, x := range s.History {
			if x.ID != v.ID {
				h = append(h, x)
			}
		}
		s.History = h[:min(len(h), 100)]
		s.saveLocked()
	})
}

func (s *ytStore) addTopic(t string) {
	t = strings.TrimSpace(t)
	if t == "" {
		return
	}
	s.do(func() {
		for _, x := range s.Topics {
			if strings.EqualFold(x, t) {
				return
			}
		}
		s.Topics = append(s.Topics, t)
		s.saveLocked()
	})
}

func (s *ytStore) removeTopic(t string) {
	s.do(func() {
		for i, x := range s.Topics {
			if x == t {
				s.Topics = append(s.Topics[:i], s.Topics[i+1:]...)
				delete(s.Lists, "topic:"+t)
				break
			}
		}
		s.saveLocked()
	})
}

// --- downloads ----------------------------------------------------------------------------------

// ytGet is a video being saved to the tablet by yt-dlp.
type ytGet struct {
	v      ytVideo
	mu     sync.Mutex
	frac   float64
	part   int   // 1 the picture, 2 the sound
	got    int64 // of the part being downloaded
	size   int64
	speed  float64 // bytes a second, as yt-dlp says
	state  string  // "downloading", "saved", "failed", "cancelled"
	err    string
	path   string
	cancel context.CancelFunc
}

func (g *ytGet) status() (float64, string, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.frac, g.state, g.err
}

// ytDownloadsDir: YouTube videos go next to the films, in their own folder.
func ytDownloadsDir() string { return filepath.Join(moviesDir, "YouTube") }

// startYtDownload saves the video as one MP4 (picture and sound joined by ffmpeg), the same
// smooth size the player picks.
func startYtDownload(v ytVideo, changed func()) *ytGet {
	ctx, cancel := context.WithCancel(context.Background())
	g := &ytGet{v: v, state: "downloading", cancel: cancel}
	go func() {
		err := g.run(ctx, changed)
		g.mu.Lock()
		switch {
		case ctx.Err() != nil:
			g.state = "cancelled"
		case err != nil:
			g.state, g.err = "failed", err.Error()
		default:
			g.state, g.frac = "saved", 1
		}
		g.mu.Unlock()
		if err == nil && ctx.Err() == nil {
			ytData.do(func() {
				ytData.Files[v.ID] = ytDownload{g.path, v}
				ytData.saveLocked()
			})
			pbLib.addDownload(pbDownload{Path: g.path, Name: v.Title, ID: "yt:" + v.ID, Type: "youtube", Poster: v.thumb(), Added: time.Now()})
		}
		if changed != nil {
			changed()
		}
	}()
	return g
}

func (g *ytGet) run(ctx context.Context, changed func()) error {
	if err := ensureYtdlp(nil); err != nil {
		return err
	}
	dir := ytDownloadsDir()
	os.MkdirAll(dir, 0o755)
	g.path = freeFilmName(dir, safeFileName(g.v.Title), ".mp4")
	// yt-dlp runs inside Alpine, which doesn't see the tablet's storage: it writes in Alpine's
	// own folder (on the same /data), then the file is moved to Movies.
	work := "/var/tmp/margin-yt"
	os.MkdirAll(alpineRoot+work, 0o755)
	inside := work + "/" + g.v.ID + ".mp4"
	os.Remove(alpineRoot + inside)
	ff := filepath.Dir(ffmpegPath())
	args := append(ytdlpArgs(), "--newline", "--no-part", "--no-playlist",
		"-f", "bv*[height<=480][vcodec^=avc1]+ba[ext=m4a]/b[height<=480]/bv*[height<=480]+ba/b",
		"--merge-output-format", "mp4", "--ffmpeg-location", ff, "-o", inside, g.v.watchURL())
	cmd := alpineCtxCmd(ctx, "/usr/bin/python3", args...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var errs lineRing
	ep, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		return err
	}
	go logLines(ep, "yt-dlp", &errs)
	// Two downloads (picture, then sound): the first is 0-90%, the second the rest.
	part := 0
	sc := bufio.NewScanner(out)
	last := time.Time{}
	for sc.Scan() {
		l := sc.Text()
		if strings.HasPrefix(l, "[download] Destination") {
			part++
		}
		if pct, ok := downloadPercent(l); ok {
			f := pct / 100
			if part >= 2 {
				f = 0.9 + f*0.1
			} else {
				f *= 0.9
			}
			size, speed := ytProgress(l)
			g.mu.Lock()
			g.frac, g.part, g.speed = f, max(part, 1), speed
			if size > 0 {
				g.size, g.got = size, int64(float64(size)*pct/100)
			}
			g.mu.Unlock()
			if changed != nil && time.Since(last) > 2*time.Second {
				last = time.Now()
				changed()
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		os.Remove(alpineRoot + inside)
		if m := strings.TrimPrefix(errs.last(), "ERROR: "); m != "" {
			return errors.New(m)
		}
		return err
	}
	return moveFile(alpineRoot+inside, g.path)
}

// moveFile renames, or copies when the two are on different file systems.
func moveFile(from, to string) error {
	if os.Rename(from, to) == nil {
		return nil
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(to)
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Remove(from)
}

// downloadPercent reads "[download]  42.3% of ..." lines.
func downloadPercent(l string) (float64, bool) {
	if !strings.HasPrefix(l, "[download]") {
		return 0, false
	}
	for _, w := range strings.Fields(l) {
		if strings.HasSuffix(w, "%") {
			v, err := strconv.ParseFloat(strings.TrimSuffix(w, "%"), 64)
			return v, err == nil
		}
	}
	return 0, false
}

// ytSuggestBase answers search suggestions (tests replace it).
var ytSuggestBase = "https://suggestqueries.google.com/complete/search?client=firefox&ds=yt&q="

// ytSuggest: YouTube's search suggestions for q (a fraction of a second; a real search through
// yt-dlp takes ~12 s on the tablet).
func ytSuggest(ctx context.Context, q string) ([]string, error) {
	resp, err := webGetCtx(ctx, ytSuggestBase+url.QueryEscape(q))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var raw []json.RawMessage
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&raw); err != nil {
		return nil, err
	}
	if len(raw) < 2 {
		return nil, errors.New("no suggestions")
	}
	var out []string
	if err := json.Unmarshal(raw[1], &out); err != nil {
		return nil, err
	}
	return out, nil
}
