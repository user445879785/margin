package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Pinterest (the Browser's second tab): what's read from Pinterest, and the lists kept here.
//
// Pinterest answers its own web page's questions (/resource/<name>/get/) without an account for
// boards: a search for boards, a member's public boards, a board's pins. It gives nobody signed
// out a search for pins (the answer is empty), so a search here shows the boards that match and
// the pins of the best of them, taken in turn. Nothing signs in, and nothing is written to
// Pinterest: lists live on the tablet (/data/condor/pins/lists.json) with their pictures.

var (
	pinBase = "https://www.pinterest.com"
	pinDir  = marginHome + "/pins"
)

const (
	pinPicsMax  = 300 << 20 // pictures kept on the tablet beside those of the lists
	pinBoardMax = 200       // pins taken from a board made into a list
)

type pin struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	Desc  string `json:"desc,omitempty"`
	By    string `json:"by,omitempty"`
	Link  string `json:"link,omitempty"`
	Site  string `json:"site,omitempty"`
	W     int    `json:"w"`
	H     int    `json:"h"`
	Thumb string `json:"thumb"` // 474 pixels wide
	Big   string `json:"big"`   // 736
	Color string `json:"color,omitempty"`

	Board *pinBoard `json:"board,omitempty"`
}

// key names the picture: the same one is pinned over and over under other numbers.
func (p pin) key() string { return p.Big }

type pinBoard struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Path   string   `json:"path"` // /member/board/
	Owner  string   `json:"owner,omitempty"`
	Count  int      `json:"count,omitempty"`
	Covers []string `json:"covers,omitempty"`
}

// --- asking Pinterest ----------------------------------------------------------------------------

type pinPic struct {
	URL    string `json:"url"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type pinRawBoard struct {
	Type   string `json:"type"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	URL    string `json:"url"`
	Count  int    `json:"pin_count"`
	Cover  string `json:"image_cover_hd_url"`
	Images map[string]json.RawMessage
	Owner  struct {
		Name string `json:"full_name"`
	} `json:"owner"`
}

func (r pinRawBoard) board() pinBoard {
	b := pinBoard{ID: r.ID, Name: strings.TrimSpace(plainHTML(r.Name)), Path: r.URL, Owner: strings.TrimSpace(plainHTML(r.Owner.Name)), Count: r.Count}
	if !strings.ContainsFunc(b.Owner, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
		b.Owner = "" // hearts and dots alone: nothing the font can show
	}
	if r.Cover != "" {
		b.Covers = append(b.Covers, r.Cover)
	}
	var pics []pinPic
	json.Unmarshal(r.Images["236x"], &pics)
	for _, p := range pics {
		if p.URL != "" && len(b.Covers) < 3 {
			b.Covers = append(b.Covers, p.URL)
		}
	}
	return b
}

type pinRaw struct {
	Type   string            `json:"type"`
	ID     string            `json:"id"`
	Title  string            `json:"title"`
	Grid   string            `json:"grid_title"`
	Desc   string            `json:"description"`
	Link   string            `json:"link"`
	Domain string            `json:"domain"`
	Color  string            `json:"dominant_color"`
	Images map[string]pinPic `json:"images"`
	Pinner struct {
		Name string `json:"full_name"`
	} `json:"pinner"`
	Board pinRawBoard `json:"board"`
}

func (r pinRaw) pin() (pin, bool) {
	big, thumb := r.Images["736x"], r.Images["474x"]
	if big.URL == "" {
		big = r.Images["orig"]
	}
	if thumb.URL == "" {
		thumb = big
	}
	if r.ID == "" || big.URL == "" || big.Width <= 0 || big.Height <= 0 {
		return pin{}, false
	}
	clean := func(s string) string { return strings.TrimSpace(plainHTML(s)) }
	p := pin{ID: r.ID, Title: clean(r.Title), Desc: clean(r.Desc), By: clean(r.Pinner.Name), W: big.Width, H: big.Height,
		Thumb: thumb.URL, Big: big.URL, Color: r.Color}
	if p.Title == "" {
		p.Title = clean(r.Grid)
	}
	if u, err := url.Parse(r.Link); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		p.Link, p.Site = r.Link, strings.TrimPrefix(u.Host, "www.")
	}
	if r.Board.ID != "" {
		b := r.Board.board()
		p.Board = &b
	}
	return p, true
}

var errPinNone = errors.New("Pinterest has no such page")

// pinAsk asks Pinterest one question; mark is where its next page starts ("" = no more).
func pinAsk(ctx context.Context, resource string, opt map[string]any, out any) (mark string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	data, _ := json.Marshal(map[string]any{"options": opt, "context": map[string]any{}})
	req, err := http.NewRequestWithContext(ctx, "GET", pinBase+"/resource/"+resource+"/get/?data="+url.QueryEscape(string(data)), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", brUA)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("X-Pinterest-PWS-Handler", "www/index.js")
	resp, err := webClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", errPinNone
	}
	if resp.StatusCode != http.StatusOK {
		return "", &httpStatusError{"pinterest", resp.Status}
	}
	var ans struct {
		R struct {
			Data     json.RawMessage `json:"data"`
			Bookmark string          `json:"bookmark"`
		} `json:"resource_response"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&ans); err != nil {
		return "", fmt.Errorf("Pinterest's answer can't be read: %w", err)
	}
	raw := ans.R.Data
	var in struct { // a search puts its list one level down
		Results json.RawMessage `json:"results"`
	}
	if json.Unmarshal(raw, &in) == nil && len(in.Results) > 0 {
		raw = in.Results
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return "", fmt.Errorf("Pinterest's answer has changed: %w", err)
	}
	if mark = ans.R.Bookmark; mark == "-end-" {
		mark = ""
	}
	return mark, nil
}

func pinBoardsOf(raw []pinRawBoard) []pinBoard {
	var out []pinBoard
	for _, r := range raw {
		if r.Type == "board" && r.ID != "" && r.Name != "" {
			out = append(out, r.board())
		}
	}
	return out
}

func pinSearchBoards(ctx context.Context, q string) ([]pinBoard, error) {
	var raw []pinRawBoard
	_, err := pinAsk(ctx, "BaseSearchResource", map[string]any{"query": q, "scope": "boards"}, &raw)
	return pinBoardsOf(raw), err
}

// pinBoardPins is a page of a board's pins.
func pinBoardPins(ctx context.Context, b pinBoard, mark string) ([]pin, string, error) {
	opt := map[string]any{"board_id": b.ID, "page_size": 25}
	if mark != "" {
		opt["bookmarks"] = []string{mark}
	}
	var raw []pinRaw
	next, err := pinAsk(ctx, "BoardFeedResource", opt, &raw)
	var out []pin
	for _, r := range raw {
		if r.Type != "pin" {
			continue
		}
		if p, ok := r.pin(); ok {
			bb := b
			p.Board = &bb
			out = append(out, p)
		}
	}
	return out, next, err
}

// pinMemberBoards are a member's public boards.
func pinMemberBoards(ctx context.Context, name string) ([]pinBoard, error) {
	var out []pinBoard
	mark := ""
	for range 6 { // 150 boards
		opt := map[string]any{"username": name, "page_size": 25, "privacy_filter": "all", "field_set_key": "profile_grid_item"}
		if mark != "" {
			opt["bookmarks"] = []string{mark}
		}
		var raw []pinRawBoard
		next, err := pinAsk(ctx, "BoardsResource", opt, &raw)
		if err != nil {
			return out, err
		}
		out = append(out, pinBoardsOf(raw)...)
		if mark = next; mark == "" {
			break
		}
	}
	return out, nil
}

var rePinName = regexp.MustCompile(`^[A-Za-z0-9_.-]{2,40}$`)

// pinMember is a member's name out of what was typed: the name, @name, or the profile's address.
func pinMember(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(strings.ToLower(s), "pinterest."); i >= 0 {
		_, s, _ = strings.Cut(s[i:], "/")
	}
	s, _, _ = strings.Cut(strings.TrimLeft(s, "@"), "/")
	s, _, _ = strings.Cut(s, "?")
	if !rePinName.MatchString(s) {
		return ""
	}
	return s
}

// --- pins that come page by page -------------------------------------------------------------------

type pinFeed struct {
	pins           []pin
	boards         []pinBoard // a search's boards
	loading, ended bool
	err            string
	from           int // the first one shown: a long feed shows a part at a time
	next           func(ctx context.Context) (got []pin, ended bool, err error)
	found          func() []pinBoard
	ctx            context.Context
	stop           context.CancelFunc
}

func newPinFeed() *pinFeed {
	f := &pinFeed{}
	f.ctx, f.stop = context.WithCancel(context.Background())
	return f
}

func pinBoardFeed(b pinBoard) *pinFeed {
	f, mark := newPinFeed(), ""
	f.next = func(ctx context.Context) ([]pin, bool, error) {
		got, next, err := pinBoardPins(ctx, b, mark)
		if err != nil {
			return nil, false, err
		}
		mark = next
		return got, mark == "", nil
	}
	return f
}

// pinSearchFeed finds the boards for q, then gives their pins: three boards at a time, a pin of
// each in turn, on to the next three, and round again.
func pinSearchFeed(q string) *pinFeed {
	type source struct {
		b     pinBoard
		mark  string
		ended bool
	}
	const together, most = 3, 12
	f := newPinFeed()
	var srcs []*source
	var mu sync.Mutex
	var boards []pinBoard
	at := 0
	f.found = func() []pinBoard {
		mu.Lock()
		defer mu.Unlock()
		return boards
	}
	f.next = func(ctx context.Context) ([]pin, bool, error) {
		if srcs == nil {
			got, err := pinSearchBoards(ctx, q)
			if err != nil {
				return nil, false, err
			}
			mu.Lock()
			boards = got
			mu.Unlock()
			for _, b := range got {
				if b.Count >= 8 && len(srcs) < most {
					srcs = append(srcs, &source{b: b})
				}
			}
			if len(srcs) == 0 {
				return nil, true, nil
			}
		}
		var turn []*source
		for i := 0; i < len(srcs) && len(turn) < together; i++ {
			if s := srcs[(at+i)%len(srcs)]; !s.ended {
				turn = append(turn, s)
			}
		}
		at = (at + together) % len(srcs)
		got, errs := make([][]pin, len(turn)), make([]error, len(turn))
		var wg sync.WaitGroup
		for i, s := range turn {
			wg.Add(1)
			go func() {
				defer wg.Done()
				var next string
				if got[i], next, errs[i] = pinBoardPins(ctx, s.b, s.mark); errs[i] == nil {
					s.mark, s.ended = next, next == ""
				} else if errors.Is(errs[i], errPinNone) {
					s.ended = true
				}
			}()
		}
		wg.Wait()
		var out []pin
		for k := 0; ; k++ {
			any := false
			for _, g := range got {
				if k < len(g) {
					out, any = append(out, g[k]), true
				}
			}
			if !any {
				break
			}
		}
		if len(out) == 0 && len(turn) > 0 {
			if err := errors.Join(errs...); err != nil && !errors.Is(err, errPinNone) {
				return nil, false, errs[0]
			}
		}
		ended := true
		for _, s := range srcs {
			ended = ended && s.ended
		}
		return out, ended, nil
	}
	return f
}

// --- the lists kept on the tablet --------------------------------------------------------------------

type pinList struct {
	ID      string      `json:"id"`
	Name    string      `json:"name"`
	Pins    []pin       `json:"pins"`
	Collage *pinCollage `json:"collage,omitempty"`
}

func (l *pinList) find(key string) int {
	for i, p := range l.Pins {
		if p.key() == key {
			return i
		}
	}
	return -1
}

func (l *pinList) remove(key string) {
	if i := l.find(key); i >= 0 {
		l.Pins = append(l.Pins[:i:i], l.Pins[i+1:]...)
	}
}

// pinShelf is everything kept: the lists in their order, the member's name. Read and changed under
// drawMu.
type pinShelf struct {
	Lists []*pinList `json:"lists"`
	User  string     `json:"user,omitempty"`
	Last  string     `json:"last,omitempty"` // the list saved to last
	Topic int        `json:"topic,omitempty"`
}

func pinShelfPath() string { return filepath.Join(pinDir, "lists.json") }

func loadPinShelf() *pinShelf {
	s := &pinShelf{}
	path := pinShelfPath()
	b, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	if err := json.Unmarshal(b, s); err != nil { // never written over: the lists may be saved by hand
		log.Printf("pins: %s can't be read: %v; kept as lists.json.bad", path, err)
		os.Rename(path, path+".bad")
		return &pinShelf{}
	}
	return s
}

func (s *pinShelf) save() error {
	b, err := json.MarshalIndent(s, "", " ")
	if err != nil {
		return err
	}
	os.MkdirAll(pinDir, 0o755)
	path := pinShelfPath()
	if err := os.WriteFile(path+".new", b, 0o644); err != nil {
		log.Printf("pins: %v", err)
		return err
	}
	return os.Rename(path+".new", path)
}

func (s *pinShelf) list(id string) *pinList {
	for _, l := range s.Lists {
		if l.ID == id {
			return l
		}
	}
	return nil
}

// add makes a list called name (numbered when there's one already).
func (s *pinShelf) add(name string) *pinList {
	base := strings.TrimSpace(name)
	if base == "" {
		base = "New List"
	}
	name = base
	for n := 2; s.named(name); n++ {
		name = fmt.Sprintf("%s %d", base, n)
	}
	l := &pinList{ID: fmt.Sprintf("%x", time.Now().UnixNano()), Name: name}
	s.Lists = append([]*pinList{l}, s.Lists...)
	return l
}

func (s *pinShelf) named(name string) bool {
	for _, l := range s.Lists {
		if strings.EqualFold(l.Name, name) {
			return true
		}
	}
	return false
}

func (s *pinShelf) drop(id string) {
	var kept []*pinList
	for _, l := range s.Lists {
		if l.ID != id {
			kept = append(kept, l)
		}
	}
	s.Lists = kept
}

// --- pictures ------------------------------------------------------------------------------------------

func pinPicsDir() string { return filepath.Join(pinDir, "pics") }

// pinCovers are the pins' pictures: apart from the books' covers, so looking through hundreds
// of pins pushes none of those out. Kept on the tablet as they came, not scaled too: a scaled
// one takes fifteen times the room.
var pinCovers = newPinCovers()

func newPinCovers() *coverCache {
	cc := newCoverCache()
	cc.dir, cc.noScaled, cc.max = pinPicsDir, true, 44<<20
	return cc
}

var pinKeepSem = make(chan struct{}, 3)

// pinPicture is a picture's file, fetched if it isn't on the tablet.
func pinPicture(ctx context.Context, u string) ([]byte, error) {
	file := filepath.Join(pinPicsDir(), hash(u))
	if b, err := os.ReadFile(file); err == nil && len(b) > 0 {
		return b, nil
	}
	select {
	case pinKeepSem <- struct{}{}:
		defer func() { <-pinKeepSem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	resp, err := webGetCtx(ctx, u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, coverMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > coverMaxBytes {
		return nil, errors.New("the picture is too big")
	}
	os.MkdirAll(filepath.Dir(file), 0o755)
	if os.WriteFile(file+".new", b, 0o644) == nil {
		os.Rename(file+".new", file)
	}
	return b, nil
}

// pinKeep fetches a saved pin's pictures, so its list and its collage need no internet.
func pinKeep(pins ...pin) {
	if !backgroundRedraws {
		return
	}
	pins = append([]pin(nil), pins...)
	go func() {
		for _, p := range pins {
			for _, u := range []string{p.Thumb, p.Big} {
				if _, err := pinPicture(context.Background(), u); err != nil {
					log.Printf("pins: keeping %s: %v", u, err)
				}
			}
		}
	}()
}

// pinPrune deletes the pictures longest on the tablet past max bytes, but none a list has.
func pinPrune(dir string, keep map[string]bool, max int64) (gone int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	type file struct {
		name string
		size int64
		at   time.Time
	}
	var files []file
	var total int64
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() && !keep[e.Name()] {
			files = append(files, file{e.Name(), fi.Size(), fi.ModTime()})
			total += fi.Size()
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].at.Before(files[j].at) })
	for _, f := range files {
		if total <= max {
			break
		}
		if os.Remove(filepath.Join(dir, f.name)) == nil {
			total -= f.size
			gone++
		}
	}
	return gone
}

// kept names the files of the lists' pictures.
func (s *pinShelf) kept() map[string]bool {
	m := map[string]bool{}
	for _, l := range s.Lists {
		for _, p := range l.Pins {
			m[hash(p.Thumb)], m[hash(p.Big)] = true, true
		}
	}
	return m
}
