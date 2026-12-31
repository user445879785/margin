package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The store lists every add-on of the public lists Playbox can use (the ones that bring
// nothing and duplicates left out), the most starred first, filters by chip and search,
// installs one with a tap, and an installed add-on's catalogs (any type, a required genre too)
// become lists on Home.
func TestAddonStoreCatalogue(t *testing.T) {
	c := testConsole(t)
	oldDir, oldAddons, oldClient, oldURLs, oldCat, oldStars := playboxDir, addons, webClient, addonCatalogueURLs, addonCat, addonStarsURL
	playboxDir = t.TempDir()
	addons = &addonStore{loaded: true}
	addonCat = &addonCatalogue{}
	t.Cleanup(func() {
		playboxDir, addons, webClient, addonCatalogueURLs, addonCat, addonStarsURL = oldDir, oldAddons, oldClient, oldURLs, oldCat, oldStars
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
		case "/stars":
			w.Write([]byte(`{"addons":[{"manifestUrl":"` + srv.URL + `/torr/manifest.json","manifest":{"id":"torr","name":"Torrent Finder"},"stars":1234,"categories":[{"name":"Torrents"}]},
 {"manifestUrl":"https://elsewhere.example/manifest.json","manifest":{"id":"anime","name":"Anime Kitsu","resources":["music"]},"stars":77,"categories":[{"name":"Anime"}]}],"pagination":{"totalPages":1}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	webClient = func() *http.Client { return srv.Client() }
	addonCatalogueURLs = []string{srv.URL + "/collection.json", srv.URL + "/community.json"}
	addonStarsURL = srv.URL + "/stars?page="

	addonCat.refresh(nil)
	list, _, _ := addonCat.snapshot(nil)
	var names []string
	for _, a := range list {
		names = append(names, a.Manifest.Name)
	}
	// The most starred first; the adult one is kept, and shown only when asked to.
	if got := strings.Join(names, ","); got != "Torrent Finder,Anime Kitsu,Adult,Debrid Sources,Subs Plus" {
		t.Fatalf("catalogue %q", got)
	}
	if list[0].Stars != 1234 || list[1].Stars != 77 || !list[0].isIn("Torrents") || list[0].isIn("Web") || !list[1].isIn("Anime") || !list[2].adult() {
		t.Fatalf("stars and categories: %+v", list)
	}

	drawMu.Lock()
	c.mode, c.screenOn = modePlaybox, true
	c.pb.view = "addons"
	c.showPage()
	shot(t, c, "addon-store")
	c.setScroll(modePlaybox, 900)
	c.showPage()
	shot(t, c, "addon-store-all")
	if !hasBtn(c, "pb:store:i:1") || !hasBtn(c, "pb:store:set:2") {
		drawMu.Unlock()
		t.Fatal("no Install / Set Up buttons")
	}
	c.playboxTap("pb:store:cat:subtitles")
	if len(c.pb.store.shown) != 1 || c.pb.store.shown[0].Manifest.Name != "Subs Plus" {
		drawMu.Unlock()
		t.Fatalf("subtitles chip: %+v", c.pb.store.shown)
	}
	c.playboxTap("pb:store:cat:")
	c.playboxTap("pb:store:set:2")
	if !strings.Contains(c.pb.store.note, "/conf/configure") {
		drawMu.Unlock()
		t.Fatalf("set-up note %q", c.pb.store.note)
	}
	shot(t, c, "addon-setup")
	c.playboxTap("pb:back")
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

	// Home gets a list for the anime catalog, with its first genre.
	found := false
	for _, h := range allHomeSources(addons.all()) {
		if h.typ == "anime" && h.extra == "genre=Action" && strings.Contains(h.title, "Trending · Action") {
			found = true
		}
	}
	if !found {
		t.Fatalf("anime catalog not on Home: %+v", allHomeSources(addons.all()))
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
