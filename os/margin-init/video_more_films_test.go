package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// A film's player has "More like this": the top titles of its genre (itself left out); a tap
// closes the player and opens that title's page.
func TestFilmMoreLikeThis(t *testing.T) {
	c := testConsole(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/catalog/movie/top/genre=Comedy.json" {
			w.Write([]byte(`{"metas":[{"id":"tt1","type":"movie","name":"Buddy"},{"id":"tt2","type":"movie","name":"Another Comedy","releaseInfo":"2019","imdbRating":"7.1"},{"id":"tt3","type":"movie","name":"Third One"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	oldBase, oldClient := filmsMoreBase, webClient
	filmsMoreBase, webClient = srv.URL, func() *http.Client { return srv.Client() }
	defer func() { filmsMoreBase, webClient = oldBase, oldClient }()
	drawMu.Lock()
	v := gestPlayer(t, c)
	v.req.item = metaItem{ID: "tt1", Type: "movie", Name: "Buddy", Genres: []string{"Comedy"}}
	c.videoRedraw()
	found := false
	for _, b := range v.buttons {
		found = found || b.id == "v:more"
	}
	if !found {
		drawMu.Unlock()
		t.Fatal("no More like this button")
	}
	c.videoMoreToggle()
	drawMu.Unlock()
	waitFor(t, "the films", func() bool { return !v.more.loading })
	drawMu.Lock()
	defer drawMu.Unlock()
	if len(v.more.films) != 2 || v.more.films[0].ID != "tt2" || v.more.list[0].Channel != "2019 · ★ 7.1" {
		t.Fatalf("films %+v / %+v", v.more.films, v.more.list)
	}
	c.videoRedraw()
	shot(t, c, "film-more-like-this")
	c.videoTap("v:more:1")
	if c.vid != nil || c.pb.sel == nil || c.pb.sel.item.ID != "tt3" {
		t.Fatalf("tap didn't open the title's page (vid %v)", c.vid != nil)
	}
}
