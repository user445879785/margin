package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseFlatDropsShorts(t *testing.T) {
	b := []byte(`{"entries":[
		{"id":"aaaaaaaaaaa","title":"Long talk","url":"https://www.youtube.com/watch?v=aaaaaaaaaaa","duration":3600,"channel":"Chan","channel_id":"UC1","view_count":12000},
		{"id":"bbbbbbbbbbb","title":"A short","url":"https://www.youtube.com/shorts/bbbbbbbbbbb","duration":30},
		{"id":"ccccccccccc","title":"Tiny","url":"https://www.youtube.com/watch?v=ccccccccccc","duration":45},
		{"id":"UCxyz","title":"A channel","url":"https://www.youtube.com/channel/UCxyz"},
		{"id":"ddddddddddd","title":"Soon","live_status":"is_upcoming"},
		{"id":"eeeeeeeeeee","title":"No length yet","uploader":"Up","timestamp":1764720000}]}`)
	vs, err := parseFlat(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 2 || vs[0].ID != "aaaaaaaaaaa" || vs[0].Channel != "Chan" || vs[0].Views != 12000 || vs[1].Channel != "Up" || vs[1].Uploaded == "" {
		t.Fatalf("got %+v", vs)
	}
}

func TestPickFormatsSmoothest(t *testing.T) {
	fs := []ytFormat{
		{ID: "18", URL: "u18", VCodec: "avc1.42001E", ACodec: "mp4a.40.2", Height: 360, Protocol: "https"},
		{ID: "135", URL: "u135", VCodec: "avc1.4d401e", ACodec: "none", Height: 480, Protocol: "https"},
		{ID: "136", URL: "u136", VCodec: "avc1.4d401f", ACodec: "none", Height: 720, Protocol: "https"},
		{ID: "244", URL: "u244", VCodec: "vp9", ACodec: "none", Height: 480, Protocol: "https"},
		{ID: "140", URL: "u140", VCodec: "none", ACodec: "mp4a.40.2", ABR: 129, Protocol: "https"},
		{ID: "251", URL: "u251", VCodec: "none", ACodec: "opus", ABR: 140, Protocol: "https"},
		{ID: "hls", URL: "m3u8", VCodec: "avc1", ACodec: "mp4a", Height: 480, Protocol: "m3u8_native"},
	}
	p, ok := pickFormats(fs, 480, false)
	if !ok || p.video.ID != "135" || p.audio.ID != "140" || p.height != 480 {
		t.Fatalf("480: %+v", p)
	}
	p, ok = pickFormats(fs, 360, false)
	if !ok || p.video.ID != "18" || p.audio.ID != "" {
		t.Fatalf("360 should be the muxed one: %+v", p)
	}
	p, ok = pickFormats(fs, 480, true)
	if !ok || p.audio.ID != "140" || p.video.ID != "" {
		t.Fatalf("listen: %+v", p)
	}
	if _, ok := pickFormats(nil, 480, false); ok {
		t.Fatal("nothing to pick")
	}
}

func TestParseInfoCaptionsAndChapters(t *testing.T) {
	b, _ := json.Marshal(map[string]any{
		"id": "aaaaaaaaaaa", "title": "T", "channel": "C", "channel_id": "UC1", "duration": 600, "language": "en",
		"chapters":  []map[string]any{{"start_time": 0, "end_time": 60, "title": "Intro"}, {"start_time": 60, "end_time": 600, "title": "Main"}},
		"subtitles": map[string]any{"fr": []map[string]any{{"ext": "json3", "url": "x"}, {"ext": "vtt", "url": "own-fr"}}},
		"automatic_captions": map[string]any{
			"en":      []map[string]any{{"ext": "vtt", "url": "auto-en"}},
			"de":      []map[string]any{{"ext": "vtt", "url": "auto-de&tlang=de"}},
			"en-orig": []map[string]any{{"ext": "vtt", "url": "auto-en-orig"}},
		},
		"formats": []map[string]any{{"format_id": "18", "url": "u", "vcodec": "avc1", "acodec": "mp4a", "height": 360, "protocol": "https",
			"http_headers": map[string]string{"User-Agent": "UA/1"}}},
	})
	in, err := parseInfo(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(in.Chapters) != 2 || in.Chapters[1].Title != "Main" || in.Formats[0].Headers["User-Agent"] != "UA/1" {
		t.Fatalf("info %+v", in)
	}
	var ids []string
	for _, s := range in.Subs {
		ids = append(ids, s.ID+"="+s.URL)
	}
	got := strings.Join(ids, " ")
	if got != "yt:fr=own-fr yt-auto:en-orig=auto-en-orig" { // one English: the original track
		t.Fatalf("captions: %s", got)
	}
}

func TestSponsorSegmentsByPrefix(t *testing.T) {
	id := "dQw4w9WgXcQ"
	h := sha256.Sum256([]byte(id))
	prefix := hex.EncodeToString(h[:])[:4]
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Path
		fmt.Fprintf(w, `[{"videoID":"other","segments":[{"segment":[1,50],"category":"sponsor"}]},
			{"videoID":%q,"segments":[{"segment":[30,60],"category":"sponsor","actionType":"skip"},{"segment":[5,5.5],"category":"intro"},
			{"segment":[100,110],"category":"selfpromo","actionType":"mute"},{"segment":[10,20],"category":"interaction"}]}]`, id)
	}))
	defer srv.Close()
	old, oldClient := sponsorBase, webClient
	sponsorBase, webClient = srv.URL, func() *http.Client { return srv.Client() }
	defer func() { sponsorBase, webClient = old, oldClient }()
	segs, err := sponsorSegments(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if asked != "/api/skipSegments/"+prefix {
		t.Fatalf("asked %s, not by prefix", asked)
	}
	if len(segs) != 2 || segs[0].Start != 10 || segs[1].Start != 30 {
		t.Fatalf("segments %+v", segs)
	}
	if to, cat := skipTo(segs, 30.5); to != 60 || cat != "sponsor" {
		t.Fatalf("skip at 30.5: %v %s", to, cat)
	}
	if to, _ := skipTo(segs, 40); to != -1 {
		t.Fatal("seeking into a segment plays it")
	}
}

func TestFixRollingCues(t *testing.T) {
	raw := "WEBVTT\n\n00:00:00.000 --> 00:00:02.000 align:start position:0%\nhello<00:00:01.000><c> world</c>\n\n" +
		"00:00:02.000 --> 00:00:02.010 align:start position:0%\nhello world\n \n\n" +
		"00:00:02.010 --> 00:00:04.000 align:start position:0%\nhello world\nhow<00:00:03.000><c> are you</c>\n\n" +
		"00:00:04.000 --> 00:00:04.010\nhow are you\n\n" +
		"00:00:04.010 --> 00:00:06.000\nhow are you\nfine\n"
	cues := fixRollingCues(parseSubtitles(raw))
	var got []string
	for _, c := range cues {
		got = append(got, c.text)
	}
	if strings.Join(got, "|") != "hello world|how are you|fine" {
		t.Fatalf("cues %q", got)
	}
	if cueAt(cues, 3) != "how are you" {
		t.Fatalf("at 3 s: %q", cueAt(cues, 3))
	}
}

const testFeed = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd" xmlns:podcast="https://podcastindex.org/namespace/1.0" xmlns:psc="http://podlove.org/simple-chapters">
<channel><title>Test Show</title><itunes:author>Host</itunes:author><itunes:image href="https://img/show.jpg"/>
<item><title>Older &amp; wiser</title><guid>ep1</guid><pubDate>Mon, 01 Dec 2025 10:00:00 +0000</pubDate>
 <enclosure url="https://cdn/ep1.mp3" type="audio/mpeg" length="1234"/><itunes:duration>59:30</itunes:duration>
 <description><![CDATA[<p>First <b>episode</b></p><p>More</p>]]></description>
 <psc:chapters><psc:chapter start="00:00:00" title="Hello"/><psc:chapter start="00:10:00.5" title="Topic"/></psc:chapters></item>
<item><title>Newest</title><guid>ep2</guid><pubDate>Tue, 02 Dec 2025 10:00:00 GMT</pubDate>
 <enclosure url="https://cdn/ep2.mp4" type="video/mp4"/><itunes:duration>3600</itunes:duration>
 <podcast:chapters url="https://cdn/ep2.json" type="application/json+chapters"/></item>
<item><title>No file</title><guid>ep3</guid></item>
</channel></rss>`

func TestParseFeed(t *testing.T) {
	sh, eps, err := parseFeed(strings.NewReader(testFeed), "https://feed")
	if err != nil {
		t.Fatal(err)
	}
	if sh.Title != "Test Show" || sh.Author != "Host" || sh.Art != "https://img/show.jpg" || len(eps) != 2 {
		t.Fatalf("show %+v, %d episodes", sh, len(eps))
	}
	if eps[0].Title != "Newest" || !eps[0].video() || eps[0].Duration != 3600 || eps[0].Chapters != "https://cdn/ep2.json" {
		t.Fatalf("newest %+v", eps[0])
	}
	e := eps[1]
	if e.Title != "Older & wiser" || e.Duration != 3570 || e.Bytes != 1234 || e.video() || e.Art != sh.Art ||
		e.Summary != "First episode\n\nMore" || len(e.Inline) != 2 || e.Inline[1].Start != 600.5 {
		t.Fatalf("older %+v", e)
	}
	if eps[0].key() == eps[1].key() {
		t.Fatal("keys")
	}
}

func TestParseITunes(t *testing.T) {
	shows, err := parseITunes(strings.NewReader(`{"results":[{"collectionName":"A","artistName":"B","feedUrl":"https://f","artworkUrl600":"https://a"},{"collectionName":"Apple only"}]}`))
	if err != nil || len(shows) != 1 || shows[0].Feed != "https://f" || shows[0].Art != "https://a" {
		t.Fatalf("%v %+v", err, shows)
	}
}

func TestAtempoChain(t *testing.T) {
	for sp, want := range map[float64]string{1: "", 1.5: "atempo=1.500", 3: "atempo=2,atempo=1.500", 0.5: "atempo=0.500"} {
		if got := atempo(sp); got != want {
			t.Errorf("%v: %q, want %q", sp, got, want)
		}
	}
}

// Skip silences: the quiet past the first 0.35 s is left out of what's played, and the time
// in the episode still counts it.
func TestSkipSilenceKeepsTime(t *testing.T) {
	r := &videoRun{skipSilence: true}
	block := func(loud bool) []byte {
		b := make([]byte, 4096)
		if loud {
			for i := 0; i < len(b); i += 2 {
				binary.LittleEndian.PutUint16(b[i:], uint16(int16(8000)))
			}
		}
		return b
	}
	out := int64(0)
	feed := func(n int, loud bool) {
		for i := 0; i < n; i++ {
			k := len(r.dropSilence(block(loud)))
			r.read += int64(k)
			out += int64(k)
		}
	}
	sec := audioBytesSec / 4096 // blocks a second (about 46)
	feed(sec, true)             // 1 s of speech
	feed(3*sec, false)          // 3 s of quiet: about 0.35 s kept
	feed(sec, true)
	kept := float64(out) / audioBytesSec
	if kept < 2.2 || kept > 2.5 {
		t.Fatalf("%.2f s played, want about 2.35", kept)
	}
	r.mu.Lock()
	src := float64(out+r.skippedBefore(out)) / audioBytesSec
	mid := float64(r.skippedBefore(int64(1.4*audioBytesSec))) / audioBytesSec
	r.mu.Unlock()
	if src < 4.9 || src > 5.1 {
		t.Fatalf("the source time at the end is %.2f s, want 5", src)
	}
	if mid < 2.5 { // just after the quiet: all of it counted
		t.Fatalf("after the quiet %.2f s were counted", mid)
	}
}

// The chunked relay answers a range by asking the source in pieces.
func TestRelayChunked(t *testing.T) {
	data := make([]byte, 1000)
	for i := range data {
		data[i] = byte(i)
	}
	var asks atomic.Int32
	var ua atomic.Value
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asks.Add(1)
		ua.Store(r.Header.Get("User-Agent"))
		var a, b int
		fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &a, &b)
		if b >= len(data) {
			b = len(data) - 1
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, len(data)))
		w.Header().Set("Content-Length", fmt.Sprint(b-a+1))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(data[a : b+1])
	}))
	defer src.Close()
	oldClient, oldChunk := relayClient, relayChunk
	relayClient, relayChunk = func() *http.Client { return src.Client() }, 128
	defer func() { relayClient, relayChunk = oldClient, oldChunk }()
	relay := httptest.NewServer(http.HandlerFunc(serveRelay))
	defer relay.Close()
	u := relay.URL + "/r?chunk=1&ua=TestUA%2F1&u=" + strings.ReplaceAll(src.URL, ":", "%3A") + "%2Fv.mp4"
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("Range", "bytes=100-")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || resp.Header.Get("Content-Range") != "bytes 100-999/1000" || !bytes.Equal(got, data[100:]) {
		t.Fatalf("status %d range %q, %d bytes", resp.StatusCode, resp.Header.Get("Content-Range"), len(got))
	}
	if asks.Load() != 8 || ua.Load() != "TestUA/1" {
		t.Fatalf("%d pieces asked with %v", asks.Load(), ua.Load())
	}
}

// --- the screens -------------------------------------------------------------------------------

// playboxTestData puts YouTube's and the podcasts' saved state in a temp folder.
func playboxTestData(t *testing.T) {
	old := playboxDir
	playboxDir = t.TempDir()
	oldYt, oldPc, oldQ := ytData, pcData, upNext
	ytData, pcData, upNext = &ytStore{}, &pcStore{}, &upNextList{}
	oldHook := runYtdlpHook
	t.Cleanup(func() {
		for i := 0; i < 500 && ytPending.Load() > 0; i++ { // the background rows finish first
			time.Sleep(10 * time.Millisecond)
		}
		drawMu.Lock()
		defer drawMu.Unlock()
		playboxDir, ytData, pcData, upNext, runYtdlpHook = old, oldYt, oldPc, oldQ, oldHook
	})
}

func TestYouTubeTab(t *testing.T) {
	c := testConsole(t)
	playboxTestData(t)
	runYtdlpHook = func(args []string) ([]byte, error) {
		last := args[len(args)-1]
		switch {
		case strings.HasPrefix(last, "ytsearch"):
			return []byte(`{"entries":[{"id":"aaaaaaaaaaa","title":"Learn Go in one video","duration":3700,"channel":"Gopher","channel_id":"UCgo","view_count":1500000,"upload_date":"20251120"},
				{"id":"bbbbbbbbbbb","title":"Second","duration":620,"channel":"Other","channel_id":"UCo"}]}`), nil
		case strings.Contains(last, "watch?v="):
			return []byte(`{"id":"aaaaaaaaaaa","title":"Learn Go in one video","channel":"Gopher","channel_id":"UCgo","duration":3700,
				"description":"All of Go.\nLine two.","chapters":[{"start_time":0,"title":"Start"},{"start_time":600,"title":"Types"}],
				"formats":[{"format_id":"18","url":"https://rr1.googlevideo.com/x","vcodec":"avc1","acodec":"mp4a","height":360,"protocol":"https"}]}`), nil
		}
		return []byte(`{"entries":[{"id":"ccccccccccc","title":"Trend","duration":300,"channel":"T"}]}`), nil
	}
	drawMu.Lock()
	defer drawMu.Unlock()
	c.pb.view = "youtube"
	c.setMode(modePlaybox)
	shot(t, c, "yt-home")
	if _, ok := findBtn(c, "pbt:youtube"); !ok {
		t.Fatal("no YouTube pill")
	}
	if _, ok := findBtn(c, "pb:type:yttopic"); !ok {
		t.Fatal("no Add a Topic")
	}
	// A topic: typed, it becomes a row.
	c.tapID("pb:type:yttopic")
	c.pb.editing = "Go programming"
	c.pbDone(true)
	c.showPage()
	waitHeld(t, func() bool { vs, _ := ytListNow("topic:Go programming"); return len(vs) == 2 })
	c.showPage()
	shot(t, c, "yt-topic")
	// Search (with likes known for the first result).
	seedVotes(t, map[string]ytVotes{"aaaaaaaaaaa": {Likes: 48000, Dislikes: 950, Views: 1500000}})
	c.tapID("pb:type:ytsearch")
	c.pb.editing = "learn go"
	c.pbDone(true)
	waitHeld(t, func() bool { return !c.yt.searching })
	c.showPage()
	if len(c.yt.results) != 2 {
		t.Fatalf("results %+v (%s)", c.yt.results, c.yt.searchErr)
	}
	shot(t, c, "yt-search")
	// A video's page: chapters and the description come in.
	c.tapID("pb:yt:v:0")
	waitHeld(t, func() bool { return c.yt.sel != nil && !c.yt.sel.loading })
	c.showPage()
	shot(t, c, "yt-video")
	for _, id := range []string{"pb:yt:play", "pb:yt:listen", "pb:yt:download", "pb:yt:queue", "pb:yt:follow", "pb:yt:chapter:1"} {
		if _, ok := findBtn(c, id); !ok {
			t.Fatalf("no %s on the video's page", id)
		}
	}
	c.tapID("pb:yt:follow")
	if !ytData.following("UCgo") {
		t.Fatal("not followed")
	}
	c.tapID("pb:yt:queue")
	if !upNext.has("youtube", "aaaaaaaaaaa") {
		t.Fatal("not queued")
	}
	c.tapID("pb:yt:back")
	c.yt.query = ""
	c.showPage()
	shot(t, c, "yt-home-following")
}

func TestPodcastsTabAndListening(t *testing.T) {
	c := testConsole(t)
	playboxTestData(t)
	feedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/search"):
			fmt.Fprintf(w, `{"results":[{"collectionName":"Test Show","artistName":"Host","feedUrl":"http://%s/feed","artworkUrl600":""}]}`, r.Host)
		case r.URL.Path == "/feed":
			io.WriteString(w, testFeed)
		default:
			http.NotFound(w, r)
		}
	}))
	defer feedSrv.Close()
	oldBase, oldClient := itunesBase, webClient
	itunesBase, webClient = feedSrv.URL, func() *http.Client { return feedSrv.Client() }
	defer func() { itunesBase, webClient = oldBase, oldClient }()
	drawMu.Lock()
	defer drawMu.Unlock()
	c.pb.view = "podcasts"
	c.setMode(modePlaybox)
	shot(t, c, "pc-empty")
	c.tapID("pb:type:pcsearch")
	c.pb.editing = "test"
	c.pbDone(true)
	waitHeld(t, func() bool { return !c.pc.searching })
	c.showPage()
	if len(c.pc.results) != 1 {
		t.Fatalf("results %+v %s", c.pc.results, c.pc.searchErr)
	}
	c.tapID("pb:pc:s:0")
	waitHeld(t, func() bool { _, ok, _ := pcFeed(c.pc.show, time.Hour); return ok })
	c.showPage()
	shot(t, c, "pc-show")
	c.tapID("pb:pc:follow")
	if _, ok := pcData.show(c.pc.show); !ok {
		t.Fatal("not followed")
	}
	c.showPage()
	c.tapID("pb:pc:speed")
	if sh, _ := pcData.show(c.pc.show); sh.Speed != 1.25 {
		t.Fatalf("speed %v", sh.Speed)
	}
	c.tapID("pb:pc:e:1") // the older (audio) episode's page
	if c.pc.ep == nil || c.pc.ep.Title != "Older & wiser" {
		t.Fatalf("episode %+v", c.pc.ep)
	}
	shot(t, c, "pc-episode")
	c.tapID("pb:pc:epqueue")
	if !upNext.has("podcast", c.pc.ep.key()) {
		t.Fatal("not queued")
	}
	c.tapID("pb:pc:epplayed")
	if !pcData.place(c.pc.ep.key()).Played {
		t.Fatal("not played")
	}
	c.tapID("pb:pc:epback")
	c.tapID("pb:pc:back")
	c.tapID("pb:pc:clear")
	c.showPage()
	shot(t, c, "pc-home")
	// Listening: Now Playing, the island in the tab bar.
	e := c.pc.eps[0]
	c.aud = &listenPlayer{it: episodeItem(e), state: "paused", speed: 1.25, pos: 600, dur: 3570, shownSec: -1,
		ctx: t.Context(), cancel: func() {}}
	c.aud.it.Chapters = []ytChapter{{Start: 0, Title: "Hello"}, {Start: 600, Title: "Topic"}}
	c.showPage()
	if _, ok := findBtn(c, "isl:play"); !ok {
		t.Fatal("no island")
	}
	shot(t, c, "pc-island")
	c.tapID("tab:playbox")
	if c.pb.view != "nowplaying" {
		t.Fatalf("the island opened %q", c.pb.view)
	}
	shot(t, c, "now-playing")
	for _, id := range []string{"pb:np:play", "pb:np:back", "pb:np:fwd", "pb:np:speed", "pb:np:sleep", "pb:np:silence", "pb:np:intro", "pb:np:ch:1", "pb:np:q:0"} {
		if _, ok := findBtn(c, id); !ok {
			t.Fatalf("no %s on Now Playing", id)
		}
	}
	c.tapID("pb:np:sleep")
	if c.aud.sleepAt.IsZero() {
		t.Fatal("sleep timer")
	}
	// The strip alone redraws as the time moves.
	c.aud.pos = 605
	if !c.npTimeStrip() {
		t.Fatal("the strip didn't redraw alone")
	}
	c.aud = nil
}

func TestYouTubeStoreKept(t *testing.T) {
	playboxTestData(t)
	ytData.toggleFollow("UC1", "One")
	ytData.addTopic("Chess")
	ytData.setSpeed("UC1", 1.5)
	ytData.setList("topic:Chess", []ytVideo{{ID: "aaaaaaaaaaa", Title: "x"}})
	for i := 0; i < 100; i++ { // written in the background
		if b, err := os.ReadFile(filepath.Join(playboxDir, "youtube.json")); err == nil && strings.Contains(string(b), "Chess") && strings.Contains(string(b), "aaaaaaaaaaa") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	ytData = &ytStore{}
	if !ytData.following("UC1") || ytData.speed("UC1") != 1.5 {
		t.Fatal("not kept")
	}
	if vs, stale := ytListNow("topic:Chess"); len(vs) != 1 || stale {
		t.Fatalf("list %v stale %v", vs, stale)
	}
}

// waitHeld waits for cond, letting go of drawMu (which the caller holds) meanwhile.
func waitHeld(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if cond() {
			return
		}
		drawMu.Unlock()
		time.Sleep(10 * time.Millisecond)
		drawMu.Lock()
	}
	t.Fatal("timed out")
}

// Auto quality: the tallest height the measured speed carries with room to spare.
func TestYtAutoHeight(t *testing.T) {
	fs := []ytFormat{
		{ID: "a", URL: "x", Protocol: "https", VCodec: "none", ACodec: "mp4a.40.2", ABR: 128, TBR: 128},
		{ID: "1080", URL: "x", Protocol: "https", VCodec: "avc1", ACodec: "none", Height: 1080, TBR: 4000},
		{ID: "720", URL: "x", Protocol: "https", VCodec: "avc1", ACodec: "none", Height: 720, TBR: 2200},
		{ID: "480", URL: "x", Protocol: "https", VCodec: "avc1", ACodec: "none", Height: 480, TBR: 1000},
		{ID: "360", URL: "x", Protocol: "https", VCodec: "avc1", ACodec: "none", Height: 360, TBR: 600},
	}
	for _, c := range []struct {
		maxH  int
		speed float64 // bytes a second
		want  int
	}{
		{1080, 0, 1080},        // unknown: as before
		{1080, 2 << 20, 1080},  // 2 MB/s: 4.1 Mbit/s fits in 70%
		{1080, 600 << 10, 720}, // 600 KB/s = 4.9 Mbit/s: 70% = 3.4: 720p (2.3)
		{1080, 250 << 10, 480}, // 2 Mbit/s: 70% = 1.4: 480p (1.1)
		{480, 2 << 20, 480},    // the processor's limit stays
		{1080, 20 << 10, 360},  // nothing fits: the smallest
	} {
		if got := ytAutoHeight(fs, c.maxH, c.speed); got != c.want {
			t.Errorf("max %d at %.0f B/s: %dp, want %dp", c.maxH, c.speed, got, c.want)
		}
	}
}

// A video's addresses come from the VR app's way first (no JavaScript puzzle: seconds, not
// minutes on the Atom); the web way only when that gives nothing playable.
func TestYtVideoInfoFastClientFirst(t *testing.T) {
	playboxTestData(t)
	old := ytFastClient
	ytFastClient = "android_vr" // the path is kept, off by default
	defer func() { ytFastClient = old }()
	var calls []string
	vr := ""
	runYtdlpHook = func(args []string) ([]byte, error) {
		j := strings.Join(args, " ")
		calls = append(calls, j)
		if strings.Contains(j, "player_client=android_vr") {
			if vr == "" {
				return nil, fmt.Errorf("no formats")
			}
			return []byte(vr), nil
		}
		return []byte(`{"id":"web","title":"W","formats":[{"format_id":"18","url":"https://x/web","vcodec":"avc1","acodec":"mp4a","height":360,"protocol":"https"}]}`), nil
	}
	ytInfoMu.Lock()
	ytInfoCache = map[string]*ytInfo{}
	ytInfoMu.Unlock()
	in, err := ytVideoInfo(context.Background(), "vid00000001")
	if err != nil || len(calls) != 2 || in.Formats[0].URL != "https://x/web" {
		t.Fatalf("fallback: %v %q %v", err, calls, in)
	}
	calls = nil
	vr = `{"id":"vr","title":"V","formats":[{"format_id":"22","url":"https://x/vr","vcodec":"avc1","acodec":"mp4a","height":720,"protocol":"https"}]}`
	in, err = ytVideoInfo(context.Background(), "vid00000002")
	if err != nil || len(calls) != 1 || in.Formats[0].URL != "https://x/vr" {
		t.Fatalf("fast: %v %q", err, calls)
	}
}

// Typing in YouTube's search shows YouTube's suggestions under the field; a tap searches one.
func TestYouTubeSuggestionsWhileTyping(t *testing.T) {
	c := testConsole(t)
	playboxTestData(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`["lofi",["lofi hip hop","lofi girl","lofi jazz"]]`))
	}))
	defer srv.Close()
	old, oldClient := ytSuggestBase, webClient
	ytSuggestBase = srv.URL + "/?q="
	webClient = func() *http.Client { return srv.Client() }
	defer func() { ytSuggestBase, webClient = old, oldClient }()
	var searched []string
	runYtdlpHook = func(args []string) ([]byte, error) {
		searched = append(searched, args[len(args)-1])
		return []byte(`{"entries":[]}`), nil
	}
	drawMu.Lock()
	defer drawMu.Unlock()
	c.pb.view = "youtube"
	c.setMode(modePlaybox)
	c.tapID("pb:search")
	for _, k := range "lofi" {
		c.pbKey([]byte(string(k)))
	}
	waitHeld(t, func() bool { return len(c.yt.sugs) == 3 })
	c.showPage()
	shot(t, c, "yt-suggest")
	if _, ok := findBtn(c, "pb:yt:sug:1"); !ok {
		t.Fatal("no suggestion rows while typing")
	}
	c.tapID("pb:yt:sug:1")
	if c.yt.query != "lofi girl" || c.pb.typing {
		t.Fatalf("query %q typing %v after tapping a suggestion", c.yt.query, c.pb.typing)
	}
}

// Recommended for You: searches seeded by what was watched, watched videos left out (2026-12-05).
func TestYouTubeForYou(t *testing.T) {
	playboxTestData(t)
	if s := ytForYouSeeds(nil, nil); len(s) != 0 {
		t.Fatalf("no history, no topics: seeds %q", s)
	}
	hist := []ytVideo{{ID: "w1aaaaaaaaa", Title: "How to cook rice perfectly every single time", Channel: "Chef A"}, {ID: "w2", Channel: "chef a"}, {ID: "w3", Channel: "Gopher"}}
	seeds := ytForYouSeeds(hist, []string{"jazz"})
	if strings.Join(seeds, "|") != "Chef A|Gopher|How to cook rice perfectly every" {
		t.Fatalf("seeds %q", seeds)
	}
	ytData.History = hist
	var asked []string
	runYtdlpHook = func(args []string) ([]byte, error) {
		last := args[len(args)-1]
		asked = append(asked, last)
		q := last[strings.Index(last, ":")+1:]
		return []byte(fmt.Sprintf(`{"entries":[{"id":"w1aaaaaaaaa","title":"seen"},{"id":"%s11111111","title":"%s one"},{"id":"samesamesam","title":"shared"}]}`, q[:3], q)), nil
	}
	vs, err := ytForYou(context.Background())
	if err != nil || len(asked) != 3 {
		t.Fatalf("err %v, asked %q", err, asked)
	}
	var ids []string
	for _, v := range vs {
		ids = append(ids, v.ID)
	}
	if strings.Join(ids, ",") != "Che11111111,Gop11111111,How11111111,samesamesam" {
		t.Fatalf("recommended %q", ids)
	}
}

// By default a video's addresses come the web way only (android_vr's stop after 1 MB).
func TestYtVideoInfoWebWayByDefault(t *testing.T) {
	playboxTestData(t)
	var calls []string
	runYtdlpHook = func(args []string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		return []byte(`{"id":"web","title":"W","formats":[{"format_id":"18","url":"https://x/web","vcodec":"avc1","acodec":"mp4a","height":360,"protocol":"https"}]}`), nil
	}
	ytInfoMu.Lock()
	ytInfoCache = map[string]*ytInfo{}
	ytInfoMu.Unlock()
	in, err := ytVideoInfo(context.Background(), "vid00000003")
	if err != nil || len(calls) != 1 || strings.Contains(calls[0], "android_vr") || !in.Full {
		t.Fatalf("%v %q", err, calls)
	}
}

// The videos on the YouTube page are asked for ahead, so a tap finds them ready (2026-12-05).
func TestYouTubeVideosReadyAhead(t *testing.T) {
	c := testConsole(t)
	playboxTestData(t)
	var mu sync.Mutex
	var watched []string
	runYtdlpHook = func(args []string) ([]byte, error) {
		last := args[len(args)-1]
		if strings.Contains(last, "watch?v=") {
			mu.Lock()
			watched = append(watched, last[len(last)-11:])
			mu.Unlock()
			return []byte(`{"id":"x","title":"X","formats":[{"format_id":"18","url":"https://x/18","vcodec":"avc1","acodec":"mp4a","height":360,"protocol":"https"}]}`), nil
		}
		return []byte(`{"entries":[{"id":"aaaaaaaaaa1","title":"One","duration":300},{"id":"aaaaaaaaaa2","title":"Two","duration":300}]}`), nil
	}
	ytPrefetchInTests = true
	defer func() { ytPrefetchInTests = false; ytPrefetchSet(nil) }()
	ytInfoMu.Lock()
	ytInfoCache = map[string]*ytInfo{}
	ytInfoMu.Unlock()
	drawMu.Lock()
	ytData.Topics = []string{"go"}
	c.pb.view = "youtube"
	c.setMode(modePlaybox)
	drawMu.Unlock()
	deadline := time.Now().Add(15 * time.Second)
	for !(ytInfoReady("aaaaaaaaaa1") && ytInfoReady("aaaaaaaaaa2")) {
		if time.Now().After(deadline) {
			mu.Lock()
			defer mu.Unlock()
			t.Fatalf("not ready ahead; asked for %q", watched)
		}
		drawMu.Lock()
		c.showPage() // the topic row arrives: the page is drawn again with its videos
		drawMu.Unlock()
		time.Sleep(200 * time.Millisecond)
	}
	mu.Lock()
	n := len(watched)
	mu.Unlock()
	if _, err := ytVideoInfo(context.Background(), "aaaaaaaaaa1"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(watched) != n {
		t.Fatalf("the tap ran yt-dlp again: %q", watched)
	}
}

// The page is asked without HLS lists first; a live stream (HLS only) is asked again in full.
func TestYtInfoSkipsHLSButNotForLive(t *testing.T) {
	playboxTestData(t)
	var calls []string
	runYtdlpHook = func(args []string) ([]byte, error) {
		j := strings.Join(args, " ")
		calls = append(calls, j)
		live := strings.Contains(j, "live0000001")
		switch {
		case live && strings.Contains(j, "skip=hls"):
			return []byte(`{"id":"live0000001","title":"L","formats":[]}`), nil
		case live:
			return []byte(`{"id":"live0000001","title":"L","formats":[{"format_id":"95","url":"https://x/l.m3u8","vcodec":"avc1","acodec":"mp4a","height":720,"protocol":"m3u8_native"},{"format_id":"18","url":"https://x/l","vcodec":"avc1","acodec":"mp4a","height":360,"protocol":"https"}]}`), nil
		}
		return []byte(`{"id":"vod","title":"V","formats":[{"format_id":"18","url":"https://x/v","vcodec":"avc1","acodec":"mp4a","height":360,"protocol":"https"}]}`), nil
	}
	ytInfoMu.Lock()
	ytInfoCache = map[string]*ytInfo{}
	ytInfoMu.Unlock()
	if _, err := ytVideoInfo(context.Background(), "vod00000001"); err != nil || len(calls) != 1 || !strings.Contains(calls[0], "youtube:skip=hls") {
		t.Fatalf("plain video: %v %q", err, calls)
	}
	calls = nil
	in, err := ytVideoInfo(context.Background(), "live0000001")
	if err != nil || len(calls) != 2 || strings.Contains(calls[1], "skip=hls") || len(in.Formats) != 2 {
		t.Fatalf("live: %v %q", err, calls)
	}
}
