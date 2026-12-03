package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Podcasts in Playbox (2026-12-03, batch 4): shows are found through Apple's free podcast
// directory (the iTunes search API) and read from their own RSS feeds. New episodes are only
// listed (nothing downloads by itself); a downloaded episode is deleted once played. Chapters
// come from the feed (Podcasting 2.0 <podcast:chapters> JSON, or Podlove <psc:chapters>).

type pcShow struct {
	Feed      string  `json:"feed"`
	Title     string  `json:"title"`
	Author    string  `json:"author,omitempty"`
	Art       string  `json:"art,omitempty"`
	Speed     float64 `json:"speed,omitempty"`     // 0 = 1x
	SkipIntro int     `json:"skipIntro,omitempty"` // seconds skipped at the start of each episode
	Genre     string  `json:"genre,omitempty"`     // Apple's main genre (For You uses it)
	GenreID   string  `json:"genreId,omitempty"`
}

type pcEpisode struct {
	GUID     string      `json:"guid"`
	Feed     string      `json:"feed"`
	Show     string      `json:"show"`
	Title    string      `json:"title"`
	URL      string      `json:"url"`
	Type     string      `json:"type,omitempty"` // the enclosure's type: audio/mpeg, video/mp4...
	Bytes    int64       `json:"bytes,omitempty"`
	Date     time.Time   `json:"date"`
	Duration float64     `json:"duration,omitempty"`
	Art      string      `json:"art,omitempty"`
	Summary  string      `json:"summary,omitempty"`
	Chapters string      `json:"chapters,omitempty"` // a Podcasting 2.0 chapters address
	Inline   []ytChapter `json:"inline,omitempty"`   // Podlove chapters, written in the feed
}

func (e pcEpisode) video() bool {
	t := strings.ToLower(e.Type)
	if strings.HasPrefix(t, "video/") {
		return true
	}
	ext := strings.ToLower(filepath.Ext(strings.SplitN(e.URL, "?", 2)[0]))
	return t == "" && (ext == ".mp4" || ext == ".m4v" || ext == ".mov")
}

// key names the episode in what's kept (positions, downloads, the queue).
func (e pcEpisode) key() string {
	h := sha1.Sum([]byte(e.Feed + "\x00" + e.GUID))
	return hex.EncodeToString(h[:8])
}

// --- the directory -----------------------------------------------------------------------------

var itunesBase = "https://itunes.apple.com"

// pcSearch asks Apple's directory for shows.
func pcSearch(ctx context.Context, q string) ([]pcShow, error) {
	u := itunesBase + "/search?media=podcast&entity=podcast&limit=40&term=" + url.QueryEscape(q)
	resp, err := webGetCtx(ctx, u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return parseITunes(io.LimitReader(resp.Body, 8<<20))
}

func parseITunes(r io.Reader) ([]pcShow, error) {
	var res struct {
		Results []struct {
			Name   string   `json:"collectionName"`
			Artist string   `json:"artistName"`
			Feed   string   `json:"feedUrl"`
			Art600 string   `json:"artworkUrl600"`
			Art100 string   `json:"artworkUrl100"`
			Genre  string   `json:"primaryGenreName"`
			IDs    []string `json:"genreIds"`
		} `json:"results"`
	}
	if err := json.NewDecoder(r).Decode(&res); err != nil {
		return nil, err
	}
	var out []pcShow
	for _, x := range res.Results {
		if x.Feed == "" {
			continue // Apple-only shows have no public feed
		}
		art := x.Art600
		if art == "" {
			art = x.Art100
		}
		s := pcShow{Feed: x.Feed, Title: x.Name, Author: x.Artist, Art: art, Genre: x.Genre}
		for _, id := range x.IDs {
			if id != "26" { // 26 = "Podcasts" itself
				s.GenreID = id
				break
			}
		}
		out = append(out, s)
	}
	return out, nil
}

// --- feeds -------------------------------------------------------------------------------------

type rssFeed struct {
	Channel struct {
		Title  string `xml:"title"`
		Author string `xml:"http://www.itunes.com/dtds/podcast-1.0.dtd author"`
		Image  struct {
			Href string `xml:"href,attr"`
		} `xml:"http://www.itunes.com/dtds/podcast-1.0.dtd image"`
		RSSImage struct {
			URL string `xml:"url"`
		} `xml:"image"`
		Items []rssItem `xml:"item"`
	} `xml:"channel"`
}

type rssItem struct {
	Title     string `xml:"title"`
	GUID      string `xml:"guid"`
	PubDate   string `xml:"pubDate"`
	Duration  string `xml:"http://www.itunes.com/dtds/podcast-1.0.dtd duration"`
	Summary   string `xml:"http://www.itunes.com/dtds/podcast-1.0.dtd summary"`
	Desc      string `xml:"description"`
	Enclosure struct {
		URL    string `xml:"url,attr"`
		Type   string `xml:"type,attr"`
		Length string `xml:"length,attr"`
	} `xml:"enclosure"`
	Image struct {
		Href string `xml:"href,attr"`
	} `xml:"http://www.itunes.com/dtds/podcast-1.0.dtd image"`
	Chapters struct {
		URL  string `xml:"url,attr"`
		Type string `xml:"type,attr"`
	} `xml:"https://podcastindex.org/namespace/1.0 chapters"`
	Podlove struct {
		Chapters []struct {
			Start string `xml:"start,attr"`
			Title string `xml:"title,attr"`
		} `xml:"chapter"`
	} `xml:"http://podlove.org/simple-chapters chapters"`
}

var reTags = regexp.MustCompile(`<[^>]*>`)

// plainText turns a feed's HTML description into a paragraph.
func plainText(s string) string {
	s = strings.NewReplacer("<br>", "\n", "<br/>", "\n", "<br />", "\n", "</p>", "\n\n").Replace(s)
	s = reTags.ReplaceAllString(s, "")
	s = strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'", "&nbsp;", " ").Replace(s)
	lines := strings.Split(s, "\n")
	var out []string
	for _, l := range lines {
		l = strings.Join(strings.Fields(l), " ")
		if l != "" || len(out) > 0 && out[len(out)-1] != "" {
			out = append(out, l)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// parseDuration reads "3600", "59:30" or "1:02:03".
func parseDuration(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	var t float64
	for _, p := range strings.Split(s, ":") {
		v, err := strconv.ParseFloat(p, 64)
		if err != nil {
			return 0
		}
		t = t*60 + v
	}
	return t
}

var rssDates = []string{time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST",
	"Mon, 02 Jan 2006 15:04 -0700", "2 Jan 2006 15:04:05 -0700", time.RFC3339}

func parseRSSDate(s string) time.Time {
	s = strings.TrimSpace(s)
	for _, l := range rssDates {
		if t, err := time.Parse(l, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// parseFeed reads a show's feed: its name and its episodes, newest first.
func parseFeed(r io.Reader, feed string) (pcShow, []pcEpisode, error) {
	var f rssFeed
	d := xml.NewDecoder(r)
	d.Strict = false
	d.AutoClose = xml.HTMLAutoClose
	d.Entity = xml.HTMLEntity
	d.CharsetReader = func(charset string, in io.Reader) (io.Reader, error) { return in, nil }
	if err := d.Decode(&f); err != nil {
		return pcShow{}, nil, fmt.Errorf("this feed can't be read: %v", err)
	}
	ch := f.Channel
	show := pcShow{Feed: feed, Title: strings.TrimSpace(ch.Title), Author: strings.TrimSpace(ch.Author), Art: ch.Image.Href}
	if show.Art == "" {
		show.Art = ch.RSSImage.URL
	}
	var eps []pcEpisode
	for _, it := range ch.Items {
		if it.Enclosure.URL == "" {
			continue
		}
		e := pcEpisode{GUID: strings.TrimSpace(it.GUID), Feed: feed, Show: show.Title, Title: strings.TrimSpace(it.Title),
			URL: strings.TrimSpace(it.Enclosure.URL), Type: it.Enclosure.Type, Date: parseRSSDate(it.PubDate),
			Duration: parseDuration(it.Duration), Art: it.Image.Href, Chapters: it.Chapters.URL}
		e.Bytes, _ = strconv.ParseInt(it.Enclosure.Length, 10, 64)
		if e.GUID == "" {
			e.GUID = e.URL
		}
		if e.Art == "" {
			e.Art = show.Art
		}
		sum := it.Summary
		if len(it.Desc) > len(sum) {
			sum = it.Desc
		}
		e.Summary = plainText(sum)
		if len([]rune(e.Summary)) > 1500 {
			e.Summary = string([]rune(e.Summary)[:1500]) + "…"
		}
		for _, c := range it.Podlove.Chapters {
			e.Inline = append(e.Inline, ytChapter{Start: parseDuration(c.Start), Title: c.Title})
		}
		eps = append(eps, e)
	}
	if show.Title == "" {
		return show, nil, errors.New("this address isn't a podcast feed")
	}
	sort.SliceStable(eps, func(i, j int) bool { return eps[i].Date.After(eps[j].Date) })
	return show, eps, nil
}

// pcChapters reads a Podcasting 2.0 chapters file.
func pcChapters(ctx context.Context, u string) ([]ytChapter, error) {
	resp, err := webGetCtx(ctx, u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var f struct {
		Chapters []struct {
			Start float64 `json:"startTime"`
			End   float64 `json:"endTime"`
			Title string  `json:"title"`
			TOC   *bool   `json:"toc"`
		} `json:"chapters"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&f); err != nil {
		return nil, err
	}
	var out []ytChapter
	for _, c := range f.Chapters {
		if c.TOC != nil && !*c.TOC {
			continue
		}
		out = append(out, ytChapter{Start: c.Start, End: c.End, Title: c.Title})
	}
	return out, nil
}

// --- what's kept -------------------------------------------------------------------------------

// pcPlace is where an episode stopped.
type pcPlace struct {
	Pos    float64 `json:"pos"`
	Dur    float64 `json:"dur,omitempty"`
	Played bool    `json:"played,omitempty"`
	At     int64   `json:"at,omitempty"`
}

type pcStore struct {
	mu     sync.Mutex
	writer laterWrite
	loaded bool
	Shows  []pcShow             `json:"shows"`
	Places map[string]pcPlace   `json:"places,omitempty"` // by pcEpisode.key
	Files  map[string]pcFile    `json:"files,omitempty"`  // downloaded episodes, by key
	Feeds  map[string]pcFeedRec `json:"feeds,omitempty"`  // the last read of each followed feed
	Charts map[string]pcChart   `json:"charts,omitempty"` // For You's rows, by key (podcast_charts.go)
}

type pcFile struct {
	Path    string    `json:"path"`
	Episode pcEpisode `json:"episode"`
}

type pcFeedRec struct {
	Show     pcShow      `json:"show"`
	Episodes []pcEpisode `json:"episodes"`
	At       time.Time   `json:"at"`
}

var pcData = &pcStore{}

func (s *pcStore) path() string { return filepath.Join(playboxDir, "podcasts.json") }

func (s *pcStore) do(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.loaded {
		s.loaded = true
		if b, err := os.ReadFile(s.path()); err == nil {
			json.Unmarshal(b, s)
		}
		if s.Places == nil {
			s.Places = map[string]pcPlace{}
		}
		if s.Files == nil {
			s.Files = map[string]pcFile{}
		}
		if s.Feeds == nil {
			s.Feeds = map[string]pcFeedRec{}
		}
	}
	f()
}

func (s *pcStore) saveLocked() {
	b, _ := json.Marshal(s)
	s.writer.write(s.path(), b)
}

func (s *pcStore) show(feed string) (pcShow, bool) {
	var sh pcShow
	ok := false
	s.do(func() {
		for _, x := range s.Shows {
			if x.Feed == feed {
				sh, ok = x, true
			}
		}
	})
	return sh, ok
}

func (s *pcStore) toggleFollow(sh pcShow) bool {
	on := false
	s.do(func() {
		for i, x := range s.Shows {
			if x.Feed == sh.Feed {
				s.Shows = append(s.Shows[:i], s.Shows[i+1:]...)
				delete(s.Feeds, sh.Feed)
				s.saveLocked()
				return
			}
		}
		s.Shows = append(s.Shows, sh)
		on = true
		s.saveLocked()
	})
	return on
}

// setShow changes a followed show's own settings (speed, intro).
func (s *pcStore) setShow(feed string, f func(*pcShow)) {
	s.do(func() {
		for i := range s.Shows {
			if s.Shows[i].Feed == feed {
				f(&s.Shows[i])
				s.saveLocked()
			}
		}
	})
}

func (s *pcStore) place(key string) pcPlace {
	var p pcPlace
	s.do(func() { p = s.Places[key] })
	return p
}

// setPlace keeps where an episode is; played once within the last 30 s (or 98%).
func (s *pcStore) setPlace(key string, pos, dur float64) (finished bool) {
	s.do(func() {
		p := s.Places[key]
		p.Pos, p.At = pos, time.Now().Unix()
		if dur > 0 {
			p.Dur = dur
		}
		if p.Dur > 0 && (pos >= p.Dur-30 || pos/p.Dur > 0.98) {
			p.Played, p.Pos = true, 0
		}
		finished = p.Played
		s.Places[key] = p
		if len(s.Places) > 3000 { // forget the oldest
			type kv struct {
				k  string
				at int64
			}
			var all []kv
			for k, v := range s.Places {
				all = append(all, kv{k, v.At})
			}
			sort.Slice(all, func(i, j int) bool { return all[i].at < all[j].at })
			for _, x := range all[:len(all)-2500] {
				delete(s.Places, x.k)
			}
		}
		s.saveLocked()
	})
	return
}

func (s *pcStore) markPlayed(key string, played bool) {
	s.do(func() {
		p := s.Places[key]
		p.Played, p.Pos, p.At = played, 0, time.Now().Unix()
		s.Places[key] = p
		s.saveLocked()
	})
}

func (s *pcStore) file(key string) (string, bool) {
	var p string
	s.do(func() { p = s.Files[key].Path })
	if p == "" {
		return "", false
	}
	if _, err := os.Stat(p); err != nil {
		return "", false
	}
	return p, true
}

// dropFile deletes a downloaded episode (played: the user's choice).
func (s *pcStore) dropFile(key string) {
	s.do(func() {
		if f, ok := s.Files[key]; ok {
			os.Remove(f.Path)
			delete(s.Files, key)
			s.saveLocked()
		}
	})
}

func pcDownloadsDir() string { return filepath.Join(filepath.Dir(moviesDir), "Podcasts") }

// newEpisodes: the newest episodes of every followed show, from the last feed reads.
func (s *pcStore) newEpisodes(n int) []pcEpisode {
	var all []pcEpisode
	s.do(func() {
		for _, sh := range s.Shows {
			r := s.Feeds[sh.Feed]
			for i, e := range r.Episodes {
				if i >= 10 {
					break
				}
				if !s.Places[e.key()].Played {
					all = append(all, e)
				}
			}
		}
	})
	sort.SliceStable(all, func(i, j int) bool { return all[i].Date.After(all[j].Date) })
	return all[:min(len(all), n)]
}

var (
	pcFeedMu   sync.Mutex
	pcFeedMem  = map[string]pcFeedRec{} // feeds read this session (shows not followed too)
	pcFeedBusy = map[string]bool{}
)

// pcFeed is a show's last read (from memory or what's kept), and whether it's older than maxAge.
func pcFeed(feed string, maxAge time.Duration) (pcFeedRec, bool, bool) {
	pcFeedMu.Lock()
	r, ok := pcFeedMem[feed]
	pcFeedMu.Unlock()
	if !ok {
		pcData.do(func() { r, ok = pcData.Feeds[feed] })
	}
	return r, ok, !ok || time.Since(r.At) > maxAge
}

// pcFetchFeed reads a feed again; followed shows keep it for the next start.
func pcFetchFeed(ctx context.Context, feed string) (pcFeedRec, error) {
	pcFeedMu.Lock()
	if pcFeedBusy[feed] {
		pcFeedMu.Unlock()
		return pcFeedRec{}, errors.New("busy")
	}
	pcFeedBusy[feed] = true
	pcFeedMu.Unlock()
	defer func() {
		pcFeedMu.Lock()
		delete(pcFeedBusy, feed)
		pcFeedMu.Unlock()
	}()
	resp, err := webGetCtx(ctx, feed)
	if err != nil {
		return pcFeedRec{}, err
	}
	defer resp.Body.Close()
	sh, eps, err := parseFeed(io.LimitReader(resp.Body, 30<<20), feed)
	if err != nil {
		return pcFeedRec{}, err
	}
	if len(eps) > 300 {
		eps = eps[:300]
	}
	r := pcFeedRec{Show: sh, Episodes: eps, At: time.Now()}
	pcFeedMu.Lock()
	pcFeedMem[feed] = r
	pcFeedMu.Unlock()
	pcData.do(func() {
		for i, x := range pcData.Shows {
			if x.Feed == feed {
				keep := r
				keep.Episodes = eps[:min(len(eps), 60)]
				pcData.Feeds[feed] = keep
				if sh.Art != "" {
					pcData.Shows[i].Art = sh.Art
				}
				pcData.saveLocked()
			}
		}
	})
	return r, nil
}
