package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"margin-init/ui"
)

// The live blocks of a note (dataviewjs): the PC runs them (cli/live.go) and sends a picture of
// each, as wide as its place here, kept on the tablet to show without the PC. A tap goes to the
// PC, which answers with the new picture, or with what only the tablet can show: a note to open,
// a menu, a field to type in.

const (
	vaultLiveOld = time.Minute // then it's asked for again while it's on the screen
	vaultLiveMem = 56 << 20    // the pictures kept in memory
)

type vaultLiveAsk struct {
	id    string   // the vault's
	Note  string   `json:"note"`
	Key   string   `json:"key"`
	Code  string   `json:"code"`
	W     int      `json:"w"`
	In    []string `json:"in,omitempty"` // the callouts it's in: the vault's CSS looks at them
	Have  string   `json:"have,omitempty"`
	X     int      `json:"x"`
	Y     int      `json:"y"`
	Do    string   `json:"do"`
	Value any      `json:"value,omitempty"`
	Kinds []string `json:"kinds,omitempty"`
}

type vaultLiveAnswer struct {
	W, H                int
	Hash                string
	PNG                 []byte
	Open, Web, Say, Err string
	Wrote, Gone         bool
	Options             []string
	On                  int
	Ask, Value          string
	Styles              map[string]struct{ C, I string }
}

type vaultLive struct {
	pic    *image.RGBA
	h      int
	hash   string
	known  bool // it was drawn once: h is right
	err    string
	at     time.Time
	gen    int // the store's, as it was asked
	used   time.Time
	loaded bool // the tablet's own copy was looked for
	queued bool
	tapped bool // a tap is on its way
}

type vaultLives struct {
	mu     sync.Mutex
	m      map[string]*vaultLive
	q      []vaultLiveAsk
	on     bool
	gen    int
	styles map[string]map[string]string // a vault's: a note's classes and a callout's kind to "colour|icon"
	asked  map[string]bool
}

func newVaultLives() *vaultLives {
	return &vaultLives{m: map[string]*vaultLive{}, styles: map[string]map[string]string{}, asked: map[string]bool{}}
}

var vaultWeb = newVaultLives()

func (a vaultLiveAsk) file() string { return filepath.Join(vaultDir, a.id, "live", a.Key) }

func (l *vaultLives) entry(key string) *vaultLive {
	e := l.m[key]
	if e == nil {
		e = &vaultLive{}
		l.m[key] = e
	}
	return e
}

// look is the block as it is now, for a page being laid out; what's missing or old is asked for.
func (l *vaultLives) look(a vaultLiveAsk) vaultLive {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entry(a.Key)
	e.used = time.Now()
	return *e
}

// want asks for the blocks on the screen that are missing or old.
func (l *vaultLives) want(asks []vaultLiveAsk, gen int, online bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, a := range asks {
		e := l.entry(a.Key)
		if e.queued || e.tapped {
			continue
		}
		need := !e.loaded || e.known && e.h > 0 && e.pic == nil
		if online && (e.at.IsZero() || e.gen != gen || time.Since(e.at) > vaultLiveOld) {
			need = true
		}
		if need {
			e.queued = true
			l.q = append(l.q, a)
		}
	}
	if len(l.q) > 0 && !l.on {
		l.on = true
		go l.work()
	}
}

func (l *vaultLives) work() {
	for {
		l.mu.Lock()
		if len(l.q) == 0 {
			l.on = false
			l.mu.Unlock()
			return
		}
		a := l.q[0]
		l.q = l.q[1:]
		e := l.entry(a.Key)
		load := !e.loaded || e.known && e.h > 0 && e.pic == nil
		l.mu.Unlock()
		diff := false
		if load {
			diff = l.load(a)
			if diff && vault.changed != nil {
				vault.changed()
			}
		}
		vault.mu.Lock()
		gen := vault.gen
		vault.mu.Unlock()
		if vault.wire.has(2) {
			l.mu.Lock()
			a.Have = ""
			if e.pic != nil {
				a.Have = e.hash
			}
			l.mu.Unlock()
			r, err := l.ask(a)
			diff = l.took(a, r, err, gen) || diff
		}
		l.mu.Lock()
		e.queued = false
		l.mu.Unlock()
		if diff && vault.changed != nil {
			vault.changed()
		}
	}
}

func (l *vaultLives) ask(a vaultLiveAsk) (r vaultLiveAnswer, err error) {
	b, _ := json.Marshal(a)
	code, b, err := vault.wire.ask(2, "POST", "/live?v="+a.id, b, 70*time.Second)
	if err != nil {
		return r, err
	}
	if code != http.StatusOK {
		return r, errors.New(clipRunes(strings.TrimSpace(string(b)), 200))
	}
	return r, json.Unmarshal(b, &r)
}

// load looks for the picture kept here.
func (l *vaultLives) load(a vaultLiveAsk) bool {
	b, err := os.ReadFile(a.file())
	hash, rest, ok := bytes.Cut(b, []byte("\n"))
	var pic *image.RGBA
	if err == nil && ok && len(rest) > 0 {
		pic, err = vaultLivePic(rest)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entry(a.Key)
	e.loaded = true
	if err != nil || !ok {
		if e.pic == nil && e.h > 0 { // gone: to be sent again
			e.at = time.Time{}
		}
		return false
	}
	e.pic, e.hash, e.known, e.h = pic, string(hash), true, 0
	if pic != nil {
		e.h = pic.Rect.Dy()
	}
	l.trim()
	l.gen++
	return true
}

func vaultLivePic(b []byte) (*image.RGBA, error) {
	cf, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	if cf.Width*cf.Height > 12<<20 {
		return nil, errors.New("too big a picture")
	}
	im, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	if p, ok := im.(*image.RGBA); ok {
		return p, nil
	}
	p := image.NewRGBA(image.Rect(0, 0, cf.Width, cf.Height))
	draw.Draw(p, p.Rect, im, im.Bounds().Min, draw.Src)
	return p, nil
}

// took keeps what the PC answered; true when it looks different now.
func (l *vaultLives) took(a vaultLiveAsk, r vaultLiveAnswer, err error, gen int) bool {
	var pic *image.RGBA
	if err == nil && len(r.PNG) > 0 {
		pic, err = vaultLivePic(r.PNG)
	}
	if err == nil && (pic != nil || r.H == 0) {
		os.MkdirAll(filepath.Dir(a.file()), 0o700)
		if err := writeFileAtomic(a.file(), append([]byte(r.Hash+"\n"), r.PNG...), 0o600); err != nil {
			log.Printf("vault: %v", err)
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entry(a.Key)
	was := *e
	e.loaded = true
	if err != nil {
		if errors.Is(err, errVaultAway) {
			return false
		}
		e.err, e.at, e.gen = err.Error(), time.Now(), gen
		log.Printf("vault: live block in %s: %v", a.Note, err)
	} else {
		e.err, e.at, e.gen, e.known = "", time.Now(), gen, true
		switch {
		case pic != nil:
			e.pic, e.h, e.hash = pic, pic.Rect.Dy(), r.Hash
		case r.H == 0:
			e.pic, e.h, e.hash = nil, 0, ""
		}
	}
	l.trim()
	if e.err != was.err || e.h != was.h || e.hash != was.hash || e.known != was.known {
		l.gen++
		return true
	}
	return false
}

// trim lets go of the pictures not shown for the longest time. Caller holds l.mu.
func (l *vaultLives) trim() {
	for {
		sum, old := 0, (*vaultLive)(nil)
		for _, e := range l.m {
			if e.pic == nil {
				continue
			}
			sum += len(e.pic.Pix)
			if time.Since(e.used) > 5*time.Second && (old == nil || e.used.Before(old.used)) {
				old = e
			}
		}
		if sum <= vaultLiveMem || old == nil {
			return
		}
		old.pic = nil
	}
}

func (w *vaultWire) has(slot int) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lines[slot] != nil
}

// --- callouts as the vault's CSS has them ------------------------------------------------------------------

var mdClassRE = regexp.MustCompile(`(?m)^cssclass(?:es)?:[ \t]*(.*(?:\n[ \t]*- .*)*)`)

// mdClasses is the CSS classes a note asks for.
func mdClasses(text string) string {
	if !strings.HasPrefix(text, "---\n") {
		return ""
	}
	end := strings.Index(text[4:], "\n---")
	if end < 0 {
		return ""
	}
	m := mdClassRE.FindStringSubmatch(text[4 : 4+end])
	if m == nil {
		return ""
	}
	return strings.Join(strings.FieldsFunc(strings.ReplaceAll(m[1], "- ", " "), func(r rune) bool { return strings.ContainsRune(" \t\n,[]\"'", r) }), " ")
}

// vaultIcons are lucide's names this system has under another, or not at all.
var vaultIcons = map[string]string{"alert-triangle": "triangle-alert", "scale": "weight", "mail": "send", "plane": "send", "home": "layout-grid", "map": "flag", "lightbulb": "sparkles",
	"check-circle": "circle-check", "check-circle-2": "circle-check", "calendar-check": "calendar-days", "edit": "pencil", "heart": "heart-pulse", "book": "book-open", "code": "terminal"}

// style is a callout's own colour and icon in a note with those classes, once the PC told.
func (l *vaultLives) style(id, classes, kind string) (k mdCallout, ok, asked bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := l.styles[id]
	if m == nil {
		m = map[string]string{}
		if b, err := os.ReadFile(filepath.Join(vaultDir, id, "styles.json")); err == nil {
			json.Unmarshal(b, &m)
		}
		l.styles[id] = m
	}
	s, has := m[classes+"\n"+kind]
	asked = l.asked[id+"\n"+classes+"\n"+kind]
	if !has || s == "" {
		return k, false, asked
	}
	rgbs, icon, _ := strings.Cut(s, "|")
	var c [3]uint8
	parts := strings.FieldsFunc(rgbs, func(r rune) bool { return r == ',' || r == ' ' })
	if len(parts) != 3 {
		return k, false, asked
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 255 {
			return k, false, asked
		}
		c[i] = uint8(n)
	}
	if v := vaultIcons[icon]; v != "" {
		icon = v
	}
	k = mdCallout{color.RGBA{c[0], c[1], c[2], 255}, icon}
	if int(c[0])+int(c[1])+int(c[2]) < 120 { // too dark for a black page
		k.col = pxGrey
	}
	return k, true, asked
}

// askStyles has the PC tell how a note's callouts look, once each time the tablet runs.
func (l *vaultLives) askStyles(id, note, classes string, kinds []string) {
	if !vault.wire.has(2) {
		return
	}
	l.mu.Lock()
	for _, k := range kinds {
		l.asked[id+"\n"+classes+"\n"+k] = true
	}
	l.mu.Unlock()
	go func() {
		r, err := l.ask(vaultLiveAsk{id: id, Note: note, Do: "styles", Kinds: kinds})
		if err != nil {
			log.Printf("vault: styles: %v", err)
			if errors.Is(err, errVaultAway) { // again when it's back
				l.mu.Lock()
				for _, k := range kinds {
					delete(l.asked, id+"\n"+classes+"\n"+k)
				}
				l.mu.Unlock()
			}
			return
		}
		diff := false
		l.mu.Lock()
		for _, k := range kinds {
			s := ""
			if v := r.Styles[k]; v.C != "" && (strings.ReplaceAll(v.C, " ", "") != "168,139,250" || v.I != "") {
				s = v.C + "|" + v.I
			}
			if l.styles[id][classes+"\n"+k] != s {
				l.styles[id][classes+"\n"+k] = s
				diff = true
			}
		}
		if diff {
			l.gen++
			vaultWrite(filepath.Join(vaultDir, id, "styles.json"), l.styles[id])
		}
		l.mu.Unlock()
		if diff && vault.changed != nil {
			vault.changed()
		}
	}()
}

// --- in a note's layout ---------------------------------------------------------------------------------------

// liveAsk names a block: the same code twice in a note is two blocks.
func liveAsk(id, note, code string, w int, in []string, seen map[string]int) vaultLiveAsk {
	k := code + "\n" + strings.Join(in, "/")
	seen[k]++
	s := sha256.Sum256([]byte(fmt.Sprint(id, "\n", note, "\n", w, "\n", seen[k], "\n", k)))
	return vaultLiveAsk{id: id, Note: note, Key: hex.EncodeToString(s[:12]), Code: code, W: w, In: in}
}

func (l *mdLayout) liveBlock(b *mdBlock, x, w, y int) int {
	a, e := l.live(b.text, w, append([]string(nil), l.in...))
	if a.Key == "" {
		return y
	}
	l.d.lives = append(l.d.lives, a)
	f := l.f
	if e.pic == nil || e.err != "" && !e.known {
		if e.known && e.h == 0 { // it draws nothing now
			return y
		}
		h, say, icon := 150, "Getting this live block from the PC...", "hourglass"
		if e.known {
			h = e.h
		}
		switch {
		case e.err != "":
			say, icon = "This live block didn't come: "+e.err, "triangle-alert"
		case !vault.wire.online():
			say, icon = "A live block: it comes when the PC is connected", "monitor"
		case !vault.wire.has(2):
			say, icon = "A live block: start vault.cmd on the PC again to see it", "monitor"
		}
		l.op(y, y+h, func(img *image.RGBA, dy int) {
			ui.RoundRect(img, image.Rect(x, y+dy, x+w, y+h+dy), 24, rgb(0x121213))
			lucideIcon(img, icon, x+w/2, y+dy+min(h/2, 300)-24, 34, pxDim)
			apTextCenter(img, f.cap, x+w/2, y+dy+min(h/2, 300)+26, pxDim, clip(f.cap, say, w-60))
		})
		return y + h
	}
	pic := e.pic
	r := image.Rect(x, y, x+min(w, pic.Rect.Dx()), y+pic.Rect.Dy())
	l.op(r.Min.Y, r.Max.Y, func(img *image.RGBA, dy int) {
		draw.Draw(img, r.Add(image.Pt(0, dy)), pic, image.Point{}, draw.Over)
		if e.tapped {
			pxRim(img, r.Add(image.Pt(0, dy)), 24, 4, obPurple, 0.9)
		}
	})
	l.d.hits = append(l.d.hits, mdHit{r: r, live: a.Key})
	return r.Max.Y
}

// --- taps on a block ------------------------------------------------------------------------------------------------

// vltLiveKeep has the blocks of the note on the screen asked for when they're missing or old.
func (c *console) vltLiveKeep() {
	n := c.vltTop()
	if n == nil || n.kind != "note" || n.doc == nil || len(n.doc.lives) == 0 {
		return
	}
	vault.mu.Lock()
	gen := vault.gen
	vault.mu.Unlock()
	vaultWeb.want(n.doc.lives, gen, vault.wire.has(2))
}

// vltLiveDo sends a tap at x, y of a block, or a value picked or typed for what was tapped.
func (c *console) vltLiveDo(n *vltNav, a vaultLiveAsk, x, y int, do string, value any) {
	if !vault.wire.has(2) {
		c.toastMsg("The PC isn't connected")
		return
	}
	l := vaultWeb
	l.mu.Lock()
	e := l.entry(a.Key)
	if e.tapped {
		l.mu.Unlock()
		return
	}
	e.tapped = true
	l.gen++
	a.Have = e.hash
	l.mu.Unlock()
	at := c.pb.holdAt
	go func() {
		q := a
		q.X, q.Y, q.Do, q.Value = x, y, do, value
		vault.mu.Lock()
		gen := vault.gen
		vault.mu.Unlock()
		r, err := l.ask(q)
		if err == nil && r.Gone { // the PC let the note go meanwhile
			var f vaultLiveAnswer
			if f, err = l.ask(a); err == nil {
				l.took(a, f, nil, gen)
				if do == "tap" {
					r, err = l.ask(q)
				} else {
					r.Say = "That took too long: tap it again"
				}
			}
		}
		if err == nil && r.W > 0 {
			l.took(a, r, nil, gen)
		}
		l.mu.Lock()
		e.tapped = false
		l.gen++
		l.mu.Unlock()
		if r.Wrote {
			go vault.sync(false)
		}
		drawMu.Lock()
		defer drawMu.Unlock()
		if c.mode != modeVault || c.vltTop() != n || c.vlt.ed != nil {
			return
		}
		c.vltRefresh(true)
		if err != nil {
			c.toastMsg("Couldn't do that: " + shortErr(err))
			return
		}
		if r.Say != "" {
			c.toastMsg(clipRunes(r.Say, 160))
		}
		c.pb.holdAt = at
		switch {
		case r.Open != "":
			c.vltFollow(r.Open)
		case strings.HasPrefix(r.Web, "http"):
			c.setMode(modeBrowser)
			c.brGo(r.Web)
			c.showPage()
		case r.Options != nil:
			var items []pbMenuItem
			for i, o := range r.Options {
				items = append(items, pbMenuItem{label: clip(pxf().sub, o, 600), on: i == r.On, fn: func() { c.vltLiveDo(n, a, x, y, "put", i) }})
			}
			c.pbMenuOpen(at, 1+len(items)/14, items)
		case r.Ask != "":
			c.vltAsk(r.Ask, r.Ask, r.Value, "Press return when it's right.", func(s string) { c.vltLiveDo(n, a, x, y, "put", s) })
		}
	}()
}

// vltAsk opens a page with one field; put gets what was typed once return is pressed.
func (c *console) vltAsk(title, hint, val, note string, put func(string)) {
	c.vltPush(&vltNav{kind: "value", path: title, hint: hint, val: val, note: note, put: put})
	c.vltTap("vlt:type:value")
}

func (c *console) vltValuePage(n *vltNav) *page {
	p := c.vltPx(900)
	p.nav(n.path)
	p.y += 20
	p.vltField("value", n.hint, n.val, image.Rect(pageGutter, p.y, p.w-pageGutter, p.y+92), false)
	p.y += 112
	p.note(n.note)
	return p.done()
}
