package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Rotten Tomatoes and Letterboxd scores, and Letterboxd's popular reviews, for one title:
// TitleScores.swift. Wikidata says which page belongs to an IMDb id, so a remake never gets
// the wrong score. Titles it doesn't know are tried under their name, and kept only if the
// page itself names the same IMDb id (Letterboxd) or the same year (Rotten Tomatoes).

type filmReview struct {
	ID      string `json:"id"`
	Author  string `json:"author"`
	Stars   string `json:"stars,omitempty"`
	Text    string `json:"text"`
	Likes   int    `json:"likes,omitempty"`
	Spoiler bool   `json:"spoiler,omitempty"`
}

type titleScores struct {
	Critics    int          `json:"critics"`  // percent, -1 unknown
	Audience   int          `json:"audience"` // percent, -1 unknown
	Letterboxd float64      `json:"letterboxd,omitempty"`
	Slug       string       `json:"slug,omitempty"`
	Reviews    []filmReview `json:"reviews,omitempty"`
	About      string       `json:"about,omitempty"`
	People     []person     `json:"people,omitempty"`
	Ratings    int          `json:"ratings,omitempty"`
	Reviewed   int          `json:"reviewed,omitempty"`
	Date       time.Time    `json:"date"`
}

func (s *titleScores) none() bool { return s.Critics < 0 && s.Audience < 0 && s.Letterboxd == 0 }

type scoreStore struct {
	mu      sync.Mutex
	dir     string // the folder known was read from
	known   map[string]*titleScores
	running map[string]chan struct{}
	w       laterWrite
}

var scoreBook = &scoreStore{running: map[string]chan struct{}{}}

func (b *scoreStore) loadLocked() {
	if b.known == nil || b.dir != playboxDir {
		b.dir, b.known = playboxDir, map[string]*titleScores{}
		readJSONFile(filepath.Join(b.dir, "scores.json"), &b.known)
	}
}

// kept is the scores already here, or nil. It never waits for the internet.
func (b *scoreStore) kept(id string) *titleScores {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadLocked()
	return b.known[id]
}

// fresh: the kept scores are good for now.
func (b *scoreStore) fresh(id string, series bool) bool {
	s := b.kept(id)
	if s == nil {
		return false
	}
	if s.Critics >= 0 && (series || s.Letterboxd > 0) {
		return time.Since(s.Date) < 5*24*time.Hour
	}
	return time.Since(s.Date) < 6*time.Hour
}

// get finds the scores, asking the sites when what's kept is old. Runs in the background.
func (b *scoreStore) get(ctx context.Context, m metaItem) *titleScores {
	id := imdbOf(m.ID)
	if id == "" {
		return nil
	}
	series := m.Type == "series"
	if b.fresh(id, series) {
		return b.kept(id)
	}
	b.mu.Lock()
	if ch := b.running[id]; ch != nil {
		b.mu.Unlock()
		<-ch
		return b.kept(id)
	}
	ch := make(chan struct{})
	b.running[id] = ch
	b.mu.Unlock()
	s := fetchScores(ctx, id, m.Name, firstMatch(`(\d{4})`, m.ReleaseInfo), series)
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.running, id)
	close(ch)
	if s.none() { // nothing answered: an older answer is better, and it's asked again next time
		if old := b.known[id]; old != nil {
			return old
		}
		return s
	}
	b.known[id] = s
	if len(b.known) > 150 {
		ids := make([]string, 0, len(b.known))
		for k := range b.known {
			ids = append(ids, k)
		}
		sort.Slice(ids, func(i, j int) bool { return b.known[ids[i]].Date.After(b.known[ids[j]].Date) })
		for _, k := range ids[100:] {
			delete(b.known, k)
		}
	}
	writeJSONLater(&b.w, filepath.Join(b.dir, "scores.json"), b.known)
	return s
}

func fetchScores(ctx context.Context, id, name, year string, series bool) *titleScores {
	rt, lb := "", ""
	rows, _ := wikidata(ctx, `SELECT ?rt ?lb WHERE { ?x wdt:P345 "`+id+`". OPTIONAL { ?x wdt:P1258 ?rt } OPTIONAL { ?x wdt:P6127 ?lb } }`)
	for _, r := range rows {
		if rt == "" {
			rt = r["rt"]
		}
		if lb == "" {
			lb = r["lb"]
		}
	}
	out := &titleScores{Critics: -1, Audience: -1, Date: time.Now()}
	critics, audience := -1, -1
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		critics, audience = rottenTomatoes(ctx, rt, name, year, series)
	}()
	letterboxdFilm(ctx, out, id, lb, name, year, series)
	wg.Wait()
	out.Critics, out.Audience = critics, audience
	return out
}

func letterboxdFilm(ctx context.Context, out *titleScores, id, slug, name, year string, series bool) {
	slugs := []string{slug}
	if slug == "" {
		if series {
			return
		}
		guess := slugOf(name, "-")
		slugs = []string{guess}
		if year != "" {
			slugs = []string{guess + "-" + year, guess}
		}
	}
	for _, s := range slugs {
		page, err := webText(ctx, "https://letterboxd.com/film/"+s+"/")
		if err != nil || slug == "" && !strings.Contains(page, "imdb.com/title/"+id+"/") {
			continue
		}
		out.Letterboxd, _ = strconv.ParseFloat(firstMatch(`"aggregateRating":\{[^}]*"ratingValue":([0-9.]+)`, page), 64)
		out.Slug = s
		out.Reviews = letterboxdReviews(page)
		if len(out.Reviews) > 24 {
			out.Reviews = out.Reviews[:24]
		}
		out.About = plainHTML(firstMatch(`<meta property="og:description" content="([^"]*)"`, page))
		out.People = letterboxdPeople(page)
		out.Ratings, _ = strconv.Atoi(firstMatch(`"ratingCount":(\d+)`, page))
		out.Reviewed, _ = strconv.Atoi(firstMatch(`"reviewCount":(\d+)`, page))
		return
	}
}

func letterboxdReviews(page string) []filmReview {
	var out []filmReview
	seen := map[string]bool{}
	parts := strings.Split(page, `<article class="production-viewing`)
	for _, p := range parts[1:] {
		id := firstMatch(`data-viewing-id="(\d+)"`, p)
		author := plainHTML(firstMatch(`class="displayname">(.*?)</strong>`, p))
		text := plainHTML(firstMatch(`js-review-body[^>]*>(.*?)</div>`, p))
		if id == "" || seen[id] || author == "" || text == "" {
			continue
		}
		seen[id] = true
		likes, _ := strconv.Atoi(firstMatch(`data-count="(\d+)"`, p))
		out = append(out, filmReview{ID: id, Author: author, Stars: firstMatch(`<title>([★½]+)</title>`, p), Text: text, Likes: likes,
			Spoiler: strings.Contains(p, "js-spoiler-container")})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Likes > out[j].Likes })
	return out
}

func rottenTomatoes(ctx context.Context, path, name, year string, series bool) (critics, audience int) {
	paths := []string{path}
	if path == "" {
		guess := "m/" + slugOf(name, "_")
		if series {
			guess = "tv/" + slugOf(name, "_")
		}
		paths = []string{guess}
		if year != "" && !series {
			paths = []string{guess + "_" + year, guess}
		}
	}
	for _, p := range paths {
		page, err := webText(ctx, "https://www.rottentomatoes.com/"+p)
		if err != nil || path == "" && (year == "" || firstMatch(`"releaseYear":"?(\d{4})`, page) != year) {
			continue
		}
		var card map[string]json.RawMessage
		if json.Unmarshal([]byte(firstMatch(`id="media-scorecard-json"[^>]*>(.*?)</script>`, page)), &card) != nil {
			continue
		}
		percent := func(k string) int {
			var s struct {
				P string `json:"scorePercent"`
			}
			json.Unmarshal(card[k], &s)
			n, err := strconv.Atoi(re(`\D`).ReplaceAllString(s.P, ""))
			if err != nil {
				return -1
			}
			return n
		}
		return percent("criticsScore"), percent("audienceScore")
	}
	return -1, -1
}

// shortCount: 1.2M, 34K, 950.
func shortCount(n int) string {
	switch {
	case n >= 1000000:
		return strings.TrimSuffix(strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64), ".0") + "M"
	case n >= 10000:
		return strconv.Itoa(n/1000) + "K"
	case n >= 1000:
		return strings.TrimSuffix(strconv.FormatFloat(float64(n)/1e3, 'f', 1, 64), ".0") + "K"
	}
	return strconv.Itoa(n)
}
