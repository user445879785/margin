package main

import (
	"encoding/json"
	"fmt"
	"image"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// An InnerTube answer: old renderers and the newer lockup view models, a Short, a shelf of
// Shorts and an upcoming premiere, nested as YouTube nests them.
const ytiFixture = `{"contents":{"twoColumnSearchResultsRenderer":{"primaryContents":{"sectionListRenderer":{"contents":[
{"itemSectionRenderer":{"contents":[
 {"videoRenderer":{"videoId":"aaaaaaaaaaa","title":{"runs":[{"text":"Learn Go "},{"text":"fast"}]},
   "ownerText":{"runs":[{"text":"Gopher","navigationEndpoint":{"browseEndpoint":{"browseId":"UCgo"}}}]},
   "lengthText":{"simpleText":"1:01:40"},"viewCountText":{"simpleText":"1,234,567 views"},"publishedTimeText":{"simpleText":"3 days ago"}}},
 {"reelShelfRenderer":{"items":[{"videoRenderer":{"videoId":"sssssssssss","title":{"simpleText":"in a shelf"}}}]}},
 {"videoRenderer":{"videoId":"ttttttttttt","title":{"simpleText":"Tiny"},"lengthText":{"simpleText":"0:45"}}},
 {"videoRenderer":{"videoId":"uuuuuuuuuuu","title":{"simpleText":"Soon"},"upcomingEventData":{"startTime":"1"}}},
 {"lockupViewModel":{"contentId":"bbbbbbbbbbb","contentType":"LOCKUP_CONTENT_TYPE_VIDEO",
   "contentImage":{"thumbnailViewModel":{"overlays":[{"thumbnailOverlayBadgeViewModel":{"thumbnailBadges":[{"thumbnailBadgeViewModel":{"text":"12:34"}}]}}]}},
   "metadata":{"lockupMetadataViewModel":{"title":{"content":"Second video"},
     "metadata":{"contentMetadataViewModel":{"metadataRows":[
       {"metadataParts":[{"text":{"content":"Other channel","commandRuns":[{"onTap":{"innertubeCommand":{"browseEndpoint":{"browseId":"UCother"}}}}]}}]},
       {"metadataParts":[{"text":{"content":"1.2M views"}},{"text":{"content":"2 weeks ago"}}]}]}}}}}},
 {"lockupViewModel":{"contentId":"PLxyz","contentType":"LOCKUP_CONTENT_TYPE_PLAYLIST","metadata":{"lockupMetadataViewModel":{"title":{"content":"A playlist"}}}}},
 {"compactVideoRenderer":{"videoId":"ccccccccccc","title":{"simpleText":"Third"},"longBylineText":{"runs":[{"text":"Third ch"}]},"lengthText":{"simpleText":"5:00"}}},
 {"videoRenderer":{"videoId":"aaaaaaaaaaa","title":{"simpleText":"duplicate"}}}
]}}]}}}}}`

func TestYtiVideosKeepOrderAndSkipShorts(t *testing.T) {
	vs, err := ytiVideos(strings.NewReader(ytiFixture))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, v := range vs {
		ids = append(ids, v.ID)
	}
	if strings.Join(ids, ",") != "aaaaaaaaaaa,bbbbbbbbbbb,ccccccccccc" {
		t.Fatalf("ids %v", ids)
	}
	a, b := vs[0], vs[1]
	if a.Title != "Learn Go fast" || a.Channel != "Gopher" || a.ChannelID != "UCgo" || a.Duration != 3700 || a.Views != 1234567 || a.Uploaded == "" {
		t.Fatalf("first %+v", a)
	}
	if b.Title != "Second video" || b.Channel != "Other channel" || b.ChannelID != "UCother" || b.Duration != 754 || b.Views != 1200000 || b.Uploaded == "" {
		t.Fatalf("lockup %+v", b)
	}
	if vs[2].Channel != "Third ch" {
		t.Fatalf("compact %+v", vs[2])
	}
}

func TestParseSuggestBothForms(t *testing.T) {
	for _, in := range []string{
		`window.google.ac.h(["go",[["golang",0,[512]],["go tutorial",0]],{"k":1}])`,
		`["go",["golang","go tutorial"]]`,
	} {
		l, err := parseSuggest([]byte(in))
		if err != nil || strings.Join(l, "|") != "golang|go tutorial" {
			t.Fatalf("%s: %v %v", in, l, err)
		}
	}
	if agoToDate("Streamed 2 weeks ago", time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)) != "20261119" {
		t.Fatal("ago")
	}
	if parseViews("12K views") != 12000 || parseViews("No views") != 0 {
		t.Fatal("views")
	}
}

func TestParseITunesChart(t *testing.T) {
	ids, err := parseITunesChart(strings.NewReader(`{"feed":{"entry":[{"id":{"attributes":{"im:id":"11"}}},{"id":{"attributes":{"im:id":"22"}}}]}}`))
	if err != nil || strings.Join(ids, ",") != "11,22" {
		t.Fatalf("%v %v", ids, err)
	}
	one, _ := parseITunesChart(strings.NewReader(`{"feed":{"entry":{"id":{"attributes":{"im:id":"33"}}}}}`))
	if len(one) != 1 || one[0] != "33" {
		t.Fatalf("one %v", one)
	}
}

// For You on both tabs: YouTube's related videos for what was watched, Apple's charts.
func TestForYouRows(t *testing.T) {
	c := testConsole(t)
	playboxTestData(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/youtubei/v1/"):
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			if body["context"] == nil {
				http.Error(w, "no context", 400)
				return
			}
			io.WriteString(w, ytiFixture)
		case strings.HasPrefix(r.URL.Path, "/api/v2/"):
			io.WriteString(w, `{"feed":{"results":[{"id":"11"},{"id":"22"}]}}`)
		case strings.HasPrefix(r.URL.Path, "/us/rss/toppodcasts"):
			io.WriteString(w, `{"feed":{"entry":[{"id":{"attributes":{"im:id":"22"}}}]}}`)
		case r.URL.Path == "/lookup":
			var res []string
			for _, id := range strings.Split(r.URL.Query().Get("id"), ",") {
				res = append(res, fmt.Sprintf(`{"collectionName":"Show %s","artistName":"Host","feedUrl":"http://x/%s","primaryGenreName":"Science","genreIds":["1533","26"]}`, id, id))
			}
			fmt.Fprintf(w, `{"results":[%s]}`, strings.Join(res, ","))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	oldClient, oldIt := webClient, itunesBase
	webClient = func() *http.Client { return srv.Client() }
	ytiBase, appleChartsBase, itunesBase = srv.URL+"/youtubei/v1", srv.URL, srv.URL
	defer func() {
		for i := 0; i < 500 && (ytPending.Load() > 0 || pcPending.Load() > 0); i++ {
			time.Sleep(10 * time.Millisecond)
		}
		webClient, itunesBase = oldClient, oldIt
	}()
	ytData.do(func() { ytData.History = []ytVideo{{ID: "zzzzzzzzzzz", Title: "Watched before", ChannelID: "UCw"}} })

	drawMu.Lock()
	defer drawMu.Unlock()
	c.pb.view = "youtube"
	c.setMode(modePlaybox)
	rel := "rel:zzzzzzzzzzz|Watched before"
	waitHeld(t, func() bool { vs, _ := ytListNow(rel); return len(vs) == 3 })
	waitHeld(t, func() bool { vs, _ := ytListNow("long:documentary explained"); return len(vs) == 3 })
	c.showPage()
	shot(t, c, "yt-foryou")
	if _, ok := findBtn(c, "pb:yt:tab:following"); !ok {
		t.Fatal("no Following tab")
	}
	found := false
	for _, r := range c.page.rows {
		found = found || r.id == "pb:ytrow:"+rel
	}
	if !found {
		t.Fatal("no Because You Watched row")
	}
	// Podcasts: Top Shows from Apple's feed, then genres, followed shows' genre first.
	pcData.do(func() {
		pcData.Shows = []pcShow{{Feed: "http://x/9", Title: "Mine", GenreID: "1533", Genre: "Science"}}
	})
	c.pb.view = "podcasts"
	c.showPage()
	waitHeld(t, func() bool { l, _ := pcChartNow("top"); return len(l) == 2 })
	waitHeld(t, func() bool { l, _ := pcChartNow("genre:1533"); return len(l) == 1 })
	c.showPage()
	shot(t, c, "pc-foryou")
	keys := pcForYouKeys()
	if keys[0].key != "genre:1533" || !strings.Contains(keys[0].title, "Mine") || keys[1].key != "top" {
		t.Fatalf("keys %v", keys[:2])
	}
	if _, ok := findBtn(c, "pb:pc:s:0"); !ok {
		t.Fatal("no show to open")
	}
}

// A key typed into YouTube's search draws only the field and the bar, never the page; the
// suggestions come into their strip, and a tap on one searches it (2026-12-03, user: typing
// slow, "use the same tech as the terminal").
func TestSearchTypingDrawsOnlyTheField(t *testing.T) {
	c := testConsole(t)
	playboxTestData(t)
	suggestHook = func(field, q string) []string { return []string{q + " tutorial", q + " explained"} }
	searched := make(chan string, 4)
	runYtdlpHook = func(args []string) ([]byte, error) {
		if q := args[len(args)-1]; strings.HasPrefix(q, "ytsearch") && strings.Contains(q, "go ") {
			searched <- q
		}
		return []byte(`{"entries":[]}`), nil
	}
	drawMu.Lock()
	c.pb.view = "youtube"
	c.setMode(modePlaybox)
	c.tapID("pb:type:ytsearch")
	if !c.pb.typing || !c.suggesting() {
		t.Fatal("not typing")
	}
	gen := c.pageGen
	for _, k := range "go" {
		c.pbKey([]byte(string(k)))
	}
	if c.pageGen != gen {
		t.Fatal("a key drew the whole page")
	}
	if c.pb.fieldPage != c.page || c.pb.fieldID != "ytsearch" {
		t.Fatal("the field isn't kept for echoing")
	}
	drawMu.Unlock()
	time.Sleep(typeBarPause + 300*time.Millisecond) // a pause: still no page (quiet field)
	drawMu.Lock()
	defer drawMu.Unlock()
	if c.pageGen != gen {
		t.Fatal("the page was drawn while typing")
	}
	waitHeld(t, func() bool { return len(c.pb.suggR) == 2 })
	ch := c.pb.suggR[0]
	if ch.s != "go tutorial" {
		t.Fatalf("chip %q", ch.s)
	}
	pt := ch.r.Min.Add(image.Pt(10, 10))
	if !c.suggestTap(pt.X, pt.Y) {
		t.Fatal("tap not taken")
	}
	if c.pb.typing || c.yt.query != "go tutorial" {
		t.Fatalf("typing %v query %q", c.pb.typing, c.yt.query)
	}
	select {
	case q := <-searched:
		if !strings.Contains(q, "go tutorial") {
			t.Fatalf("searched %q", q)
		}
	case <-time.After(5 * time.Second):
		drawMu.Unlock()
		defer drawMu.Lock()
		t.Fatal("no search")
	}
	waitHeld(t, func() bool { return !c.yt.searching })
}
