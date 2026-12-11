package main

import (
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The store lists every add-on of the public lists Playbox can use (adult ones, ones that
// bring nothing and duplicates left out, sources first), filters by chip and search, installs
// one with a tap, and an installed add-on's catalogs (any type, a required genre too) become
// Discover rows with a chip per type.
func TestAddonStoreCatalogue(t *testing.T) {
	c := testConsole(t)
	oldDir, oldAddons, oldClient, oldURLs, oldCat := playboxDir, addons, webClient, addonCatalogueURLs, addonCat
	playboxDir = t.TempDir()
	addons = &addonStore{loaded: true}
	addonCat = &addonCatalogue{}
	t.Cleanup(func() {
		playboxDir, addons, webClient, addonCatalogueURLs, addonCat = oldDir, oldAddons, oldClient, oldURLs, oldCat
	})
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/collection.json":
			w.Write([]byte(`[
 {"transportUrl":"` + srv.URL + `/anime/manifest.json","manifest":{"id":"anime","name":"Anime Kitsu","description":"Anime catalogs","resources":["catalog","meta"],"types":["anime"],"catalogs":[{"type":"anime","id":"kitsu-trending","name":"Trending","extra":[{"name":"genre","isRequired":true,"options":["Action","Drama"]}]}]}},
 {"transportUrl":"` + srv.URL + `/subs/manifest.json","manifest":{"id":"subs","name":"Subs Plus","resources":["subtitles"],"types":["movie","series"]}},
 {"transportUrl":"` + srv.URL + `/adult/manifest.json","manifest":{"id":"x","name":"Adult","resources":["stream"],"behaviorHints":{"adult":true}}},
 {"transportUrl":"` + srv.URL + `/nothing/manifest.json","manifest":{"id":"n","name":"Nothing","resources":["music"]}}
]`))
		case "/community.json":
			w.Write([]byte(`{"addons":[
 {"transportUrl":"` + srv.URL + `/torr/manifest.json","manifest":{"id":"torr","name":"Torrent Finder","description":"Torrent sources","resources":["stream"],"types":["movie","series"]}},
 {"transportUrl":"` + srv.URL + `/conf/manifest.json","manifest":{"id":"conf","name":"Debrid Sources","resources":["stream"],"types":["movie"],"behaviorHints":{"configurable":true,"configurationRequired":true}}},
 {"transportUrl":"` + srv.URL + `/subs/manifest.json","manifest":{"id":"subs","name":"Subs Plus (again)","resources":["subtitles"]}}
]}`))
		case "/anime/manifest.json":
			w.Write([]byte(`{"id":"anime","name":"Anime Kitsu","resources":["catalog","meta"],"types":["anime"],"catalogs":[{"type":"anime","id":"kitsu-trending","name":"Trending","extra":[{"name":"genre","isRequired":true,"options":["Action","Drama"]}]}]}`))
		case "/anime/catalog/anime/kitsu-trending/genre=Action.json":
			w.Write([]byte(`{"metas":[{"id":"kitsu:1","type":"anime","name":"Space Show"}]}`))
		case "/catalog/movie/top.json", "/catalog/series/top.json", "/catalog/movie/imdbRating.json", "/catalog/series/imdbRating.json":
			w.Write([]byte(`{"metas":[{"id":"tt1","type":"movie","name":"A Film"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	webClient = func() *http.Client { return srv.Client() }
	addonCatalogueURLs = []string{srv.URL + "/collection.json", srv.URL + "/community.json"}

	addonCat.refresh(nil)
	list, _, _ := addonCat.snapshot(nil)
	var names []string
	for _, a := range list {
		names = append(names, a.Manifest.Name)
	}
	if got := strings.Join(names, ","); got != "Debrid Sources,Torrent Finder,Anime Kitsu,Subs Plus" {
		t.Fatalf("catalogue %q", got)
	}

	drawMu.Lock()
	c.mode, c.screenOn = modePlaybox, true
	c.pb.view = "addons"
	c.showPage()
	shot(t, c, "addon-store")
	if out := os.Getenv("MARGIN_SHOTS"); out != "" { // the catalogue part, further down
		img := c.page.img
		sub := img.SubImage(image.Rect(0, 1650, img.Rect.Dx(), min(img.Rect.Dy(), 1650+1920)))
		f, _ := os.Create(filepath.Join(out, "addon-store-all.png"))
		png.Encode(f, sub)
		f.Close()
	}
	if !hasBtn(c, "pb:store:i:1") || !hasBtn(c, "pb:store:set:0") {
		drawMu.Unlock()
		t.Fatal("no Install / Set Up buttons")
	}
	c.playboxTap("pb:store:cat:subtitles")
	if len(c.pb.store.shown) != 1 || c.pb.store.shown[0].Manifest.Name != "Subs Plus" {
		drawMu.Unlock()
		t.Fatalf("subtitles chip: %+v", c.pb.store.shown)
	}
	c.playboxTap("pb:store:cat:")
	c.playboxTap("pb:store:set:0")
	if !strings.Contains(c.pb.store.note, "/conf/configure") {
		drawMu.Unlock()
		t.Fatalf("set-up note %q", c.pb.store.note)
	}
	k := -1
	for i, a := range c.pb.store.shown {
		if a.Manifest.ID == "anime" {
			k = i
		}
	}
	c.playboxTap("pb:store:i:" + itoa(k))
	drawMu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for !addons.isInstalled(srv.URL+"/anime/manifest.json") && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !addons.isInstalled(srv.URL + "/anime/manifest.json") {
		t.Fatal("not installed")
	}

	// Discover: Cinemeta's rows (faked) and the anime row with its first genre, and type chips.
	srcs := discoverSources()
	found := false
	for _, s := range srcs {
		if s.typ == "anime" && s.extra == "genre=Action" && strings.Contains(s.title, "Anime · Action") {
			found = true
		}
	}
	if !found {
		t.Fatalf("anime catalog not in Discover: %+v", srcs)
	}
	drawMu.Lock()
	c.pb.view = "discover"
	c.pb.disc = nil
	c.pb.discAt = time.Time{}
	c.showPage()
	drawMu.Unlock()
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		drawMu.Lock()
		done := !c.pb.discLoading && c.pb.disc != nil
		drawMu.Unlock()
		if done {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	drawMu.Lock()
	defer drawMu.Unlock()
	c.showPage()
	shot(t, c, "discover-type-chips")
	if !hasBtn(c, "pb:dtype:anime") {
		t.Fatalf("no anime chip (%d rows)", len(c.pb.disc))
	}
	c.playboxTap("pb:dtype:anime")
	shot(t, c, "discover-anime")
	if n := len(c.pb.items); n != 1 {
		t.Fatalf("anime chip shows %d titles, want 1", len(c.pb.items))
	}
}

func TestMetaHasEpisodes(t *testing.T) {
	for _, tc := range []struct {
		m    metaItem
		want bool
	}{
		{metaItem{Type: "movie", Videos: []metaVideo{{ID: "a"}}}, false},
		{metaItem{Type: "series"}, true},
		{metaItem{Type: "channel", Videos: []metaVideo{{ID: "a"}}}, true},
		{metaItem{Type: "tv"}, false},
	} {
		if got := tc.m.hasEpisodes(); got != tc.want {
			t.Errorf("%+v: %v", tc.m, got)
		}
	}
}
