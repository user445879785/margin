package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Lists of films on Letterboxd and MDBList: FilmLists.swift and ListStore.swift.

type filmList struct {
	Site    string   `json:"site"` // Letterboxd or MDBList
	Path    string   `json:"path"` // after the site's name: dave/list/oscars, lists/user/name
	Title   string   `json:"title"`
	Owner   string   `json:"owner,omitempty"`
	Likes   int      `json:"likes,omitempty"`
	Count   int      `json:"count,omitempty"`
	Posters []string `json:"posters,omitempty"`
}

func (l filmList) key() string { return l.Site + ":" + l.Path }

// listedTitle is one title of a list. Letterboxd names films by its own slug; IMDb is filled
// in when known.
type listedTitle struct {
	IMDb   string `json:"imdb,omitempty"`
	Slug   string `json:"slug,omitempty"`
	Name   string `json:"name"`
	Year   string `json:"year,omitempty"`
	Series bool   `json:"series,omitempty"`
}

func (t listedTitle) item() metaItem {
	m := metaItem{ID: t.IMDb, Type: "movie", Name: t.Name, ReleaseInfo: t.Year, Poster: metahub("poster", t.IMDb)}
	if t.Series {
		m.Type = "series"
	}
	if m.ID == "" {
		m.ID = "lb:" + t.Slug // its page is found when it's tapped
	}
	return m
}

// letterboxdName is a member's name out of what was typed ("" when it isn't one).
func letterboxdName(in string) string {
	v := strings.ToLower(strings.TrimSpace(in))
	if i := strings.Index(v, "letterboxd.com/"); i >= 0 {
		v = v[i+len("letterboxd.com/"):]
	}
	v, _, _ = strings.Cut(strings.TrimLeft(v, "@"), "/")
	if !re(`^[a-z0-9_]{2,30}$`).MatchString(v) {
		return ""
	}
	return v
}

func watchlistOf(user string) filmList {
	return filmList{Site: "Letterboxd", Path: user + "/watchlist", Title: "My Watchlist", Owner: user}
}

// letterboxdListPath: a list's address gives dave/list/oscars, other pages "".
func letterboxdListPath(link string) string {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Host != "letterboxd.com" && !strings.HasSuffix(u.Host, ".letterboxd.com") {
		return ""
	}
	p := strings.FieldsFunc(u.Path, func(r rune) bool { return r == '/' })
	if len(p) < 3 || p[1] != "list" {
		return ""
	}
	return strings.Join(p[:3], "/")
}

func letterboxdFilms(page string) []listedTitle {
	var out []listedTitle
	seen := map[string]bool{}
	for _, m := range re(`data-item-name="([^"]*)" data-item-slug="([^"]+)"`).FindAllStringSubmatch(page, -1) {
		if seen[m[2]] {
			continue
		}
		seen[m[2]] = true
		name := plainHTML(m[1])
		year := firstMatch(`\((\d{4})\)$`, name)
		if year != "" {
			name = strings.TrimSpace(strings.TrimSuffix(name, "("+year+")"))
		}
		out = append(out, listedTitle{Slug: m[2], Name: name, Year: year})
	}
	return out
}

// letterboxdActivity: a member's public feed has the films they logged lately and the lists
// they published.
func letterboxdActivity(ctx context.Context, user string) (films []listedTitle, lists []filmList, err error) {
	feed, err := webText(ctx, "https://letterboxd.com/"+user+"/rss/")
	if err != nil {
		return nil, nil, err
	}
	seen := map[string]bool{}
	for _, it := range strings.Split(feed, "<item>")[1:] {
		link := firstMatch(`<link>(.*?)</link>`, it)
		if p := letterboxdListPath(link); p != "" {
			lists = append(lists, filmList{Site: "Letterboxd", Path: p, Title: plainHTML(firstMatch(`<title>(.*?)</title>`, it)), Owner: user})
		} else if s := firstMatch(`/film/([a-z0-9-]+)/`, link); s != "" && !seen[s] {
			seen[s] = true
			name := plainHTML(firstMatch(`<letterboxd:filmTitle>(.*?)</`, it))
			if name == "" {
				name = s
			}
			films = append(films, listedTitle{Slug: s, Name: name, Year: firstMatch(`<letterboxd:filmYear>(.*?)</`, it)})
		}
	}
	return films, lists, nil
}

// letterboxdListInfo: a list's name, owner and size from its page.
func letterboxdListInfo(ctx context.Context, path string) filmList {
	l := filmList{Site: "Letterboxd", Path: path, Owner: strings.SplitN(path, "/", 2)[0], Title: path[strings.LastIndex(path, "/")+1:]}
	page, err := webText(ctx, "https://letterboxd.com/"+path+"/")
	if err != nil {
		return l
	}
	if t := plainHTML(firstMatch(`<meta property="og:title" content="([^"]*)"`, page)); t != "" {
		l.Title = t
	}
	l.Count, _ = strconv.Atoi(strings.ReplaceAll(firstMatch(`content="A list of ([\d,]+) films`, page), ",", ""))
	return l
}

// mdblistTop: the most liked public lists.
func mdblistTop(ctx context.Context) ([]filmList, error) {
	page, err := webText(ctx, "https://mdblist.com/toplists/")
	if err != nil {
		return nil, err
	}
	var out []filmList
	num := func(s string) int { n, _ := strconv.Atoi(strings.ReplaceAll(s, ",", "")); return n }
	for _, card := range strings.Split(page, `<article class="related-list-card`)[1:] {
		l := filmList{Site: "MDBList", Path: firstMatch(`href="/(lists/[^"/]+/[^"/?]+)"`, card),
			Title: plainHTML(firstMatch(`related-list-meta__title">\s*<a[^>]*>(.*?)</a>`, card)),
			Owner: plainHTML(firstMatch(`related-list-meta__user"[^>]*>(.*?)</a>`, card)),
			Likes: num(firstMatch(`related-list-meta__likes">\s*<span[^>]*>\s*([\d,]+)`, card)),
			Count: num(firstMatch(`related-list-meta__items">\s*([\d,]+)`, card))}
		if l.Path == "" || l.Title == "" {
			continue
		}
		for _, m := range re(`poster--\d" src="([^"]+)"`).FindAllStringSubmatch(card, 4) {
			l.Posters = append(l.Posters, m[1])
		}
		out = append(out, l)
	}
	return out, nil
}

// mdblistSearch: every public list with these words in its name. Needs the user's own free
// key, which is sent nowhere else.
func mdblistSearch(ctx context.Context, q, key string) ([]filmList, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", "https://api.mdblist.com/lists/search?query="+url.QueryEscape(q), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := webClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &httpStatusError{"mdblist", resp.Status}
	}
	var rows []struct {
		Name  string `json:"name"`
		Slug  string `json:"slug"`
		User  string `json:"user_name"`
		Likes int    `json:"likes"`
		Items int    `json:"items"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rows); err != nil {
		return nil, err
	}
	var out []filmList
	for _, r := range rows {
		if r.User != "" && r.Slug != "" {
			out = append(out, filmList{Site: "MDBList", Path: "lists/" + r.User + "/" + r.Slug, Title: r.Name, Owner: r.User, Likes: r.Likes, Count: r.Items})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Likes > out[j].Likes })
	return out, nil
}

// listPage is one page of a list's titles; more says whether another follows.
func listPage(ctx context.Context, l filmList, n int) (titles []listedTitle, more bool, err error) {
	if l.Site == "MDBList" {
		var rows []struct {
			Title string `json:"title"`
			IMDb  string `json:"imdb_id"`
			Kind  string `json:"mediatype"`
			Year  int    `json:"release_year"`
		}
		if err := getJSON(ctx, "https://mdblist.com/"+l.Path+"/json", &rows); err != nil {
			return nil, false, err
		}
		for _, r := range rows {
			if imdbRe.MatchString(r.IMDb) {
				t := listedTitle{IMDb: r.IMDb, Name: r.Title, Series: r.Kind == "show"}
				if r.Year > 0 {
					t.Year = strconv.Itoa(r.Year)
				}
				titles = append(titles, t)
			}
		}
		return titles, false, nil
	}
	u := "https://letterboxd.com/" + l.Path + "/"
	if n > 1 {
		u += "page/" + strconv.Itoa(n) + "/"
	}
	page, err := webText(ctx, u)
	if err != nil {
		return nil, false, err
	}
	return identified(ctx, letterboxdFilms(page)), strings.Contains(page, `<a class="next"`), nil
}

// identified adds the IMDb ids Wikidata knows: they bring the poster and open at once.
func identified(ctx context.Context, films []listedTitle) []listedTitle {
	slugs := make([]string, len(films))
	for i, f := range films {
		slugs[i] = f.Slug
	}
	ids := letterboxdIMDb(ctx, slugs)
	for i := range films {
		films[i].IMDb = ids[films[i].Slug]
	}
	return films
}

// letterboxdFilmID: the IMDb id written on a film's own page, for films Wikidata doesn't know.
func letterboxdFilmID(ctx context.Context, slug string) string {
	page, err := webText(ctx, "https://letterboxd.com/film/"+slug+"/")
	if err != nil {
		return ""
	}
	return firstMatch(`imdb\.com/title/(tt\d+)`, page)
}

// --- what the Lists tab keeps ---

var officialLists = []filmList{{Site: "Letterboxd", Path: "official/list/letterboxds-top-500-films", Title: "Letterboxd's Top 500 Films", Owner: "Letterboxd", Count: 500}}

type listStore struct {
	mu            sync.Mutex
	dir           string
	loaded        bool
	recent        []listedTitle
	mine          []filmList
	Added, Famous []filmList
	FamousAt      time.Time
	w             laterWrite
	busy          bool   // connecting
	loading       bool   // the famous lists
	problem       string // the last thing that went wrong
}

var filmLists = &listStore{}

func (s *listStore) loadLocked() {
	if s.loaded && s.dir == playboxDir {
		return
	}
	s.dir, s.loaded = playboxDir, true
	s.recent, s.mine, s.Added, s.Famous, s.FamousAt = nil, nil, nil, nil, time.Time{}
	var f struct {
		Added, Famous []filmList
		FamousAt      time.Time
	}
	if readJSONFile(filepath.Join(s.dir, "lists.json"), &f) {
		s.Added, s.Famous, s.FamousAt = f.Added, f.Famous, f.FamousAt
	}
}

func (s *listStore) saveLocked() {
	writeJSONLater(&s.w, filepath.Join(s.dir, "lists.json"), map[string]any{"Added": s.Added, "Famous": s.Famous, "FamousAt": s.FamousAt})
}

type listsNow struct {
	recent               []listedTitle
	mine, added, famous  []filmList
	busy, loading, stale bool
	problem              string
}

func (s *listStore) now() listsNow {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	return listsNow{s.recent, s.mine, append([]filmList(nil), s.Added...), s.Famous, s.busy, s.loading, time.Since(s.FamousAt) > 24*time.Hour, s.problem}
}

func (s *listStore) isAdded(l filmList) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	for _, a := range s.Added {
		if a.key() == l.key() {
			return true
		}
	}
	return false
}

func (s *listStore) toggle(l filmList) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	for i, a := range s.Added {
		if a.key() == l.key() {
			s.Added = append(append([]filmList(nil), s.Added[:i]...), s.Added[i+1:]...)
			s.saveLocked()
			return
		}
	}
	s.Added = append([]filmList{l}, s.Added...)
	s.saveLocked()
}

// connect reads a member's feed; the words say what went wrong ("" when nothing did).
func (s *listStore) connect(ctx context.Context, name string) string {
	s.mu.Lock()
	s.loadLocked()
	s.busy = true
	s.mu.Unlock()
	films, lists, err := letterboxdActivity(ctx, name)
	if err == nil {
		films = identified(ctx, films)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy = false
	var se *httpStatusError
	switch {
	case errors.As(err, &se) && strings.HasPrefix(se.status, "404"):
		return "Letterboxd has no member called " + name + "."
	case err != nil:
		return "Couldn't reach Letterboxd: " + shortErr(err)
	}
	s.recent, s.mine = films, lists
	return ""
}

func (s *listStore) forgetMember() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recent, s.mine = nil, nil
}

func (s *listStore) loadFamous(ctx context.Context) {
	s.mu.Lock()
	s.loadLocked()
	if s.loading {
		s.mu.Unlock()
		return
	}
	s.loading = true
	s.mu.Unlock()
	top, err := mdblistTop(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loading, s.problem = false, ""
	if err != nil {
		s.problem = "Couldn't load the famous lists: " + shortErr(err)
	} else if len(top) > 0 {
		s.Famous, s.FamousAt = top, time.Now()
		s.saveLocked()
	}
}
