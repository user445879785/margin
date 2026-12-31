package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// pbFakeWeb answers every address Playbox asks, from here: nothing goes to the internet.
type pbFakeWeb func(u string) (string, bool)

func (f pbFakeWeb) RoundTrip(r *http.Request) (*http.Response, error) {
	body, ok := f(r.URL.String())
	code := 200
	if !ok {
		code = 404
	}
	return &http.Response{StatusCode: code, Status: fmt.Sprintf("%d x", code), Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r, ContentLength: int64(len(body))}, nil
}

func fakePicture(u string, w, h int) string {
	n := 0
	for _, ch := range u {
		n = n*31 + int(ch)
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{uint8(40 + n%120 + x*60/w), uint8(40 + n/7%100 + y*70/h), uint8(60 + n/13%120), 255})
		}
	}
	var b bytes.Buffer
	jpeg.Encode(&b, img, nil)
	return b.String()
}

func fakeTitles(typ, pre string, n int) string {
	var out []string
	for i := range n {
		out = append(out, fmt.Sprintf(`{"id":"%s%d","type":"%s","name":"%s Title %d","imdbRating":"%d.%d","releaseInfo":"20%02d","genres":["Action","Drama"],"poster":"https://pics.test/p%s%d.jpg","background":"https://pics.test/b%s%d.jpg","description":"A quiet town wakes to find its clocks run backwards, and a watchmaker's daughter is the only one who remembers why it happened before."}`,
			map[string]string{"M": "tt000000", "S": "tt100000"}[pre], i, typ, pre, i+1, 6+i%4, i%10, 10+i%16, pre, i, pre, i))
	}
	return `{"metas":[` + strings.Join(out, ",") + `]}`
}

func playboxWeb(u string) (string, bool) {
	has := func(s string) bool { return strings.Contains(u, s) }
	switch {
	case has("pics.test/b") || has("/background/"):
		return fakePicture(u, 640, 360), true
	case has("pics.test/") || has("/poster/"):
		return fakePicture(u, 200, 300), true
	case has("/meta/series/"):
		var eps []string
		for s := 0; s <= 2; s++ {
			for e := 1; e <= 6; e++ {
				eps = append(eps, fmt.Sprintf(`{"id":"tt1000000:%d:%d","season":%d,"episode":%d,"name":"The Part Where Things Go Wrong","overview":"Everyone gathers at the harbour. The boat has not come back, and nobody wants to be the first to say it.","released":"2024-02-0%dT00:00:00Z","thumbnail":"https://pics.test/b%d%d.jpg"}`, s, e, s, e, e, s, e))
			}
		}
		return `{"meta":{"id":"tt1000000","type":"series","name":"S Title 1","releaseInfo":"2010-2014","runtime":"45 min","genres":["Drama"],"imdbRating":"8.1","background":"https://pics.test/bS0.jpg","poster":"https://pics.test/pS0.jpg","description":"A long story.","cast":["Ann Lee"],"videos":[` + strings.Join(eps, ",") + `]}}`, true
	case has("/meta/movie/"):
		return `{"meta":{"id":"tt0000000","type":"movie","name":"M Title 1","releaseInfo":"2010","runtime":"118 min","genres":["Action","Drama","War"],"imdbRating":"7.4","background":"https://pics.test/bM0.jpg","poster":"https://pics.test/pM0.jpg","description":"A quiet town wakes to find its clocks run backwards. A watchmaker's daughter is the only one who remembers why, and the only one who can stop it from happening again before the last bell of the year rings over the harbour and everyone forgets for good, as they did the last time and all the times before it.","cast":["Ann Lee","Bo Marsh","Cy Dent","Di Fox","Ed Hall"],"director":["Fay Ross"],"trailers":[{"source":"abcdefghijk","type":"Trailer"}]}}`, true
	case has("/catalog/movie/") && has("search="):
		return `{"metas":[{"id":"tt0000003","type":"movie","name":"Clock Town","poster":"https://pics.test/pM3.jpg","releaseInfo":"2013"}]}`, true
	case has("/catalog/series/") && has("search="):
		return `{"metas":[{"id":"tt1000003","type":"series","name":"The Clock","poster":"https://pics.test/pS3.jpg","releaseInfo":"2015"}]}`, true
	case has("/catalog/movie/"):
		return fakeTitles("movie", "M", 30), true
	case has("/catalog/series/"):
		return fakeTitles("series", "S", 30), true
	case has("src.test/stream/"):
		var out []string
		for i, q := range []string{"2160p", "1080p", "720p", "1080p", "480p"} {
			out = append(out, fmt.Sprintf(`{"name":"Finder\n%s","title":"M.Title.1.2010.%s.WEB-DL.x264-GRP%d\n👤 %d 💾 %d.2 GB","infoHash":"%040d","behaviorHints":{"bingeGroup":"g%d"}}`, q, q, i, 90-i*20, 6-i, i+1, i))
		}
		out = append(out, `{"name":"Direct 1080p","title":"M Title 1 English","url":"https://files.test/a.mp4"}`)
		return `{"streams":[` + strings.Join(out, ",") + `]}`, true
	case has("gate.test/stream/"):
		return `{"streams":[{"name":"Gate","title":"You must sign in to use this add-on","url":"https://gate.test/login.mp4"}]}`, true
	case has("mdblist.com/toplists"):
		return "", true
	}
	return "", false
}

// playboxScreens gives Playbox add-ons and an internet of its own.
func playboxScreens(t *testing.T) *console {
	c := testConsole(t)
	playboxTestData(t)
	oldAddons, oldClient, oldLib, oldBook, oldLists, oldLogos, oldPeople := addons, webClient, pbLib, scoreBook, filmLists, logos, people
	addons = &addonStore{loaded: true, list: []installedAddon{
		{Base: "https://src.test", Manifest: addonManifest{ID: "src", Name: "Finder", Resources: []addonResource{{Name: "stream"}}, Types: []string{"movie", "series"}}},
		{Base: "https://gate.test", Manifest: addonManifest{ID: "gate", Name: "Gate", Resources: []addonResource{{Name: "stream"}}, Types: []string{"movie", "series"}}}}}
	pbLib, scoreBook, filmLists, logos, people = &pbLibrary{}, &scoreStore{running: map[string]chan struct{}{}}, &listStore{}, &logoBook{imgs: map[string]*image.RGBA{}, sem: make(chan struct{}, 3)}, newPeopleBook()
	pbCfgMu.Lock()
	oldCfg := pbCfg
	pbCfg = &pbSettings{PosterCols: 5, Volume: 100}
	pbCfgMu.Unlock()
	client := &http.Client{Transport: pbFakeWeb(playboxWeb)}
	webClient = func() *http.Client { return client }
	t.Cleanup(func() {
		time.Sleep(300 * time.Millisecond) // the answers still on their way
		drawMu.Lock()
		defer drawMu.Unlock()
		addons, webClient, pbLib, scoreBook, filmLists, logos, people = oldAddons, oldClient, oldLib, oldBook, oldLists, oldLogos, oldPeople
		pbCfgMu.Lock()
		pbCfg = oldCfg
		pbCfgMu.Unlock()
	})
	c.mode, c.screenOn = modePlaybox, true
	return c
}

// look shows the page again once its pictures are here, and takes its picture.
func look(t *testing.T, c *console, name string, y int) {
	t.Helper()
	c.setScroll(modePlaybox, y)
	c.showPage()
	if os.Getenv("MARGIN_SHOTS") == "" {
		return
	}
	drawMu.Unlock()
	time.Sleep(700 * time.Millisecond)
	drawMu.Lock()
	c.showPage()
	shot(t, c, "pbx-"+name)
}

func TestPlayboxFilm(t *testing.T) {
	c := playboxScreens(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	c.pb.view = "discover"
	c.showPage()
	waitHeld(t, func() bool { return !c.pb.discLoading && len(c.pb.disc) == 4 })
	look(t, c, "home", 0)
	look(t, c, "home-2", 1300)
	pop := c.pb.popular()
	if len(pop) != 10 || pop[0].Type != "movie" || pop[1].Type != "series" {
		t.Fatalf("the slides hold %d titles", len(pop))
	}
	// A list's "…" takes it off Home.
	c.setScroll(modePlaybox, 0)
	c.tapID("pb:list:0")
	shot(t, c, "pbx-list-menu")
	c.tapID("px:m0")
	if hasBtn(c, "pb:list:0") || len(pbSettingsNow().HiddenLists) != 1 || len(c.pb.popular()) != 10 {
		t.Fatal("the list is still on Home, or the slides went with it")
	}
	// A filter's menu.
	c.tapID("pb:filter:Made By")
	shot(t, c, "pbx-made-by")
	if c.pb.menu == nil {
		t.Fatal("no menu")
	}
	c.tapID("px:mx")
	if c.pb.menu != nil {
		t.Fatal("the menu didn't close")
	}

	c.pbShow(pop[0])
	d := c.pb.sel
	if d == nil || d.item.ID != "tt0000000" {
		t.Fatal("the film's page didn't open")
	}
	look(t, c, "film-loading", 0)
	waitHeld(t, func() bool { return d.done && d.loaded && len(d.similar) > 0 })
	look(t, c, "film", 0)
	look(t, c, "film-2", 1000)
	if label, can, _, _ := c.playLabel(d); label != "Play" || !can {
		t.Fatalf("play says %q", label)
	}
	if len(d.streams) != 6 || len(d.trouble) != 1 || !strings.Contains(d.trouble[0], "sign in") {
		t.Fatalf("%d sources, trouble %q", len(d.streams), d.trouble)
	}
	if b := d.best(); b == nil || b.heavy() {
		t.Fatalf("best %+v", b)
	}
	c.tapID("pb:sources")
	look(t, c, "sources", 0)
	c.tapID("pb:tag:web")
	if got := d.matching(); len(got) != 1 || got[0].playableURL() == "" {
		t.Fatalf("Web shows %d", len(got))
	}
	look(t, c, "sources-web", 0)
	c.tapID("pb:srcsort")
	shot(t, c, "pbx-sort-menu")
	c.tapID("px:mx")
	c.tapID("pb:tag:web")
	c.tapID("pb:back")
	if n := c.pbNavTop(); n == nil || n.kind != "title" {
		t.Fatal("back didn't go to the film")
	}
	c.tapID("pb:save")
	if !pbLib.contains("tt0000000") {
		t.Fatal("not saved")
	}
	c.tapID("pb:quick")
	if c.vid == nil || c.vid.req.cur == nil || c.vid.req.cur.heavy() {
		t.Fatal("Play didn't open the player on a source it plays well")
	}
	c.closeVideo()
	c.showPage()
	if c.pb.sel != d {
		t.Fatal("closing the player left the film")
	}
	c.tapID("pb:back")
	if !c.pbTop() {
		t.Fatal("back didn't go Home")
	}
	pbLib.record(d.info(), "", "", 1200, 7000, false)
	c.tapID("pbt:library")
	look(t, c, "library", 0)
}

func TestPlayboxSeries(t *testing.T) {
	c := playboxScreens(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	pbLib.record(metaItem{ID: "tt1000000", Type: "series", Name: "S Title 1"}, "tt1000000:1:2", "S1 E2", 2650, 2700, true)
	c.pbShow(metaItem{ID: "tt1000000", Type: "series", Name: "S Title 1"})
	d := c.pb.sel
	waitHeld(t, func() bool { return d.done && d.loaded })
	if d.episode != "tt1000000:1:3" || d.season != 1 {
		t.Fatalf("goes on with %q", d.episode)
	}
	if label, _, _, _ := c.playLabel(d); label != "Play S1, E3" {
		t.Fatalf("play says %q", label)
	}
	look(t, c, "series", 0)
	look(t, c, "series-2", 900)
	c.tapID("pb:season")
	shot(t, c, "pbx-season-menu")
	c.tapID("px:m2")
	if d.season != 2 || d.episode != "" {
		t.Fatalf("season %d, episode %q", d.season, d.episode)
	}
	c.tapID("pb:quick")
	if n := c.pbNavTop(); n == nil || n.kind != "sources" || d.episode != "tt1000000:1:3" {
		t.Fatal("Play doesn't show the episode's sources")
	}
	waitHeld(t, func() bool { return c.vid != nil })
	if !c.vid.req.hasNext || c.vid.req.onEnd == nil || c.vid.req.episode != "tt1000000:1:3" {
		t.Fatal("the player doesn't know of the next episode")
	}
	next := c.vid.req.onEnd
	next()
	if d.episode != "tt1000000:1:4" {
		t.Fatalf("after the end: %q", d.episode)
	}
	waitHeld(t, func() bool { return c.vid != nil && c.vid.req.episode == "tt1000000:1:4" })
	c.closeVideo()
	c.pbRoot("discover")
	c.showPage()
}

func TestPlayboxOtherPages(t *testing.T) {
	c := playboxScreens(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	cfg := pbSettingsNow()
	cfg.Searches = []string{"batman", "the bear"}
	c.pb.view = "search"
	look(t, c, "search", 0)
	c.tapID("pb:type:search")
	c.pbKey([]byte("clock"))
	waitHeld(t, func() bool { return c.pb.query == "clock" && !c.pb.searching })
	c.tapID("pb:type:search")
	c.pbDone(true)
	waitHeld(t, func() bool { return !c.pb.searching })
	look(t, c, "search-results", 0)
	if len(c.pb.results) != 2 || c.pb.results[0].title != "Movies" || c.pb.results[1].title != "Series" {
		t.Fatalf("results %+v", c.pb.results)
	}
	c.tapID("pb:clear:search")
	c.tapID("pb:genre:Comedy")
	waitHeld(t, func() bool { return len(c.pbNavTop().pager.items) > 0 })
	look(t, c, "genre", 0)
	c.tapID("pb:back")
	c.tapID("pbt:lists")
	look(t, c, "lists", 0)
	c.tapID("pb:lbopen")
	look(t, c, "letterboxd", 0)
	c.tapID("pb:back")
	c.tapID("pbt:settings")
	look(t, c, "settings", 0)
	look(t, c, "settings-2", 1700)
	c.tapID("pb:warm")
	if !cfg.NoWarm {
		t.Fatal("the switch did nothing")
	}
	c.setScroll(modePlaybox, 0)
	c.tapID("pb:adultstore")
	shot(t, c, "pbx-adult-menu")
	if cfg.AdultStore {
		t.Fatal("18+ on without being asked")
	}
	c.tapID("px:m1")
	if !cfg.AdultStore {
		t.Fatal("18+ not on")
	}
	c.tapID("pb:homelists")
	look(t, c, "home-lists", 0)
	c.tapID("pb:back")
	c.tapID("pbt:downloads")
	look(t, c, "downloads", 0)
	c.tapID("pb:dlback")
	if c.pb.view != "library" {
		t.Fatal("back from Downloads")
	}
	for _, id := range []string{"pbt:youtube", "pbt:podcasts"} {
		if !hasBtn(c, id) {
			t.Fatal("no tab ", id)
		}
	}
	n := &pbNav{kind: "person", who: person{Name: "Ann Lee", Role: "Actor"}}
	n.work = &personWork{parts: []workPart{{"Acting", []metaItem{{ID: "tt1", Type: "movie", Name: "One", ReleaseInfo: "1999"}, {ID: "tt2", Type: "movie", Name: "Two", ReleaseInfo: "2004"}}}, {"Directing", []metaItem{{ID: "tt3", Type: "movie", Name: "Three", ReleaseInfo: "2011"}}}}, about: strings.Repeat("Ann Lee is an actor. ", 30), life: "Born 1970 in Leeds"}
	n.part = "Acting"
	c.pbPush(n)
	look(t, c, "person", 0)
	c.tapID("pb:back")
}

// TestPlayboxLive looks at Playbox with the real internet: MARGIN_LIVE=1 with MARGIN_SHOTS.
func TestPlayboxLive(t *testing.T) {
	if os.Getenv("MARGIN_LIVE") == "" {
		t.Skip("asks the internet")
	}
	real := webClient // Margin's own, as on the tablet
	c := playboxScreens(t)
	webClient = real
	addons.list = []installedAddon{{Base: "https://torrentio.strem.fun", Manifest: addonManifest{ID: "t", Name: "Torrentio", Resources: []addonResource{{Name: "stream"}}, Types: []string{"movie", "series"}}}}
	drawMu.Lock()
	defer drawMu.Unlock()
	homeLoads, backgroundRedraws = true, true
	defer func() { homeLoads, backgroundRedraws = false, false }()
	cfg := pbSettingsNow()
	cfg.NoWarm = true
	pause := func(d time.Duration) { drawMu.Unlock(); time.Sleep(d); drawMu.Lock() }
	c.pb.view = "discover"
	c.showPage()
	pause(14 * time.Second)
	look(t, c, "live-home", 0)
	look(t, c, "live-home-2", 1200)
	c.pbShow(metaItem{ID: "tt4154796", Type: "movie", Name: "Avengers: Endgame"})
	pause(22 * time.Second)
	t.Logf("%d sources, %d loading, trouble %v", len(c.pb.sel.playable()), c.pb.sel.loading, c.pb.sel.errs)
	look(t, c, "live-film", 0)
	look(t, c, "live-film-2", 1000)
	look(t, c, "live-film-3", 2200)
	if d := c.pb.sel; len(d.people) > 0 {
		c.pbPerson(d.people[0])
		pause(9 * time.Second)
		look(t, c, "live-person", 0)
	}
	c.pbRoot("lists")
	c.showPage()
	pause(6 * time.Second)
	look(t, c, "live-lists", 0)
	c.pbRoot("addons")
	c.showPage()
	pause(8 * time.Second)
	look(t, c, "live-addons", 0)
	look(t, c, "live-addons-2", 1000)
	c.pbRoot("discover")
}
