package main

import (
	"context"
	"encoding/json"
	"image"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The watch page's /next answer: the comments section's continuation.
const nextWatch = `{"contents":{"twoColumnWatchNextResults":{"results":{"results":{"contents":[
{"videoPrimaryInfoRenderer":{"title":{"runs":[{"text":"T"}]}}},
{"itemSectionRenderer":{"sectionIdentifier":"comment-item-section","contents":[{"continuationItemRenderer":{"continuationEndpoint":{"continuationCommand":{"token":"TOK1"}}}}]}}
]}}}}}`

// A page of comments as YouTube sends them now: view models in order, text in mutations.
const nextComments = `{"onResponseReceivedEndpoints":[
{"reloadContinuationItemsCommand":{"continuationItems":[{"commentsHeaderRenderer":{"countText":{"runs":[{"text":"1,234"},{"text":" Comments"}]}}}]}},
{"reloadContinuationItemsCommand":{"continuationItems":[
 {"commentThreadRenderer":{"commentViewModel":{"commentViewModel":{"commentKey":"K2","pinnedText":"Pinned by X"}}}},
 {"commentThreadRenderer":{"commentViewModel":{"commentViewModel":{"commentKey":"K1"}}}},
 {"continuationItemRenderer":{"continuationEndpoint":{"continuationCommand":{"token":"TOK2"}}}}
]}}],
"frameworkUpdates":{"entityBatchUpdate":{"mutations":[
 {"entityKey":"K1","payload":{"commentEntityPayload":{"properties":{"content":{"content":"Second one\nwith two lines"},"publishedTime":"3 days ago"},"author":{"displayName":"@bob"},"toolbar":{"likeCountNotliked":"12","replyCount":"1"}}}},
 {"entityKey":"K2","payload":{"commentEntityPayload":{"properties":{"content":{"content":"First, pinned"},"publishedTime":"1 week ago"},"author":{"displayName":"@alice"},"toolbar":{"likeCountNotliked":"1.2K","replyCount":"34"}}}}
]}}}`

// The older form.
const nextOld = `{"onResponseReceivedEndpoints":[{"appendContinuationItemsAction":{"continuationItems":[
{"commentThreadRenderer":{"comment":{"commentRenderer":{"authorText":{"simpleText":"@carol"},"contentText":{"runs":[{"text":"Old "},{"text":"style"}]},"publishedTimeText":{"runs":[{"text":"2 years ago"}]},"voteCount":{"simpleText":"5"},"replyCount":2}}}}
]}}]}`

func TestParseComments(t *testing.T) {
	if tok := commentsToken([]byte(nextWatch)); tok != "TOK1" {
		t.Fatalf("token %q", tok)
	}
	cs, err := parseComments([]byte(nextComments))
	if err != nil {
		t.Fatal(err)
	}
	if cs.Count != "1,234" || cs.Next != "TOK2" || len(cs.List) != 2 {
		t.Fatalf("%+v", cs)
	}
	a, b := cs.List[0], cs.List[1]
	if a.Author != "@alice" || !a.Pinned || a.Likes != "1.2K" || a.Replies != "34" || a.Text != "First, pinned" {
		t.Fatalf("first %+v", a)
	}
	if b.Author != "@bob" || b.Pinned || b.When != "3 days ago" || !strings.Contains(b.Text, "\n") {
		t.Fatalf("second %+v", b)
	}
	old, err := parseComments([]byte(nextOld))
	if err != nil || len(old.List) != 1 || old.List[0].Text != "Old style" || old.List[0].Replies != "2" || old.List[0].Likes != "5" {
		t.Fatalf("old %+v %v", old, err)
	}
}

// The comments asked from a fake YouTube: the watch page, then the page of comments.
func TestYtCommentsFirst(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &body)
		if body["continuation"] == "TOK1" {
			io.WriteString(w, nextComments)
			return
		}
		if body["videoId"] == "abcdefghijk" {
			io.WriteString(w, nextWatch)
			return
		}
		http.Error(w, "no", 400)
	}))
	defer srv.Close()
	oldBase, oldClient := ytInnerBase, relayClient
	ytInnerBase, relayClient = srv.URL, func() *http.Client { return srv.Client() }
	defer func() { ytInnerBase, relayClient = oldBase, oldClient }()
	cs, err := ytCommentsFirst(context.Background(), "abcdefghijk")
	if err != nil || len(cs.List) != 2 {
		t.Fatalf("%+v %v", cs, err)
	}
}

func TestParseChannelFeed(t *testing.T) {
	feed := `<?xml version="1.0"?><feed xmlns:yt="http://www.youtube.com/xml/schemas/2015" xmlns:media="http://search.yahoo.com/mrss/" xmlns="http://www.w3.org/2005/Atom">
<entry><yt:videoId>aaaaaaaaaaa</yt:videoId><published>2026-12-09T15:00:01+00:00</published>
<media:group><media:community><media:statistics views="4321"/></media:community></media:group></entry></feed>`
	d, v := parseChannelFeed(strings.NewReader(feed))
	if d["aaaaaaaaaaa"] != "20261209" || v["aaaaaaaaaaa"] != 4321 {
		t.Fatalf("%v %v", d, v)
	}
}

func TestYtAutoSub(t *testing.T) {
	auto := []addonSubtitle{{ID: "yt-auto:fr-orig", Lang: "fr"}}
	if ytAutoSub(auto, false) != "fr" {
		t.Fatal("automatic captions should start on")
	}
	if ytAutoSub(auto, true) != "" {
		t.Fatal("captions turned off stay off")
	}
	both := []addonSubtitle{{ID: "yt-auto:en-orig", Lang: "en"}, {ID: "yt:de", Lang: "de"}}
	if ytAutoSub(both, false) != "de" {
		t.Fatal("the video's own captions come first")
	}
	if ytCount(1234) != "1.2K" || ytCount(56000) != "56K" || ytCount(3400000) != "3.4M" || ytCount(950) != "950" || ytCount(2000) != "2K" {
		t.Fatal("counts")
	}
}

// seedVotes puts counts in for tests (no network).
func seedVotes(t *testing.T, m map[string]ytVotes) {
	votes.mu.Lock()
	old := votes.m
	votes.m = map[string]*ytVotes{}
	for k, v := range m {
		v.at = time.Now()
		votes.m[k] = &v
	}
	votes.mu.Unlock()
	t.Cleanup(func() { votes.mu.Lock(); votes.m = old; votes.mu.Unlock() })
}

// The comments beside the film: the picture moves into the left part at half size, the panel
// fills the right with its header and the list, which scrolls with the finger; the channel
// under the title can be tapped.
func TestVideoCommentsPanel(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	seedVotes(t, map[string]ytVotes{"abcdefghijk": {Likes: 52000, Dislikes: 1300, Views: 2100000}})
	v := gestPlayer(t, c)
	for i := range v.frame {
		v.frame[i] = 200
	}
	v.req.title = "How the tablet got its own Linux: the whole story"
	v.req.item.ID, v.req.item.Type = "yt:abcdefghijk", "youtube"
	v.req.yt = ytVideo{ID: "abcdefghijk", Channel: "Margin Labs", ChannelID: "UCmargin", Uploaded: time.Now().AddDate(0, 0, -3).Format("20060102")}
	for i := 0; i < 30; i++ {
		v.side.list = append(v.side.list, ytComment{Author: "@viewer" + string(rune('a'+i%26)), When: "2 days ago",
			Text: "This is a comment that runs long enough to wrap onto a second line in the panel, number " + strings.Repeat("x", i%5), Likes: "1.2K", Replies: "3"})
	}
	v.side.next, v.side.count = "", "1,234"
	v.side.open = true
	c.videoCompose()
	W, H := c.s.fbW, c.s.fbH
	px := func(x, y int) uint32 { return words(c.s.buf)[y*c.s.stride/4+x] }
	// The film: 960x540 at the top of the left part (the doubled picture shown once).
	at := c.videoFilmAt(960, 540)
	if at.X != (W-sideW-960)/2 || at.Y != sideFilmY {
		t.Fatalf("film at %v", at)
	}
	if px(at.X+10, at.Y+10)&0xff == 0 || px(at.X+10, at.Y+560) != 0 && px(at.X+10, at.Y+560)&0xff == 200 {
		t.Fatalf("film not where it should be: %x %x", px(at.X+10, at.Y+10), px(at.X+10, at.Y+560))
	}
	if p := px(W-sideW+300, H-40); p&0xffffff != 0x18181a {
		t.Fatalf("panel colour %x", p)
	}
	ids := map[string]bool{}
	for _, b := range v.buttons {
		ids[b.id] = true
	}
	for _, id := range []string{"v:side:close", "v:channel"} {
		if !ids[id] {
			t.Fatalf("no %s: %v", id, ids)
		}
	}
	if os.Getenv("MARGIN_SHOTS") != "" {
		screenPNG(t, c.s, filepath.Join(os.Getenv("MARGIN_SHOTS"), "player-comments.png"))
	}
	// A finger scrolls the list (the finger's latest place, drawn once a frame).
	x := W - sideW/2
	c.touchAt(x, 900, true, false, false)
	c.touchAt(x, 880, false, true, false)
	c.touchAt(x, 600, false, true, false)
	c.touchAt(x, 600, false, false, true)
	if v.side.off != 280 {
		t.Fatalf("list scrolled to %d, want 280", v.side.off)
	}
	if v.controls != true || v.side.open != true {
		t.Fatal("a scroll mustn't close the panel or the controls")
	}
	// The film keeps its brightness/volume gestures only on its own part.
	if c.videoAreaW() != W-sideW {
		t.Fatal("area")
	}
	c.videoTap("v:side:close")
	if v.side.open || c.videoAreaW() != W {
		t.Fatal("closing the panel")
	}
}

// The mini player: on the chip the film's layer is made small and turned upright for portrait
// (the "mat" transform), the channel's page shows under it; a tap on the picture brings the
// player back full screen.
func TestVideoMiniPlayer(t *testing.T) {
	c := testConsole(t)
	f := hwTestSetup(t, "MARGIN_FAKE_DUR=60000")
	playboxTestData(t)
	runYtdlpHook = func(args []string) ([]byte, error) {
		return []byte(`{"entries":[{"id":"ccccccccccc","title":"Their newest","duration":300,"channel":"Margin Labs"}]}`), nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	drawMu.Lock()
	c.mode, c.screenOn = modeVideo, true
	v := &videoPlayer{req: videoReq{title: "A video", item: metaItem{ID: "yt:abcdefghijk", Type: "youtube"}, from: modePlaybox,
		yt: ytVideo{ID: "abcdefghijk", Channel: "Margin Labs", ChannelID: "UCmargin"}}, state: "probing", speed: 1, ctx: ctx, cancel: cancel, scrub: -1, loadAt: time.Now()}
	c.vid = v
	drawMu.Unlock()
	if !c.hwTry(v, mp4Probe(), "http://127.0.0.1:9/t/abc/0", "") {
		t.Fatal("the chip wasn't used")
	}
	hwWait(t, "playing", 3*time.Second, func() bool { drawMu.Lock(); defer drawMu.Unlock(); return v.state == "playing" })
	drawMu.Lock()
	c.videoTap("v:channel")
	if !v.mini || c.mode != modePlaybox || c.yt.channel != "UCmargin" || c.vid != v {
		drawMu.Unlock()
		t.Fatalf("mini %v mode %v channel %q", v.mini, c.mode, c.yt.channel)
	}
	r := c.miniRect()
	a, b, cc, d, x, y := c.miniMatrix(r.Min.X, r.Min.Y)
	drawMu.Unlock()
	// Rot90: a step right in the picture goes up the panel, a step down goes right.
	if a != 0 || b != 1 || cc != -1 || d != 0 {
		t.Fatalf("matrix %d %d %d %d", a, b, cc, d)
	}
	_ = x
	_ = y
	hwWait(t, "the mini layer", 2*time.Second, func() bool { return f.has("mat 560 314 0 -1 0 1 ") })
	if os.Getenv("MARGIN_SHOTS") != "" {
		drawMu.Lock()
		// The card and a stand-in for the film's layer, laid over the page as the panel shows them.
		s := c.s
		fr := c.miniRect()
		for y := fr.Min.Y; y < fr.Min.Y+miniFilmH; y++ {
			for x := fr.Min.X; x < fr.Max.X; x++ {
				nx, ny := s.rot.toFB(x, y, s.fbW, s.fbH)
				words(s.buf)[ny*s.stride/4+nx] = 0x4a6a8a
			}
		}
		blendPart(s, v.miniPart, false)
		s.markRows(0, s.fbH-1)
		shot(t, c, "mini-player-page")
		drawMu.Unlock()
	}
	// A tap on the page outside the card goes to the page; on the card's picture: full screen.
	drawMu.Lock()
	if c.videoMiniTouch(TouchPoint{X: 100, Y: 500, Down: true}) {
		drawMu.Unlock()
		t.Fatal("the card took a touch outside it")
	}
	c.videoMiniTouch(TouchPoint{X: r.Min.X + 100, Y: r.Min.Y + 100, Down: true})
	c.videoMiniTouch(TouchPoint{X: r.Min.X + 100, Y: r.Min.Y + 100, Up: true})
	if v.mini || c.mode != modeVideo {
		drawMu.Unlock()
		t.Fatal("the card's picture didn't bring the player back")
	}
	c.stopVideo()
	drawMu.Unlock()
	hwWait(t, "full screen again", 2*time.Second, func() bool { return f.has("rect 0 60 1920 1080 0") })
}

// The More videos sheet: drawn once into a strip, a slide only moves it; the cards' buttons
// follow the slide.
func TestVideoMoreStripSlides(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	v := gestPlayer(t, c)
	v.req.item.ID, v.req.item.Type = "yt:abc", "youtube"
	for i := 0; i < 8; i++ {
		v.more.list = append(v.more.list, ytVideo{ID: "v" + string(rune('a'+i)), Title: "Video", Duration: 100})
	}
	v.more.open, v.more.rise = true, 1
	c.videoCompose()
	strip := v.more.strip
	btn := func(id string) image.Rectangle {
		for _, b := range v.buttons {
			if b.id == id {
				return b.r
			}
		}
		return image.Rectangle{}
	}
	before := btn("v:more:1")
	v.more.off = 200
	c.videoCompose()
	if v.more.strip != strip {
		t.Fatal("a slide drew the cards again")
	}
	if after := btn("v:more:1"); after.Min.X != before.Min.X-200 {
		t.Fatalf("card 1 moved from %v to %v", before, after)
	}
}
