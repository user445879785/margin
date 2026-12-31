package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Playbox's library (LibraryStore.swift): films and series saved from their pages, what was
// watched lately with where it stopped (Continue Watching), and the films downloaded to the
// tablet. Kept in /data/condor/playbox/library.json.

type pbEntry struct {
	ID       string    `json:"id"`
	Type     string    `json:"type"`
	Name     string    `json:"name"`
	Poster   string    `json:"poster,omitempty"`
	Progress float64   `json:"progress"`
	Updated  time.Time `json:"updatedAt"`
	Position float64   `json:"position,omitempty"` // seconds
	Duration float64   `json:"duration,omitempty"`
	Episode  string    `json:"episode,omitempty"` // the episode's id, for a series
	EpLabel  string    `json:"episodeLabel,omitempty"`
	Backdrop string    `json:"background,omitempty"`
	Origin   string    `json:"origin,omitempty"` // the add-on that knows it, when it's not a film or series everybody knows
	Next     bool      `json:"next,omitempty"`   // seen to the end: its next episode is up
}

func (e pbEntry) item() metaItem {
	return metaItem{ID: e.ID, Type: e.Type, Name: e.Name, Poster: e.Poster, Background: e.Backdrop, Origin: e.Origin}
}

func newEntry(it metaItem) pbEntry {
	return pbEntry{ID: it.ID, Type: it.Type, Name: it.Name, Poster: it.Poster, Backdrop: it.Background, Origin: it.Origin, Updated: time.Now()}
}

// pbDownload is a film saved on the tablet, playable without the internet.
type pbDownload struct {
	Path   string    `json:"path"`
	Name   string    `json:"name"`
	ID     string    `json:"id,omitempty"` // the film's id, when it came from a page
	Type   string    `json:"type,omitempty"`
	Poster string    `json:"poster,omitempty"`
	Added  time.Time `json:"added"`

	Episode string `json:"episode,omitempty"` // a series' episode, by its id
}

type pbLibrary struct {
	mu        sync.Mutex
	loaded    bool
	Saved     []pbEntry    `json:"saved"`
	Recent    []pbEntry    `json:"recent"`
	Downloads []pbDownload `json:"downloads"`

	Watched  map[string]bool       `json:"watched,omitempty"`  // films and episodes seen to the end, or marked so
	Episodes map[string][3]float64 `json:"episodes,omitempty"` // episode: seconds seen, when, how long it is
	Last     map[string][2]string  `json:"last,omitempty"`     // show: the last episode played, "1" once seen to the end
}

var pbLib = &pbLibrary{}

// moviesDir is where downloads go: the tablet's own storage, next to Books.
var moviesDir = "/data/media/0/Movies"

func (l *pbLibrary) path() string { return filepath.Join(playboxDir, "library.json") }

func (l *pbLibrary) load() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.loaded {
		return
	}
	l.loaded = true
	if b, err := os.ReadFile(l.path()); err == nil {
		json.Unmarshal(b, l)
	}
}

// save writes the library. Caller holds l.mu.
func (l *pbLibrary) save() {
	b, _ := json.MarshalIndent(l, "", "  ")
	os.MkdirAll(playboxDir, 0o755)
	if os.WriteFile(l.path()+".new", b, 0o644) == nil {
		os.Rename(l.path()+".new", l.path())
	}
}

func (l *pbLibrary) contains(id string) bool {
	l.load()
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, e := range l.Saved {
		if e.ID == id {
			return true
		}
	}
	return false
}

// toggle saves the item to the library, or takes it out.
func (l *pbLibrary) toggle(it metaItem) bool {
	l.load()
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, e := range l.Saved {
		if e.ID == it.ID {
			l.Saved = append(l.Saved[:i], l.Saved[i+1:]...)
			l.save()
			return false
		}
	}
	l.Saved = append([]pbEntry{newEntry(it)}, l.Saved...)
	l.save()
	return true
}

func (l *pbLibrary) removeSaved(id string) {
	l.load()
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, e := range l.Saved {
		if e.ID == id {
			l.Saved = append(l.Saved[:i], l.Saved[i+1:]...)
			break
		}
	}
	l.save()
}

// resume is where the item (or that episode) stopped, in seconds (0 = the start).
func (l *pbLibrary) resume(id, episode string) float64 {
	l.load()
	l.mu.Lock()
	defer l.mu.Unlock()
	if e, ok := l.Episodes[episode]; ok && episode != "" {
		return e[0]
	}
	for _, e := range l.Recent {
		if e.ID == id && (episode == "" || e.Episode == episode) {
			return e.Position
		}
	}
	return 0
}

func (l *pbLibrary) recentEntry(id string) (pbEntry, bool) {
	l.load()
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, e := range l.Recent {
		if e.ID == id {
			return e, true
		}
	}
	return pbEntry{}, false
}

// played records where playback is: Continue Watching shows it until 95% is seen.
func (l *pbLibrary) played(it metaItem, episode, epLabel string, pos, dur float64) {
	l.record(it, episode, epLabel, pos, dur, false)
}

// record is played; hasNext keeps a show seen to the end in the row, for its next episode.
func (l *pbLibrary) record(it metaItem, episode, epLabel string, pos, dur float64, hasNext bool) {
	if it.ID == "" || pos < 0 || dur <= 0 {
		return
	}
	l.load()
	l.mu.Lock()
	defer l.mu.Unlock()
	frac := min(max(pos/dur, 0), 1)
	ended := frac >= 0.95
	if ended {
		key := episode
		if key == "" {
			key = it.ID
		}
		l.markLocked(key, true)
	}
	if episode != "" {
		l.lastLocked(it.ID, episode, ended)
		if ended {
			delete(l.Episodes, episode)
		} else {
			if l.Episodes == nil {
				l.Episodes = map[string][3]float64{}
			}
			l.Episodes[episode] = [3]float64{pos, float64(time.Now().Unix()), dur}
			l.trimEpisodesLocked()
		}
	}
	kept := l.Recent[:0]
	for _, e := range l.Recent {
		if e.ID != it.ID {
			kept = append(kept, e)
		}
	}
	l.Recent = kept
	e := newEntry(it)
	switch {
	case !ended:
		e.Progress, e.Position, e.Duration, e.Episode, e.EpLabel = frac, pos, dur, episode, epLabel
		l.Recent = append([]pbEntry{e}, l.Recent...)
	case hasNext:
		e.Next = true
		l.Recent = append([]pbEntry{e}, l.Recent...)
	}
	if len(l.Recent) > recentKept {
		l.Recent = l.Recent[:recentKept]
	}
	l.save()
}

func (l *pbLibrary) markLocked(id string, on bool) {
	if !on {
		delete(l.Watched, id)
		return
	}
	if l.Watched == nil {
		l.Watched = map[string]bool{}
	}
	l.Watched[id] = true
}

func (l *pbLibrary) lastLocked(show, episode string, ended bool) {
	if l.Last == nil {
		l.Last = map[string][2]string{}
	}
	l.Last[show] = [2]string{episode, map[bool]string{true: "1", false: "0"}[ended]}
}

// trimEpisodesLocked: places are only kept for resuming, the least recently played go first.
func (l *pbLibrary) trimEpisodesLocked() {
	if len(l.Episodes) <= 500 {
		return
	}
	ids := make([]string, 0, len(l.Episodes))
	for id := range l.Episodes {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return l.Episodes[ids[i]][1] > l.Episodes[ids[j]][1] })
	for _, id := range ids[400:] {
		delete(l.Episodes, id)
	}
}

// lastEpisode is the episode of a show to go on with, and whether it was seen to the end.
func (l *pbLibrary) lastEpisode(show string, ids []string) (id string, finished bool) {
	l.load()
	l.mu.Lock()
	defer l.mu.Unlock()
	if last, ok := l.Last[show]; ok && containsStr(ids, last[0]) {
		return last[0], last[1] == "1"
	}
	// Watched before this was kept: the latest place.
	for _, e := range l.Recent {
		if e.ID == show && containsStr(ids, e.Episode) {
			return e.Episode, false
		}
	}
	at := 0.0
	for _, x := range ids {
		if e, ok := l.Episodes[x]; ok && e[1] > at {
			id, at = x, e[1]
		}
	}
	return id, false
}

// epState is what an episode's card shows of it: seen, and how far (0 = not begun).
type epState struct {
	watched  bool
	progress float64
}

func (l *pbLibrary) epStates(ids []string) map[string]epState {
	l.load()
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make(map[string]epState, len(ids))
	for _, id := range ids {
		s := epState{watched: l.Watched[id]}
		if e, ok := l.Episodes[id]; ok && e[2] > 0 && e[0] > 1 {
			s.progress = min(e[0]/e[2], 1)
		}
		out[id] = s
	}
	return out
}

func (l *pbLibrary) isWatched(id string) bool {
	l.load()
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.Watched[id]
}

// setWatched marks episodes seen or not. The show then goes on after the last one marked.
func (l *pbLibrary) setWatched(on bool, ids []string, show string) {
	l.load()
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, id := range ids {
		l.markLocked(id, on)
		delete(l.Episodes, id)
	}
	if len(ids) > 0 {
		if last := ids[len(ids)-1]; on || l.Last[show][0] == last {
			l.lastLocked(show, last, on)
		}
	}
	l.save()
}

func (l *pbLibrary) removeRecent(id string) {
	l.load()
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, e := range l.Recent {
		if e.ID == id {
			l.Recent = append(l.Recent[:i], l.Recent[i+1:]...)
			break
		}
	}
	l.save()
}

// clearHistory forgets what was watched and how far. Saved titles and downloads stay.
func (l *pbLibrary) clearHistory() {
	l.load()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Recent, l.Watched, l.Episodes, l.Last = nil, nil, nil, nil
	l.save()
}

// recentKept: how many places are remembered (Continue Watching shows the last 20: with only
// those kept, twenty videos later an older one started from the beginning).
const recentKept = 200

func (l *pbLibrary) lists() (saved, recent []pbEntry, downloads []pbDownload) {
	l.load()
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]pbEntry(nil), l.Saved...), append([]pbEntry(nil), l.Recent[:min(len(l.Recent), 20)]...), append([]pbDownload(nil), l.Downloads...)
}

func (l *pbLibrary) addDownload(d pbDownload) {
	l.load()
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, x := range l.Downloads {
		if x.Path == d.Path {
			return
		}
	}
	l.Downloads = append([]pbDownload{d}, l.Downloads...)
	l.save()
}

// downloads lists the films on the tablet: the ones Playbox saved, and any other video in
// Movies (copied there by hand). Missing files drop out.
func (l *pbLibrary) downloads() []pbDownload {
	l.load()
	l.mu.Lock()
	known := map[string]bool{}
	var out []pbDownload
	for _, d := range l.Downloads {
		if _, err := os.Stat(d.Path); err == nil {
			out = append(out, d)
			known[d.Path] = true
		}
	}
	changed := len(out) != len(l.Downloads)
	l.Downloads = out
	if changed {
		l.save()
	}
	l.mu.Unlock()
	entries, _ := os.ReadDir(moviesDir)
	var extra []pbDownload
	for _, e := range entries {
		p := filepath.Join(moviesDir, e.Name())
		if e.IsDir() || known[p] || !isVideoName(e.Name()) || strings.HasSuffix(e.Name(), ".part") {
			continue
		}
		info, _ := e.Info()
		var mt time.Time
		if info != nil {
			mt = info.ModTime()
		}
		extra = append(extra, pbDownload{Path: p, Name: strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())), Added: mt})
	}
	sort.Slice(extra, func(i, j int) bool { return extra[i].Added.After(extra[j].Added) })
	return append(append([]pbDownload(nil), out...), extra...)
}

func (l *pbLibrary) removeDownload(path string) {
	l.load()
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, d := range l.Downloads {
		if d.Path == path {
			l.Downloads = append(l.Downloads[:i], l.Downloads[i+1:]...)
			break
		}
	}
	l.save()
	os.Remove(path)
}

var videoExts = map[string]bool{".mp4": true, ".m4v": true, ".mov": true, ".mkv": true, ".avi": true,
	".webm": true, ".ts": true, ".m2ts": true, ".wmv": true, ".flv": true, ".mpg": true, ".mpeg": true, ".3gp": true, ".ogv": true}

func isVideoName(name string) bool { return videoExts[strings.ToLower(filepath.Ext(name))] }

// safeFileName makes a title into a file name (Playbox's sanitizer).
func safeFileName(s string) string {
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:?%*|"<>`, r) || r < ' ' {
			return '-'
		}
		return r
	}, strings.TrimSpace(s))
	if r := []rune(s); len(r) > 120 {
		s = string(r[:120])
	}
	if s == "" {
		return "Video"
	}
	return s
}

// freeFilmName is dir/base.ext, or dir/base (2).ext and so on if that's taken.
func freeFilmName(dir, base, ext string) string {
	p := filepath.Join(dir, base+ext)
	for i := 2; ; i++ {
		if _, err := os.Stat(p); err != nil {
			return p
		}
		p = filepath.Join(dir, base+" ("+strconv.Itoa(i)+")"+ext)
	}
}
