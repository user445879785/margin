package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// Podcasts > For You (2026-12-03, user: "the podcasts have no recommendations tab, it's
// awful"): Apple's charts. The top shows overall, then the top of each genre, the genres of the
// shows followed first ("Because you follow ..."). Apple's chart lists give show ids only, so
// one lookup per list turns them into shows with their feeds. A chart that fails falls back to
// Apple's search for the genre's name. Lists are kept on the tablet (podcasts.json) and asked
// again after a day.

var appleChartsBase = "https://rss.applemarketingtools.com"

type pcChart struct {
	Shows []pcShow  `json:"shows"`
	At    time.Time `json:"at"`
}

type pcGenre struct{ ID, Name string }

// pcGenres: Apple's podcast genres For You offers (mostly English, learning first).
var pcGenres = []pcGenre{
	{"1304", "Education"}, {"1498", "Language Learning"}, {"1533", "Science"}, {"1318", "Technology"},
	{"1487", "History"}, {"1324", "Society & Culture"}, {"1321", "Business"}, {"1489", "News"},
	{"1512", "Health & Fitness"}, {"1488", "True Crime"}, {"1303", "Comedy"}, {"1545", "Sports"},
	{"1309", "TV & Film"}, {"1301", "Arts"}, {"1483", "Fiction"},
}

func pcGenreName(id string) string {
	for _, g := range pcGenres {
		if g.ID == id {
			return g.Name
		}
	}
	return ""
}

// pcChartNow is a chart's shows (kept) and whether it should be asked again.
func pcChartNow(key string) ([]pcShow, bool) {
	var ch pcChart
	var ok bool
	pcData.do(func() { ch, ok = pcData.Charts[key] })
	return ch.Shows, !ok || time.Since(ch.At) > 24*time.Hour
}

func pcSetChart(key string, shows []pcShow) {
	pcData.do(func() {
		if pcData.Charts == nil {
			pcData.Charts = map[string]pcChart{}
		}
		pcData.Charts[key] = pcChart{shows, time.Now()}
		pcData.saveLocked()
	})
}

// pcFetchChart reads a chart: "top" or "genre:<id>".
func pcFetchChart(ctx context.Context, key string) ([]pcShow, error) {
	var ids []string
	var err error
	if key == "top" {
		ids, err = appleTopIDs(ctx)
	} else {
		ids, err = itunesGenreIDs(ctx, strings.TrimPrefix(key, "genre:"))
	}
	if err == nil && len(ids) > 0 {
		shows, lerr := itunesLookup(ctx, ids)
		if lerr == nil && len(shows) > 0 {
			return shows, nil
		}
		err = lerr
	}
	log.Printf("podcasts: chart %s: %v: searching instead", key, err)
	name := "podcast"
	if g := pcGenreName(strings.TrimPrefix(key, "genre:")); g != "" {
		name = g
	}
	u := itunesBase + "/search?media=podcast&entity=podcast&limit=30&term=" + url.QueryEscape(name)
	if strings.HasPrefix(key, "genre:") {
		u += "&genreId=" + url.QueryEscape(strings.TrimPrefix(key, "genre:"))
	}
	resp, err := webGetCtx(ctx, u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return parseITunes(io.LimitReader(resp.Body, 8<<20))
}

// appleTopIDs: the top shows in the US (Apple's marketing feed).
func appleTopIDs(ctx context.Context) ([]string, error) {
	resp, err := webGetCtx(ctx, appleChartsBase+"/api/v2/us/podcasts/top/50/podcasts.json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var res struct {
		Feed struct {
			Results []struct {
				ID string `json:"id"`
			} `json:"results"`
		} `json:"feed"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&res); err != nil {
		return nil, err
	}
	var ids []string
	for _, r := range res.Feed.Results {
		ids = append(ids, r.ID)
	}
	return ids, nil
}

// itunesGenreIDs: the top shows of a genre (iTunes' chart feed).
func itunesGenreIDs(ctx context.Context, genre string) ([]string, error) {
	resp, err := webGetCtx(ctx, itunesBase+"/us/rss/toppodcasts/limit=30/genre="+url.PathEscape(genre)+"/json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return parseITunesChart(io.LimitReader(resp.Body, 4<<20))
}

func parseITunesChart(r io.Reader) ([]string, error) {
	var res struct {
		Feed struct {
			Entry json.RawMessage `json:"entry"` // a list, or one entry alone
		} `json:"feed"`
	}
	if err := json.NewDecoder(r).Decode(&res); err != nil {
		return nil, err
	}
	type entry struct {
		ID struct {
			Attributes struct {
				ID string `json:"im:id"`
			} `json:"attributes"`
		} `json:"id"`
	}
	var es []entry
	if json.Unmarshal(res.Feed.Entry, &es) != nil {
		var one entry
		if json.Unmarshal(res.Feed.Entry, &one) == nil {
			es = []entry{one}
		}
	}
	var ids []string
	for _, e := range es {
		if e.ID.Attributes.ID != "" {
			ids = append(ids, e.ID.Attributes.ID)
		}
	}
	return ids, nil
}

// itunesLookup turns show ids into shows (with their feeds), in the order asked.
func itunesLookup(ctx context.Context, ids []string) ([]pcShow, error) {
	resp, err := webGetCtx(ctx, itunesBase+"/lookup?entity=podcast&id="+strings.Join(ids, ","))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return parseITunes(io.LimitReader(resp.Body, 8<<20))
}

// pcForYouKeys are For You's chart rows: the genres of the shows followed first (with the
// show that brought them), then Top Shows and the rest of the genres.
func pcForYouKeys() []struct{ key, title string } {
	var out []struct{ key, title string }
	seen := map[string]bool{}
	var shows []pcShow
	pcData.do(func() { shows = append(shows, pcData.Shows...) })
	for _, s := range shows {
		if s.GenreID == "" || seen[s.GenreID] || len(out) == 3 {
			continue
		}
		seen[s.GenreID] = true
		name := s.Genre
		if name == "" {
			name = pcGenreName(s.GenreID)
		}
		out = append(out, struct{ key, title string }{"genre:" + s.GenreID, "Because You Follow " + s.Title + " · " + name})
	}
	out = append(out, struct{ key, title string }{"top", "Top Shows"})
	for _, g := range pcGenres {
		if !seen[g.ID] {
			out = append(out, struct{ key, title string }{"genre:" + g.ID, g.Name})
		}
	}
	return out
}

// pcGenresFilling: followed shows without a genre (followed before genres were kept) get it
// from Apple's search, once, in the background.
var pcGenresFilling atomic.Bool

func pcFillGenres(done func()) {
	if !pcGenresFilling.CompareAndSwap(false, true) {
		return
	}
	var need []pcShow
	pcData.do(func() {
		for _, s := range pcData.Shows {
			if s.GenreID == "" {
				need = append(need, s)
			}
		}
	})
	if len(need) == 0 {
		pcGenresFilling.Store(false)
		return
	}
	go func() {
		defer pcGenresFilling.Store(false)
		got := 0
		for _, s := range need {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			found, err := pcSearch(ctx, s.Title)
			cancel()
			if err != nil {
				return // no internet: tried again next time
			}
			for _, f := range found {
				if f.Feed == s.Feed || strings.EqualFold(f.Title, s.Title) {
					pcData.do(func() {
						for i := range pcData.Shows {
							if pcData.Shows[i].Feed == s.Feed {
								pcData.Shows[i].Genre, pcData.Shows[i].GenreID = f.Genre, f.GenreID
							}
						}
						pcData.saveLocked()
					})
					got++
					break
				}
			}
		}
		if got > 0 {
			done()
		}
	}()
}
