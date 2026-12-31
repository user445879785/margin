package main

import (
	"encoding/json"
	"fmt"
	"image"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakePC answers as the PC's program does, from memory.
type fakePC struct {
	mu    sync.Mutex
	notes map[string]string
	at    map[string]int64
	n     int64
	puts  int
	meet  func() // before a save looks at the note
	live  func(vaultLiveAsk) vaultLiveAnswer
	asks  []vaultLiveAsk
}

func (p *fakePC) set(path, text string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.n++
	p.notes[path], p.at[path] = text, p.n
}

func (p *fakePC) get(path string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.notes[path]
}

func (p *fakePC) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("p")
	if r.URL.Path == "/note" && p.meet != nil {
		p.meet()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	note := func(path string) map[string]any {
		t, ok := p.notes[path]
		if !ok {
			return map[string]any{}
		}
		return map[string]any{"text": t, "hash": hash(t)}
	}
	switch r.URL.Path {
	case "/vaults":
		fmt.Fprint(w, `[{"id":"v1","name":"2027","where":"iCloud Drive","notes":3,"open":true,"daily":{"folder":"journal","format":"YYYY-MM-DD","template":"Templates/Day"}}]`)
	case "/list":
		files := []vaultFile{}
		for k, t := range p.notes {
			files = append(files, vaultFile{k, p.at[k], int64(len(t))})
		}
		slices.SortFunc(files, func(a, b vaultFile) int { return strings.Compare(a.Path, b.Path) })
		json.NewEncoder(w).Encode(map[string]any{"files": files, "dirs": []string{"Templates", "journal"}})
	case "/read":
		var ps []string
		json.NewDecoder(r.Body).Decode(&ps)
		out := map[string]any{}
		for _, k := range ps[:min(len(ps), 2)] { // as many as fit
			out[k] = note(k)
		}
		json.NewEncoder(w).Encode(out)
	case "/note":
		if now, _ := note(path)["hash"].(string); now != r.URL.Query().Get("base") {
			w.WriteHeader(http.StatusConflict)
			json.NewEncoder(w).Encode(note(path))
			return
		}
		b := new(strings.Builder)
		buf := make([]byte, 4096)
		for {
			n, err := r.Body.Read(buf)
			b.Write(buf[:n])
			if err != nil {
				break
			}
		}
		p.n++
		p.puts++
		p.notes[path], p.at[path] = b.String(), p.n
		json.NewEncoder(w).Encode(map[string]string{"hash": hash(b.String())})
	case "/move":
		to := r.URL.Query().Get("to")
		if to == "" {
			to = ".trash/" + path
		} else {
			p.n++
			p.notes[to], p.at[to] = p.notes[path], p.n
		}
		delete(p.notes, path)
		json.NewEncoder(w).Encode(map[string]string{"to": to})
	case "/live":
		var q vaultLiveAsk
		json.NewDecoder(r.Body).Decode(&q)
		p.asks = append(p.asks, q)
		if p.live == nil {
			http.Error(w, "no", http.StatusServiceUnavailable)
			return
		}
		json.NewEncoder(w).Encode(p.live(q))
	default:
		http.NotFound(w, r)
	}
}

type oneConn struct {
	c    chan net.Conn
	addr net.Addr
}

func (l oneConn) Accept() (net.Conn, error) {
	c, ok := <-l.c
	if !ok {
		return nil, net.ErrClosed
	}
	return c, nil
}
func (l oneConn) Close() error   { return nil }
func (l oneConn) Addr() net.Addr { return l.addr }

// plug connects p to the store, as if the PC had dialled.
func (p *fakePC) plug(t *testing.T) {
	p.plugIn(t, 0)
}

func (p *fakePC) plugIn(t *testing.T, slot int) {
	a, b := net.Pipe()
	l := oneConn{make(chan net.Conn, 1), a.LocalAddr()}
	l.c <- b
	srv := &httptest.Server{Listener: l, Config: &http.Server{Handler: p}}
	go srv.Config.Serve(l)
	t.Cleanup(func() { a.Close(); close(l.c) })
	vault.wire.set(slot, newVaultLine(a))
}

func linkedVault(t *testing.T) (*console, *fakePC) {
	c := vaultConsole(t)
	p := &fakePC{notes: map[string]string{}, at: map[string]int64{}}
	p.set("Home.md", "# Home\n\nSee [[Plan]] and [[Nowhere]].\n\n- [ ] one\n- [ ] two\n- [ ] \n")
	p.set("Plan.md", "Plan of the year\r\n- [ ] first\r\n- [x] second\r\n")
	p.set("Templates/Day.md", "# {{date:dddd D MMMM}}\n{{title}}\n")
	if err := vault.link("desk", make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	p.plug(t)
	vault.sync(true)
	if vault.err != "" || len(vault.notes) != 3 {
		t.Fatalf("err %q, %d notes", vault.err, len(vault.notes))
	}
	return c, p
}

func TestVaultChangesGoToThePC(t *testing.T) {
	_, p := linkedVault(t)
	do := func(o vaultOp) {
		t.Helper()
		if err := vault.change(o); err != nil {
			t.Fatal(err)
		}
	}
	// Without the PC: kept here, shown at once, there after a restart.
	vault.wire.hangUp()
	do(vaultOp{Path: "Plan.md", Kind: "lines", Line: 1, Old: "- [ ] first", New: "- [x] first"})
	do(vaultOp{Path: "Home.md", Kind: "end", New: "added"})
	if s, _, _ := vault.text("Plan.md"); !strings.Contains(s, "- [x] first") {
		t.Fatalf("not shown: %q", s)
	}
	changed := vault.changed
	vault = &vaultStore{changed: changed}
	if vault.secret() == nil || vault.waiting() != 2 {
		t.Fatalf("%d waiting after a restart", vault.waiting())
	}
	// Meanwhile the phone changed the same note: both stay, and its line ends.
	p.set("Plan.md", "New on the phone\r\nPlan of the year\r\n- [ ] first\r\n- [x] second\r\n")
	p.plug(t)
	vault.sync(false)
	if got, want := p.get("Plan.md"), "New on the phone\r\nPlan of the year\r\n- [x] first\r\n- [x] second\r\n"; got != want {
		t.Fatalf("got %q", got)
	}
	if got := p.get("Home.md"); !strings.HasSuffix(got, "- [ ] \nadded\n") && !strings.HasSuffix(got, "- [ ]\nadded\n") {
		t.Fatalf("got %q", got)
	}
	if vault.waiting() != 0 || vault.err != "" {
		t.Fatalf("%d waiting, %q", vault.waiting(), vault.err)
	}
	// Changed on the PC between the read and the save.
	once := false
	p.meet = func() {
		if !once {
			once = true
			p.set("Plan.md", "In between\n- [x] second\n")
		}
	}
	vault.mu.Lock()
	vault.opID++
	vault.ops = append(vault.ops, vaultOp{ID: vault.opID, Path: "Plan.md", Kind: "lines", Old: "- [x] second", New: "- [x] second, done"})
	vault.mu.Unlock()
	vault.sync(false)
	if got := p.get("Plan.md"); got != "In between\n- [x] second, done\n" {
		t.Fatalf("got %q, %q", got, vault.err)
	}
	p.meet = nil
	// Its place is gone: what was written goes into a note of its own, nothing is lost.
	vault.mu.Lock()
	vault.opID++
	vault.ops = append(vault.ops, vaultOp{ID: vault.opID, Path: "Plan.md", Kind: "lines", Old: "not there", New: "my words"})
	vault.mu.Unlock()
	vault.sync(false)
	found := false
	for k, s := range p.notes {
		found = found || strings.HasPrefix(k, "Plan (from the tablet ") && strings.Contains(s, "my words")
	}
	if !found || p.get("Plan.md") != "In between\n- [x] second, done\n" {
		t.Fatalf("%v", p.notes)
	}
	// Deleted on the PC: gone here.
	p.mu.Lock()
	delete(p.notes, "Home.md")
	p.mu.Unlock()
	vault.sync(false)
	if _, ok, _ := vault.text("Home.md"); ok {
		t.Fatal("still here")
	}
	// Nothing changed: nothing written.
	puts := p.puts
	vault.sync(false)
	if p.puts != puts {
		t.Fatal("saved again")
	}
}

func TestVaultToday(t *testing.T) {
	_, p := linkedVault(t)
	path, err := vault.today(time.Date(2027, 1, 2, 9, 5, 0, 0, time.UTC))
	if err != nil || path != "journal/2027-01-02.md" {
		t.Fatal(path, err)
	}
	waitFor(t, "it saved", func() bool { return p.get(path) != "" })
	if got := p.get(path); got != "# Saturday 2 January\n2027-01-02\n" {
		t.Fatalf("%q", got)
	}
	for f, want := range map[string]string{"": "2027-01-02", "YYYY/MM-MMMM/Do [of] MMM": "2027/01-January/2nd of Jan", "dddd HH:mm": "Saturday 09:05"} {
		if got := momentDate(f, time.Date(2027, 1, 2, 9, 5, 0, 0, time.UTC)); got != want {
			t.Errorf("%q: %q", f, got)
		}
	}
	if p, _ := vault.newNote("journal", `a/b: "c"?`); p != "journal/a b   c.md" {
		t.Errorf("%q", p)
	}
	if _, err := vault.newNote("", "../.."); err == nil {
		t.Error("a note without a name")
	}
}

func TestVaultDiff(t *testing.T) {
	for _, x := range [][2]string{{"a\nb\nc", "a\nB\nc"}, {"a\nb", "a\nb\nc"}, {"a\nb\nc", "a\nc"}, {"a\n\nb", "a\nnew\n\nb"}, {"a", "a\n"}, {"x\nx\nx", "x\nx"}, {"- [ ] ", "- [ ] go\n- [ ] "}, {"one\ntwo", "zero\none\ntwo"}} {
		note := "top\n" + x[0] + "\nbottom"
		got, ok := vaultDiff("n", 1, x[0], x[1]).apply(note, true)
		if want := "top\n" + x[1] + "\nbottom"; !ok || got != want {
			t.Errorf("%q to %q: %q", x[0], x[1], got)
		}
	}
}

func TestVaultMarkdown(t *testing.T) {
	text := "---\ntags: a\n---\n# Title\n\nSome **bold** [[Note|text]].\n\n> [!note]- Folded\n> inside\n> - [ ] task\n\n| a | b |\n|---|---|\n| 1 | [[x\\|y]] |\n\n```dataviewjs\ncode\n```\n![[pic.png|320]]\n<div>html</div>\n"
	bs := mdRead(text)
	d := mdLay(bs, 1200, &mdLayout{folded: func(string, bool) bool { return false }, pic: func(string, int) (*image.RGBA, bool) { return nil, true }, there: func(string) bool { return true }})
	var ticks, links, folds int
	for _, h := range d.hits {
		if h.tick > 0 {
			ticks++
			if l := strings.Split(text, "\n")[h.tick-1]; l != "> - [ ] task" {
				t.Errorf("ticks %q", l)
			}
		}
		if h.note != "" {
			links++
		}
		if h.fold != "" {
			folds++
		}
	}
	if ticks != 1 || links != 2 || folds != 1 || len(d.heads) != 1 || d.h < 300 {
		t.Errorf("%d ticks, %d links, %d folds, %d headings, %d high", ticks, links, folds, len(d.heads), d.h)
	}
	for in, want := range map[string]string{"- [ ] a": "- [x] a", "> 1. [x] b": "> 1. [ ] b"} {
		if got, ok := mdTick(in); !ok || got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	if _, ok := mdTick("plain [ ] text"); ok {
		t.Error("ticked a plain line")
	}
	// Whatever is in a note, reading it ends.
	for _, s := range []string{"", ">", "> > >", "[[", "![[", "**", "|", "| a |\n|-", "```", "---", "<div", "<table><tr><td>", "- - - x", "`", "[a](", "$$", "%%", "> [!", strings.Repeat("> ", 300) + "x", strings.Repeat("- ", 300), "\x00\xff"} {
		mdLay(mdRead(s), 1200, &mdLayout{folded: func(string, bool) bool { return false }, pic: func(string, int) (*image.RGBA, bool) { return nil, false }, there: func(string) bool { return false }})
	}
}

// tapVault taps the note's hit that want picks.
func tapNote(t *testing.T, c *console, want func(mdHit) bool) {
	t.Helper()
	n := c.vltTop()
	for _, h := range n.doc.hits {
		if want(h) {
			p := h.r.Min.Add(h.r.Max).Div(2).Add(image.Pt(0, c.vltDY(n)))
			c.tapAt = p
			c.tapID(c.page.hit(p.X, p.Y))
			return
		}
	}
	t.Fatal("not on the note")
}

func TestVaultTab(t *testing.T) {
	c, p := linkedVault(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	wait := func(what string, cond func() bool) {
		t.Helper()
		for range 300 {
			if cond() {
				return
			}
			drawMu.Unlock()
			time.Sleep(20 * time.Millisecond)
			drawMu.Lock()
		}
		t.Fatal("timed out: ", what)
	}
	c.booksTap("tab:browser")
	c.booksTap("brt:vault")
	if c.mode != modeVault {
		t.Fatal(c.mode)
	}
	// Search, typed.
	c.tapID("vlt:type:search")
	if !c.vltTyping() || !c.skb.visible {
		t.Fatal("not typing")
	}
	for _, k := range "year" {
		c.vltKey([]byte(string(k)))
	}
	wait("the search", func() bool { return len(c.vlt.hits) == 1 && c.vlt.hits[0].path == "Plan.md" })
	c.vltKey([]byte("\r"))
	if c.vltTyping() || c.skb.visible {
		t.Fatal("still typing")
	}
	// A note, its to-do, its link, back.
	c.vltOpen("Home.md", "")
	tapNote(t, c, func(h mdHit) bool { return h.tick == 6 })
	wait("the tick", func() bool { return strings.Contains(p.get("Home.md"), "- [ ] one\n- [x] two") })
	tapNote(t, c, func(h mdHit) bool { return h.note == "Plan" })
	if n := c.vltTop(); n.path != "Plan.md" || len(c.vlt.nav) != 2 {
		t.Fatal(n.path)
	}
	c.tapID("pb:back")
	if n := c.vltTop(); n == nil || n.path != "Home.md" {
		t.Fatal("not back")
	}
	// An empty to-do, tapped, is written in; return makes the next one.
	tapNote(t, c, func(h mdHit) bool { return h.edit > 0 })
	if c.vlt.ed == nil || !c.skb.visible {
		t.Fatal("no editor")
	}
	for _, k := range "buy milk\rcall" {
		c.vltKey([]byte(string(k)))
	}
	if got := c.vlt.ed.text(); got != "- [ ] buy milk\n- [ ] call" {
		t.Fatalf("%q", got)
	}
	// Another tab: saved, not lost.
	c.booksTap("brt:web")
	if c.vlt.ed != nil {
		t.Fatal("editor left open")
	}
	wait("the words", func() bool { return strings.Contains(p.get("Home.md"), "- [x] two\n- [ ] buy milk\n- [ ] call\n") })
	c.booksTap("brt:vault")
	if c.mode != modeVault || c.vltTop() == nil {
		t.Fatal("the note isn't open any more")
	}
	// A link to a note there isn't offers to make it.
	tapNote(t, c, func(h mdHit) bool { return h.note == "Nowhere" })
	if c.pb.menu == nil {
		t.Fatal("no menu")
	}
	c.pbMenuDrop()
	c.vltMake("", "Nowhere")
	wait("the note", func() bool { p.mu.Lock(); defer p.mu.Unlock(); _, ok := p.notes["Nowhere.md"]; return ok })
	c.vltEditDone(false)
	// A line held can be changed.
	c.vltHome()
	c.vltOpen("Plan.md", "")
	s := c.vltTop().doc.spots[0].r
	if !c.vltHold(s.Min.X+20, s.Min.Y+20+c.vltDY(c.vltTop())+c.barH) || c.pb.menu == nil {
		t.Fatal("no menu for the line")
	}
	c.pbMenuDrop()
	// The tab again: its top.
	c.booksTap("tab:browser")
	if len(c.vlt.nav) != 0 {
		t.Fatal("still open")
	}
}

func TestVaultEditorKeys(t *testing.T) {
	e := newVltEdit("n", "- a", 0)
	press := func(s string) {
		for _, k := range s {
			e.key([]byte(string(k)))
		}
	}
	press("b\rc\r\rend")
	if got := e.text(); got != "- ab\n- c\nend" {
		t.Fatalf("%q", got)
	}
	e = newVltEdit("n", "é1", 0)
	press("\x7f\x7f")
	if e.text() != "" {
		t.Fatalf("%q", e.text())
	}
	press("\x7f")
	press("todo")
	e.mark("- [ ] ")
	if e.text() != "- [ ] todo" {
		t.Fatalf("%q", e.text())
	}
	e.goBack()
	if e.text() != "todo" {
		t.Fatalf("undone: %q", e.text())
	}
	e = newVltEdit("n", strings.Repeat("long words ", 200), 0)
	for range 40 {
		e.goRow(e.place()-1, 200)
		e.key([]byte("\x1b[D"))
	}
	if e.cl != 0 || e.cc > len(e.lines[0]) {
		t.Fatal(e.cc)
	}
}

func TestVaultHelloIsLocal(t *testing.T) {
	w := httptest.NewRecorder()
	(&console{}).vaultConnect(w, httptest.NewRequest("GET", "/vault/connect", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatal(w.Code)
	}
	old := vaultDir
	vaultDir = t.TempDir()
	defer func() { vaultDir = old }()
	v := &vaultStore{}
	if err := v.link("x", make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(v.statePath()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatal(fi, err)
	}
	code := v.wire.pairCode()
	for range 5 {
		v.wire.wrongCode()
	}
	if v.wire.pairCode() == code || v.wire.pairKey() == nil {
		t.Fatal("the same code after five wrong ones")
	}
	v.wire.dropCode()
	if v.wire.pairKey() != nil {
		t.Fatal("a key without a code")
	}
}
