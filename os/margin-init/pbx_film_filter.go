package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Home's drop-down filters: FilmFilter.swift. Kind, category, who made it, length, year.

type filmFilter struct{ kind, category, maker, length, years string }

func (f filmFilter) empty() bool { return f == filmFilter{} }

var filmKinds = []string{"Movies", "TV Shows"}
var filmLengths = []struct {
	name     string
	from, to float64
}{{"Under 30 min", 0, 30}, {"30 min to 1 h", 30, 60}, {"1 h to 1 h 30", 60, 90}, {"1 h 30 to 2 h", 90, 120}, {"2 h to 2 h 30", 120, 150}, {"Over 2 h 30", 150, 10000}}
var filmYears = []string{"This Year", "Last Year", "Last 5 Years", "Last 10 Years", "Older Than 5 Years", "Older Than 10 Years", "Older Than 20 Years"}
var filmServices = []string{"Netflix", "Apple TV", "HBO", "HBO Max", "Prime Video", "Disney+", "Paramount+", "Hulu", "Peacock", "AMC", "FX", "Showtime"}
var filmStudios = []string{"A24", "Paramount", "Warner Bros.", "Universal", "Disney", "Marvel", "Pixar", "20th Century", "Columbia", "Sony", "Lionsgate", "MGM",
	"Lucasfilm", "DC Studios", "DreamWorks Animation", "Illumination", "Studio Ghibli", "Neon", "Blumhouse", "Focus Features", "Searchlight", "Toei Animation"}

// filmCategories: Cinemeta's own names, and the words that stand for each elsewhere.
var filmCategories = []struct {
	name  string
	words []string
}{
	{"Action", []string{"action"}}, {"Adventure", []string{"adventure"}}, {"Animation", []string{"animat", "anime"}}, {"Biography", []string{"biograph"}},
	{"Comedy", []string{"comedy", "sitcom"}}, {"Crime", []string{"crime", "gangster", "police"}}, {"Documentary", []string{"documentar"}}, {"Drama", []string{"drama"}},
	{"Family", []string{"family", "children"}}, {"Fantasy", []string{"fantasy"}}, {"History", []string{"histor"}}, {"Horror", []string{"horror"}},
	{"Mystery", []string{"mystery", "detective", "whodunit"}}, {"Romance", []string{"roman"}}, {"Sci-Fi", []string{"science fiction", "sci-fi"}},
	{"Sport", []string{"sport"}}, {"Thriller", []string{"thriller"}}, {"War", []string{"war film", "war drama", "war tele"}}, {"Western", []string{"western"}},
}

func yearRange(name string, now int) (int, int) {
	switch name {
	case "This Year":
		return now, now
	case "Last Year":
		return now - 1, now - 1
	case "Last 5 Years":
		return now - 4, now
	case "Last 10 Years":
		return now - 9, now
	case "Older Than 5 Years":
		return 1880, now - 5
	case "Older Than 10 Years":
		return 1880, now - 10
	case "Older Than 20 Years":
		return 1880, now - 20
	}
	return 0, 9999
}

// filmMinutes reads "121 min", "1h 30min", "2 h" (0: not said; "1 min" is a gap in the list).
func filmMinutes(text string) float64 {
	total, num, found := 0.0, "", false
	for _, r := range strings.ToLower(text) {
		if unicode.IsDigit(r) || r == '.' {
			num += string(r)
			continue
		}
		v, err := strconv.ParseFloat(num, 64)
		if err != nil {
			continue
		}
		switch {
		case r == 'h':
			total, found, num = total+v*60, true, ""
		case r == 'm':
			total, found, num = total+v, true, ""
		case r != ' ':
			num = ""
		}
	}
	if !found {
		total, _ = strconv.ParseFloat(num, 64)
	}
	if total <= 2 {
		return 0
	}
	return total
}

func itemYear(m metaItem) int {
	if len(m.ReleaseInfo) < 4 {
		return 0
	}
	y, _ := strconv.Atoi(m.ReleaseInfo[:4])
	return y
}

type fit int

const (
	fitNo fit = iota
	fitUnsure
	fitYes
)

// fits: whether a title fits, as far as it says.
func (f filmFilter) fits(m metaItem, now int) fit {
	if f.kind != "" && m.Type != map[string]string{"Movies": "movie", "TV Shows": "series"}[f.kind] {
		return fitNo
	}
	out := fitYes
	if f.years != "" {
		y := itemYear(m)
		if a, b := yearRange(f.years, now); y == 0 || y < a || y > b {
			return fitNo
		}
	}
	if f.category != "" {
		words := []string{strings.ToLower(f.category)}
		for _, c := range filmCategories {
			if c.name == f.category {
				words = append(words, c.words...)
			}
		}
		ok := false
		for _, g := range m.Genres {
			g = strings.ToLower(g)
			ok = ok || g == words[0]
			for _, w := range words[1:] {
				ok = ok || strings.Contains(g, w)
			}
		}
		if len(m.Genres) == 0 {
			out = fitUnsure
		} else if !ok {
			return fitNo
		}
	}
	if f.length != "" {
		min := filmMinutes(m.Runtime)
		if min == 0 {
			return fitUnsure
		}
		for _, l := range filmLengths {
			if l.name == f.length && (min < l.from || min >= l.to) {
				return fitNo
			}
		}
	}
	return out
}

// --- finding them ---

// filterSource finds a filter's titles a good many at a time, best known first.
type filterSource struct {
	f     filmFilter
	now   int
	next  map[string]int // how far each catalog was read; -1 once used up
	known map[string]bool
	made  []metaItem // a maker's titles still to look at
	begun bool
	ended bool
}

func newFilterSource(f filmFilter) *filterSource {
	return &filterSource{f: f, now: time.Now().Year(), next: map[string]int{}, known: map[string]bool{}}
}

func (s *filterSource) more(ctx context.Context, wanted int) ([]metaItem, error) {
	if s.f.maker != "" {
		return s.fromMaker(ctx, wanted), ctx.Err()
	}
	kinds := []string{"movie", "series"}
	if s.f.kind == "Movies" {
		kinds = kinds[:1]
	} else if s.f.kind == "TV Shows" {
		kinds = kinds[1:]
	}
	extra := ""
	if s.f.category != "" {
		extra = "genre=" + s.f.category
	}
	pages := 1
	if s.f.length != "" || s.f.years != "" { // a narrow filter leaves few titles of each page
		pages = 4
	}
	asked := s.f
	asked.category = "" // the catalog itself answered for the category
	var found []metaItem
	for round := 0; round < 8 && len(found) < wanted && !s.ended; round++ {
		type ask struct {
			typ   string
			page  int
			skip  int
			items []metaItem
			err   error
		}
		var asks []*ask
		for p := 0; p < pages; p++ {
			for _, k := range kinds {
				if s.next[k] >= 0 {
					asks = append(asks, &ask{typ: k, page: p, skip: s.next[k] + p*50})
				}
			}
		}
		if len(asks) == 0 {
			s.ended = true
			break
		}
		var wg sync.WaitGroup
		for _, a := range asks {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ex := extra
				if a.skip > 0 {
					if ex != "" {
						ex += "&"
					}
					ex += fmt.Sprintf("skip=%d", a.skip)
				}
				a.items, a.err = fetchCatalogExtra(ctx, cinemetaBase, a.typ, "top", ex)
			}()
		}
		wg.Wait()
		for _, a := range asks {
			if a.err != nil {
				return found, a.err
			}
		}
		for _, a := range asks {
			if len(a.items) == 0 {
				s.next[a.typ] = -1
			} else if s.next[a.typ] >= 0 {
				s.next[a.typ] = max(s.next[a.typ], a.skip+50)
			}
		}
		// Films and series in turn.
		for p := 0; p < pages; p++ {
			var row [][]metaItem
			width := 0
			for _, a := range asks {
				if a.page == p {
					row = append(row, a.items)
					width = max(width, len(a.items))
				}
			}
			for i := 0; i < width; i++ {
				for _, items := range row {
					if i < len(items) && !s.known[items[i].ID] && !items[i].adult() && asked.fits(items[i], s.now) == fitYes {
						s.known[items[i].ID] = true
						found = append(found, items[i])
					}
				}
			}
		}
	}
	return found, nil
}

func (s *filterSource) fromMaker(ctx context.Context, wanted int) []metaItem {
	if !s.begun {
		s.begun = true
		for _, m := range makerTitles(s.f.maker) {
			if !m.adult() && s.f.fits(m, s.now) != fitNo {
				s.made = append(s.made, m)
			}
		}
	}
	var found []metaItem
	for len(found) < wanted && len(s.made) > 0 && ctx.Err() == nil {
		n := min(24, len(s.made))
		part := s.made[:n]
		s.made = s.made[n:]
		sure := make([]*metaItem, n)
		sem := make(chan struct{}, 8)
		var wg sync.WaitGroup
		for i := range part {
			m := part[i]
			if s.f.fits(m, s.now) == fitYes {
				sure[i] = &m
				continue
			}
			wg.Add(1)
			go func() { // what the book doesn't say, Cinemeta does
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				full, err := fetchMeta(ctx, cinemetaBase, m.Type, m.ID)
				if err != nil {
					return
				}
				m.Genres = append(append([]string(nil), m.Genres...), full.Genres...)
				if m.Runtime == "" {
					m.Runtime = full.Runtime
				}
				m.Description, m.IMDbRating = full.Description, full.IMDbRating
				if s.f.fits(m, s.now) == fitYes {
					sure[i] = &m
				}
			}()
		}
		wg.Wait()
		for _, m := range sure {
			if m != nil {
				found = append(found, *m)
			}
		}
	}
	s.ended = len(s.made) == 0
	return found
}

// --- the makers' book ---

// pbx_makers.json: what each studio and service made, best known first (from Wikidata and
// Cinemeta, made with the iPhone app).
//
//go:embed pbx_makers.json
var makersJSON []byte

var makerBook struct {
	once  sync.Once
	pages map[string]json.RawMessage
}

// makerTitles reads one maker's page only: the whole book in memory would be large here.
func makerTitles(name string) []metaItem {
	makerBook.once.Do(func() {
		var file struct {
			Makers map[string]json.RawMessage `json:"makers"`
		}
		if json.Unmarshal(makersJSON, &file) == nil {
			makerBook.pages = file.Makers
		}
	})
	var rows [][]any
	json.Unmarshal(makerBook.pages[name], &rows)
	out := make([]metaItem, 0, len(rows))
	for _, r := range rows {
		if len(r) < 6 {
			continue
		}
		id, _ := r[0].(string)
		title, _ := r[1].(string)
		year, _ := r[2].(float64)
		series, _ := r[3].(float64)
		mins, _ := r[4].(float64)
		if !strings.HasPrefix(id, "tt") || title == "" || year == 0 {
			continue
		}
		m := metaItem{ID: id, Type: "movie", Name: title, Poster: metahub("poster", id), ReleaseInfo: strconv.Itoa(int(year))}
		if series == 1 {
			m.Type = "series"
		}
		if mins > 0 {
			m.Runtime = fmt.Sprintf("%d min", int(mins))
		}
		gs, _ := r[5].([]any)
		for _, g := range gs {
			if s, ok := g.(string); ok {
				m.Genres = append(m.Genres, s)
			}
		}
		out = append(out, m)
	}
	return out
}

// metahub is the address of an IMDb title's picture: poster, background or logo.
func metahub(kind, id string) string {
	id, _, _ = strings.Cut(id, ":")
	if !strings.HasPrefix(id, "tt") {
		return ""
	}
	return "https://images.metahub.space/" + kind + "/medium/" + id + "/img"
}
