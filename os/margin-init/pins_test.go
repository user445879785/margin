package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// pinConsole is a console with its pins in a temp folder.
func pinConsole(t *testing.T) *console {
	c := testConsole(t)
	c.locked, c.screenOn = false, true
	oldDir, oldCovers, oldOut := pinDir, pinCovers, collageDir
	pinDir, pinCovers, collageDir = t.TempDir(), newPinCovers(), t.TempDir()
	t.Cleanup(func() { pinDir, pinCovers, collageDir = oldDir, oldCovers, oldOut })
	return c
}

// TestPinsLive looks at the real Pinterest: MARGIN_PINS_LIVE=1, with MARGIN_SHOTS for pictures.
func TestPinsLive(t *testing.T) {
	if os.Getenv("MARGIN_PINS_LIVE") == "" {
		t.Skip("MARGIN_PINS_LIVE=1 asks the real Pinterest")
	}
	c := pinConsole(t)
	oldClient := webClient // this computer's own names, not the tablet's
	webClient = func() *http.Client { return &http.Client{Timeout: 30 * time.Second} }
	t.Cleanup(func() { webClient = oldClient })
	live := func(what string, cond func() bool) { // the real web takes its time
		t.Helper()
		began := time.Now()
		for time.Since(began) < 20*time.Second {
			drawMu.Lock()
			ok := cond()
			drawMu.Unlock()
			if ok {
				t.Logf("%s: %v", what, time.Since(began).Round(time.Millisecond))
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		if f := c.pins.feed; f != nil {
			t.Logf("feed: %+v", f)
		}
		t.Fatal("timed out: ", what)
	}
	settle := func() { // the pictures on the page have come
		for range 100 {
			time.Sleep(100 * time.Millisecond)
			pinCovers.mu.Lock()
			n := len(pinCovers.pending)
			pinCovers.mu.Unlock()
			if n == 0 {
				break
			}
		}
	}
	show := func(name string) {
		settle()
		drawMu.Lock()
		c.showPage()
		shot(t, c, name)
		drawMu.Unlock()
	}
	drawMu.Lock()
	c.setMode(modePins)
	drawMu.Unlock()
	live("the first pins", func() bool { return c.pins.feed != nil && len(c.pins.feed.pins) > 20 })
	drawMu.Lock()
	c.showPage()
	drawMu.Unlock()
	show("pins-explore")
	drawMu.Lock()
	c.pinOpen(c.pins.feed.pins[2])
	drawMu.Unlock()
	live("more from the board", func() bool { return len(c.pinTop().feed.pins) > 0 })
	drawMu.Lock()
	c.showPage()
	drawMu.Unlock()
	show("pins-pin")
	drawMu.Lock()
	s := c.pinShelfNow()
	for _, n := range []string{"Trips", "Dream Home", "Vision Board 2027"} {
		l := s.add(n)
		k := map[string]int{"Trips": 30, "Dream Home": 15, "Vision Board 2027": 0}[n]
		l.Pins = append(l.Pins, c.pins.feed.pins[k:k+15]...)
	}
	c.pinPop()
	c.pinRoot("lists")
	c.showPage()
	drawMu.Unlock()
	show("pins-lists")
	drawMu.Lock()
	l := s.Lists[0]
	c.pinPut(&pinNav{kind: "list", list: l.ID})
	c.showPage()
	drawMu.Unlock()
	show("pins-list")
	for _, style := range []string{"mosaic", "scrapbook", "grid"} {
		drawMu.Lock()
		if c.pinTop().kind != "collage" {
			c.collageOpen(l)
		}
		l.Collage.Style, l.Collage.Back = style, map[string]int{"mosaic": 1, "scrapbook": 3, "grid": 5}[style]
		c.collageChanged(l, true)
		drawMu.Unlock()
		live("the collage", func() bool { return !c.pinTop().drawing && c.pinTop().shown != nil })
		show("pins-collage-" + style)
	}
	page := func(name string, open func()) {
		drawMu.Lock()
		open()
		c.showPage()
		drawMu.Unlock()
		show(name)
	}
	page("pins-collage-picked", func() {
		l.Collage.Style = "mosaic"
		c.collageChanged(l, true)
		c.collageTap(c.pinTop(), l, 4)
	})
	live("the collage", func() bool { return !c.pinTop().drawing && c.pinTop().shown != nil })
	show("pins-collage-picked")
	page("pins-choose", func() { c.pinPush(&pinNav{kind: "choose", list: l.ID}) })
	page("pins-full", func() { c.pinDrop(); c.pinPush(&pinNav{kind: "look", list: l.ID}) })
	live("full screen", func() bool { return !c.pinTop().drawing && c.pinTop().shown != nil })
	show("pins-full")
	page("pins-save", func() { c.pinRoot("lists"); c.pinPush(&pinNav{kind: "save", pin: c.pins.feed.pins[7]}) })
	page("pins-name", func() {
		c.pinPush(&pinNav{kind: "name"})
		c.pinsTap("pin:type:listname")
		c.pins.editing = "Dream Kitchen"
	})
	page("pins-menu", func() { c.pinDoneIfTyping(); c.pinRoot("lists"); c.pinListMenu(l, 1, image.Rect(300, 500, 340, 540)) })
	page("pins-board", func() { c.pbMenuDrop(); c.pinOpenBoard(c.pins.feed.boards[0]) })
	live("the board", func() bool { return len(c.pinTop().feed.pins) > 0 })
	show("pins-board")
	page("pins-mine", func() { c.pinRoot("mine") })
	page("pins-search", func() { c.pinRoot("explore"); c.pinSearch("cabin in the woods") })
	live("a search", func() bool { return len(c.pins.feed.pins) > 0 })
	show("pins-search")
}

// pinWeb is a Pinterest of our own: what each resource answers, and pictures of any size.
type pinWeb struct {
	mu    sync.Mutex
	asked []string
	down  bool
}

func (w *pinWeb) RoundTrip(r *http.Request) (*http.Response, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	answer := func(code int, body string) (*http.Response, error) {
		return &http.Response{StatusCode: code, Status: strconv.Itoa(code), Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	}
	if w.down {
		return nil, errors.New("no internet")
	}
	if r.URL.Host == "i.pinimg.com" {
		return answer(200, fakePicture(r.URL.Path, 200, 200+len(r.URL.Path)*9%170))
	}
	var q struct {
		Options struct {
			Query     string   `json:"query"`
			Board     string   `json:"board_id"`
			User      string   `json:"username"`
			Bookmarks []string `json:"bookmarks"`
		} `json:"options"`
	}
	json.Unmarshal([]byte(r.URL.Query().Get("data")), &q)
	res := strings.Split(r.URL.Path, "/")[2]
	w.asked = append(w.asked, res+" "+q.Options.Query+q.Options.Board+q.Options.User)
	board := func(id, name string, n int) string {
		return fmt.Sprintf(`{"type":"board","id":%q,"name":%q,"url":"/ann/%s/","pin_count":%d,"images":{"236x":[{"url":"https://i.pinimg.com/c/%s1"},{"url":"https://i.pinimg.com/c/%s2"},{"url":"https://i.pinimg.com/c/%s3"}]},"owner":{"full_name":"Ann"}}`, id, name, id, n, id, id, id)
	}
	switch res {
	case "BaseSearchResource":
		if q.Options.Query == "nothing at all" {
			return answer(200, `{"resource_response":{"data":{"results":[]}}}`)
		}
		return answer(200, `{"resource_response":{"data":{"results":[`+board("b1", q.Options.Query+" one", 60)+","+board("b2", "Tiny", 2)+","+board("b3", "Second", 30)+`]}}}`)
	case "BoardFeedResource":
		page, next := 0, `"next"`
		if len(q.Options.Bookmarks) > 0 {
			page, next = 1, `"-end-"`
		}
		var pins []string
		for i := range 25 {
			id := fmt.Sprintf("%s-%d-%d", q.Options.Board, page, i)
			pins = append(pins, fmt.Sprintf(`{"type":"pin","id":%q,"title":"Pin %d &amp; more","link":"https://www.example.com/a","images":{"474x":{"url":"https://i.pinimg.com/t/%s","width":474,"height":%d},"736x":{"url":"https://i.pinimg.com/b/%s","width":736,"height":%d}}}`, id, i, id, 500+i%4*100, id, 776+i%4*155))
		}
		return answer(200, `{"resource_response":{"data":[{"type":"story"},`+strings.Join(pins, ",")+`],"bookmark":`+next+`}}`)
	case "BoardsResource":
		if q.Options.User != "ann" {
			return answer(404, `{}`)
		}
		return answer(200, `{"resource_response":{"data":[`+board("m1", "Kitchen", 40)+","+board("m2", "Garden", 12)+`],"bookmark":"-end-"}}`)
	}
	return answer(400, "{}")
}

// pinOffline is a console on the Pinterest tab, with a Pinterest of our own behind it.
func pinOffline(t *testing.T) (*console, *pinWeb) {
	c, w := pinConsole(t), &pinWeb{}
	old := webClient
	webClient = func() *http.Client { return &http.Client{Transport: w} }
	t.Cleanup(func() { webClient = old })
	drawMu.Lock()
	c.locked, c.screenOn = false, true
	c.setMode(modePins)
	drawMu.Unlock()
	return c, w
}

// pinTap taps the page's button id, where a finger would.
func pinTap(t *testing.T, c *console, id string) {
	t.Helper()
	drawMu.Lock()
	defer drawMu.Unlock()
	if !pinHas(c, id) {
		t.Fatalf("no button %q on the page", id)
	}
	c.tapID(id)
}

func pinHas(c *console, id string) bool {
	is := func(b button) bool { return b.id == id }
	for _, row := range c.page.rowBtns {
		if slices.ContainsFunc(row, is) {
			return true
		}
	}
	return slices.ContainsFunc(c.page.buttons, is)
}

func pinType(c *console, s string) {
	drawMu.Lock()
	defer drawMu.Unlock()
	c.pinKey([]byte(s))
}

func TestPinsTabs(t *testing.T) {
	c, w := pinOffline(t)
	waitFor(t, "a topic's pins", func() bool { return len(c.pins.feed.pins) > 20 })
	drawMu.Lock()
	f := c.pins.feed
	if len(f.boards) != 3 || f.pins[0].ID != "b1-0-0" || f.pins[1].ID != "b3-0-0" {
		t.Errorf("%d boards, pins %s %s: want the boards' pins in turn, none of the tiny one's", len(f.boards), f.pins[0].ID, f.pins[1].ID)
	}
	if p := f.pins[0]; p.Title != "Pin 0 & more" || p.Site != "example.com" || p.Board == nil {
		t.Errorf("pin read as %+v", p)
	}
	drawMu.Unlock()
	pinTap(t, c, "brt:web")
	if c.mode != modeBrowser {
		t.Fatal("Web doesn't open the browser")
	}
	pinTap(t, c, "brt:pins")
	pinTap(t, c, "tab:soma")
	pinTap(t, c, "tab:browser")
	if c.mode != modePins {
		t.Error("Browser doesn't come back to Pinterest, which was open last")
	}
	// Searching: results under the keyboard, before the return key.
	pinTap(t, c, "pin:type:search")
	pinType(c, "cabins")
	waitFor(t, "results while typing", func() bool {
		return c.pins.typing && c.pins.query == "cabins" && c.pins.feedFor == "cabins" && len(c.pins.feed.pins) > 0
	})
	pinType(c, "\r")
	if c.pins.typing || c.skb.visible {
		t.Error("still typing after the return key")
	}
	pinTap(t, c, "pin:type:search")
	drawMu.Lock()
	c.pins.editing = "nothing at all"
	drawMu.Unlock()
	pinType(c, "\r")
	waitFor(t, "an empty search", func() bool { return c.pins.feedFor == "nothing at all" && c.pins.feed.ended })
	w.mu.Lock()
	w.down = true
	w.mu.Unlock()
	drawMu.Lock()
	c.pinSearch("boats")
	c.showPage()
	drawMu.Unlock()
	waitFor(t, "no internet said", func() bool { return strings.Contains(c.pins.feed.err, "Can't reach Pinterest") })
}

func TestPinsLists(t *testing.T) {
	c, _ := pinOffline(t)
	waitFor(t, "pins", func() bool { return len(c.pins.feed.pins) > 20 })
	pn := c.pins.feed.pins[4]
	drawMu.Lock()
	c.pinOpen(pn)
	c.pinPush(&pinNav{kind: "save", pin: pn})
	drawMu.Unlock()
	pinTap(t, c, "pin:savenew")
	pinTap(t, c, "pin:type:listname")
	pinType(c, "Vision Board\r")
	s := c.pinShelfNow()
	if len(s.Lists) != 1 || s.Lists[0].Name != "Vision Board" || len(s.Lists[0].Pins) != 1 {
		t.Fatalf("lists after saving to a new one: %+v", s.Lists)
	}
	if k := c.pinTop(); k == nil || k.kind != "pin" {
		t.Errorf("after saving, the page is %+v, not the pin", k)
	}
	// Rename from the list's own page, then the same name again gets a number.
	l := s.Lists[0]
	drawMu.Lock()
	c.pinRoot("lists")
	c.pinPush(&pinNav{kind: "list", list: l.ID})
	c.pinPush(&pinNav{kind: "name", list: l.ID, name: l.Name})
	drawMu.Unlock()
	pinTap(t, c, "pin:type:listname")
	pinType(c, " 2027")
	pinTap(t, c, "pin:named")
	if l.Name != "Vision Board 2027" || c.pinTop().kind != "list" {
		t.Errorf("renamed to %q, page %s", l.Name, c.pinTop().kind)
	}
	if two := s.add("vision board 2027"); two.Name != "vision board 2027 2" {
		t.Errorf("a second list of the name is %q", two.Name)
	}
	// A whole board becomes a list, both its pages.
	drawMu.Lock()
	c.pinOpenBoard(pinBoard{ID: "b9", Name: "Cabins", Count: 50})
	c.pinCopyBoard(c.pinTop())
	drawMu.Unlock()
	waitFor(t, "the board kept", func() bool { return len(s.Lists) == 3 })
	if s.Lists[0].Name != "Cabins" || len(s.Lists[0].Pins) != 50 {
		t.Errorf("board kept as %q with %d pins", s.Lists[0].Name, len(s.Lists[0].Pins))
	}
	// Everything's there after a restart; an unreadable file is put aside, not written over.
	if again := loadPinShelf(); len(again.Lists) != 3 || again.list(l.ID).Name != l.Name {
		t.Errorf("read back: %+v", again)
	}
	os.WriteFile(pinShelfPath(), []byte("{broken"), 0o644)
	if again := loadPinShelf(); len(again.Lists) != 0 {
		t.Error("lists out of a broken file")
	}
	if b, _ := os.ReadFile(pinShelfPath() + ".bad"); string(b) != "{broken" {
		t.Error("the broken file wasn't kept")
	}
}

// Deleting asks first, and the list's own page goes with it.
func TestPinsListDelete(t *testing.T) {
	c, _ := pinOffline(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	s := c.pinShelfNow()
	l := s.add("Trips")
	c.pinRoot("lists")
	c.pinPush(&pinNav{kind: "list", list: l.ID})
	c.pinListMenu(l, -1, image.Rect(1000, 200, 1100, 300))
	items := c.pb.menu.items
	items[len(items)-1].fn()
	if len(s.Lists) != 1 {
		t.Fatal("deleted without asking")
	}
	c.pb.menu.items[0].fn()
	c.showPage()
	if len(s.Lists) != 0 || c.pinTop() != nil {
		t.Errorf("%d lists, page %+v after deleting", len(s.Lists), c.pinTop())
	}
}

func TestPinsMember(t *testing.T) {
	for in, want := range map[string]string{"ann": "ann", " @ann ": "ann", "https://www.pinterest.com/ann/kitchen/": "ann",
		"pinterest.fr/ann?x=1": "ann", "ann smith": "", "": "", "a/../b": ""} {
		if got := pinMember(in); got != want {
			t.Errorf("pinMember(%q) = %q, want %q", in, got, want)
		}
	}
	c, _ := pinOffline(t)
	drawMu.Lock()
	c.pinRoot("mine")
	c.showPage()
	drawMu.Unlock()
	pinTap(t, c, "pin:type:member")
	pinType(c, "nobody\r")
	waitFor(t, "an unknown member said", func() bool { return strings.Contains(c.pins.mineErr, "nobody called nobody") })
	pinTap(t, c, "pin:type:member")
	drawMu.Lock()
	c.pins.editing = "ann"
	drawMu.Unlock()
	pinType(c, "\r")
	waitFor(t, "ann's boards", func() bool { return len(c.pins.mine) == 2 && c.pinShelfNow().User == "ann" })
}

// Every layout, for every number of pictures: inside the board, nothing over anything (but the
// scrapbook's prints), and each picture mostly whole.
func TestCollageLayouts(t *testing.T) {
	for _, shape := range collageShapes {
		for _, style := range []string{"mosaic", "grid", "scrapbook"} {
			for n := 1; n <= collageMost; n += 1 + n/6 {
				l := &pinList{ID: "x", Name: "X"}
				for i := range n {
					l.Pins = append(l.Pins, pin{ID: strconv.Itoa(i), Big: strconv.Itoa(i), W: 736, H: []int{490, 736, 920, 1104, 1308}[i%5]})
				}
				cg := newPinCollage(l)
				cg.Pins = nil // all of them, not the first few a new one takes
				for _, p := range l.Pins {
					cg.Pins = append(cg.Pins, p.key())
				}
				cg.Style, cg.Shape = style, shape.id
				cg.arrange(l)
				w, h := cg.size()
				if len(cg.Slots) != n {
					t.Fatalf("%s %s: %d places for %d pictures", shape.id, style, len(cg.Slots), n)
				}
				var kept float64
				for i, s := range cg.Slots {
					if !s.rect().In(image.Rect(0, 0, w, h)) || s.W < 20 || s.H < 20 {
						t.Errorf("%s %s of %d: picture %d at %v, board %dx%d", shape.id, style, n, i, s.rect(), w, h)
					}
					a, b := float64(s.W)/float64(s.H), 736/float64(l.Pins[i].H)
					kept += min(a/b, b/a) / float64(n)
					for j := range i {
						if style != "scrapbook" && s.rect().Overlaps(cg.Slots[j].rect()) {
							t.Errorf("%s %s of %d: %d over %d", shape.id, style, n, i, j)
						}
					}
				}
				if style == "mosaic" && n >= 5 && kept < 0.75 {
					t.Errorf("%s mosaic of %d shows %.0f%% of its pictures", shape.id, n, kept*100)
				}
			}
		}
	}
}

func TestCollageScreen(t *testing.T) {
	c, w := pinOffline(t)
	waitFor(t, "pins", func() bool { return len(c.pins.feed.pins) > 20 })
	drawMu.Lock()
	l := c.pinShelfNow().add("Vision: 2027/28")
	l.Pins = append(l.Pins, c.pins.feed.pins[:9]...)
	c.pinRoot("lists")
	c.pinPush(&pinNav{kind: "list", list: l.ID})
	drawMu.Unlock()
	pinTap(t, c, "pin:collage")
	drawn := func() bool { n := c.pinTop(); return !n.drawing && n.shown != nil }
	waitFor(t, "the collage", drawn)
	drawMu.Lock()
	if n := c.pinTop(); n.missing != 0 {
		t.Errorf("%d pictures missing", n.missing)
	}
	// Two taps swap two pictures, and nothing else moves.
	cg := l.Collage
	was, slots := slices.Clone(cg.Pins), slices.Clone(cg.Slots)
	c.collageTap(c.pinTop(), l, 0)
	c.showPage()
	if !pinHas(c, "pin:bigger") {
		t.Error("no Bigger for the picture chosen")
	}
	c.collageTap(c.pinTop(), l, 5)
	if cg.Pins[0] != was[5] || cg.Pins[5] != was[0] || !slices.Equal(cg.Slots, slots) {
		t.Error("the swap moved more than two pictures")
	}
	c.showPage()
	drawMu.Unlock()
	waitFor(t, "the swap drawn", drawn)
	for _, id := range []string{"pin:style:grid", "pin:shape:" + collageShapes[1].id, "pin:back:2", "pin:shuffle", "pin:gap", "pin:round"} {
		pinTap(t, c, id)
	}
	waitFor(t, "the changes drawn", drawn)
	pinTap(t, c, "pin:type:title")
	pinType(c, "!\r")
	if cg.Title != l.Name+"!" {
		t.Errorf("title %q", cg.Title)
	}
	// Left while it's drawn, and come back to: drawn again, not waiting for ever.
	drawMu.Lock()
	c.collageChanged(l, false)
	c.setMode(modeBrowser)
	c.setMode(modePins)
	drawMu.Unlock()
	waitFor(t, "the collage, come back to", drawn)
	// Saved with a file name a file can have, then on the lock screen.
	pinTap(t, c, "pin:export")
	waitFor(t, "the picture saved", func() bool { return !c.pinTop().saving })
	files, _ := filepath.Glob(filepath.Join(collageDir, "*.jpg"))
	if len(files) != 1 {
		t.Fatalf("saved: %q", files)
	}
	f, _ := os.Open(files[0])
	conf, _, err := image.DecodeConfig(f)
	f.Close()
	if cw, ch := cg.size(); err != nil || conf.Width != cw || conf.Height != ch {
		t.Errorf("saved %dx%d (%v)", conf.Width, conf.Height, err)
	}
	drawMu.Lock()
	c.showPage()
	drawMu.Unlock()
	pinTap(t, c, "pin:lock")
	waitFor(t, "on the lock screen", func() bool { return strings.HasPrefix(c.cfg.Wallpaper, "file:"+collageDir) })
	u := wallURL(c.cfg.Wallpaper, c.s.W, c.s.H)
	waitFor(t, "the lock screen's picture", func() bool { return covers.get(u, c.s.W, c.s.H-c.barH) != nil })
	// With no internet and a picture gone, it says so and saves nothing.
	os.RemoveAll(pinPicsDir())
	w.mu.Lock()
	w.down = true
	w.mu.Unlock()
	if _, err := saveCollage(context.Background(), cg.clone(), "X"); err == nil {
		t.Error("saved with its pictures missing")
	}
}

func TestPinsPrune(t *testing.T) {
	dir := t.TempDir()
	for i, n := range []string{"old", "kept", "mid", "new"} {
		p := filepath.Join(dir, n)
		os.WriteFile(p, make([]byte, 1000), 0o644)
		at := time.Now().Add(time.Duration(i-9) * time.Hour)
		os.Chtimes(p, at, at)
	}
	if n := pinPrune(dir, map[string]bool{"kept": true}, 1500); n != 2 {
		t.Errorf("%d cleared, want 2", n)
	}
	for n, want := range map[string]bool{"old": false, "kept": true, "mid": false, "new": true} {
		if _, err := os.Stat(filepath.Join(dir, n)); (err == nil) != want {
			t.Errorf("%s there: %v", n, err == nil)
		}
	}
}

// The loading wheels turn on the screen by themselves in Pinterest, with the keyboard up too,
// and on a collage being drawn: nothing here turns them by hand.
func TestPinsWheelTurns(t *testing.T) {
	c, _ := pinOffline(t)
	old := backgroundRedraws
	drawMu.Lock()
	backgroundRedraws = true
	drawMu.Unlock()
	t.Cleanup(func() {
		drawMu.Lock()
		backgroundRedraws, c.screenOn = old, false
		drawMu.Unlock()
	})
	turns := func(what string) {
		t.Helper()
		drawMu.Lock()
		if c.page == nil || len(c.page.spins) == 0 {
			drawMu.Unlock()
			t.Fatalf("%s: no wheel", what)
		}
		drawMu.Unlock()
		seen := map[string]bool{}
		for range 40 {
			time.Sleep(25 * time.Millisecond)
			drawMu.Lock()
			seen[hash(string(c.s.buf))] = true
			drawMu.Unlock()
		}
		if len(seen) < 5 {
			t.Errorf("%s: %d pictures of the wheel in a second, it isn't turning", what, len(seen))
		}
	}
	waiting := func() *pinFeed { f := newPinFeed(); f.loading = true; return f }
	drawMu.Lock()
	c.pins.feed, c.pins.feedFor = waiting(), pinTopics[0]
	c.showPage()
	drawMu.Unlock()
	turns("Explore")
	drawMu.Lock()
	c.pinsTap("pin:type:search")
	drawMu.Unlock()
	turns("Explore while typing")
	drawMu.Lock()
	c.pinDoneIfTyping()
	c.pinPush(&pinNav{kind: "board", board: pinBoard{ID: "b1", Name: "B"}, feed: waiting()})
	drawMu.Unlock()
	turns("a board")
	drawMu.Lock()
	l := c.pinShelfNow().add("X")
	l.Pins = []pin{{ID: "1", Big: "1", W: 700, H: 900}}
	l.Collage = newPinCollage(l)
	l.Collage.arrange(l)
	n := &pinNav{kind: "collage", list: l.ID}
	n.drawing = true
	c.pinPush(n)
	drawMu.Unlock()
	turns("a collage")
}
