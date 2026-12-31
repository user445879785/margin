package main

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func livePNG(w, h int, c uint8) []byte {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range m.Pix {
		m.Pix[i] = c | 3
	}
	var b bytes.Buffer
	png.Encode(&b, m)
	return b.Bytes()
}

// TestVaultLiveBlocks: a block's picture comes, is kept, is tapped, and the note goes on under it.
func TestVaultLiveBlocks(t *testing.T) {
	c, pc := linkedVault(t)
	pc.set("Live.md", "---\ncssclasses:\n  - home\n---\n> [!goal1|full] Food\n> ```dataviewjs\n> block()\n> ```\n\n```dataviewjs\nnothing()\n```\n\nafter\n")
	taps := 0
	pc.live = func(q vaultLiveAsk) vaultLiveAnswer {
		a := vaultLiveAnswer{W: q.W, H: 300, Hash: "one", PNG: livePNG(q.W, 300, 40)}
		switch {
		case q.Do == "styles":
			a = vaultLiveAnswer{Styles: map[string]struct{ C, I string }{"goal1|full": {"10, 200, 30", "utensils"}}}
		case strings.HasPrefix(q.Code, "nothing"):
			a = vaultLiveAnswer{W: q.W}
		case q.Do == "tap" && q.Y < 100:
			a = vaultLiveAnswer{Open: "Plan"}
		case q.Do == "tap" && q.Y < 200:
			a = vaultLiveAnswer{Options: []string{"a", "b"}, On: 1}
		case q.Do == "tap":
			a = vaultLiveAnswer{Ask: "Weight", Value: "70"}
		case q.Do == "put":
			taps++
			a.Hash, a.PNG, a.H = "two", livePNG(q.W, 340, 90), 340
		case q.Have == "one":
			a.PNG = nil
		}
		return a
	}
	pc.plugIn(t, 2)
	vault.sync(true)
	drawMu.Lock()
	c.setMode(modeVault)
	c.vltOpen("Live.md", "")
	drawMu.Unlock()
	doc := func() (n *vltNav, hit mdHit) { // drawMu held
		n = c.vltTop()
		if n != nil && n.doc != nil {
			for _, h := range n.doc.hits {
				if h.live != "" {
					hit = h
				}
			}
		}
		return n, hit
	}
	waitFor(t, "the picture", func() bool { _, h := doc(); return h.r.Dy() == 300 })
	waitFor(t, "the block with nothing", func() bool {
		d := c.vltTop().doc
		return len(d.lives) == 2 && d.h < 700
	})
	waitFor(t, "the callout's colour", func() bool {
		k, ok, _ := vaultWeb.style("v1", "home", "goal1|full")
		return ok && k.icon == "utensils" && k.col.G == 200
	})
	pc.mu.Lock()
	if a := pc.asks[0]; a.Do == "" && (len(a.In) != 1 || a.In[0] != "goal1|full" || strings.TrimSpace(a.Code) != "block()") {
		t.Errorf("asked %+v", a)
	}
	pc.mu.Unlock()
	drawMu.Lock()
	n, h := doc()
	drawMu.Unlock()
	tap := func(y int) {
		drawMu.Lock()
		defer drawMu.Unlock()
		for _, a := range n.doc.lives {
			if a.Key == h.live {
				c.vltLiveDo(n, a, 50, y, "tap", nil)
			}
		}
	}
	tap(150)
	waitFor(t, "the menu", func() bool {
		return c.pb.menu != nil && len(c.pb.menu.items) == 2
	})
	drawMu.Lock()
	fn := c.pb.menu.items[0].fn
	c.pbMenuDrop()
	fn()
	drawMu.Unlock()
	waitFor(t, "the new picture", func() bool { _, h := doc(); return h.r.Dy() == 340 })
	tap(250)
	waitFor(t, "the field", func() bool { return c.vlt.typing && c.vlt.editing == "70" })
	drawMu.Lock()
	c.vltKey([]byte("5\r"))
	drawMu.Unlock()
	waitFor(t, "the value sent", func() bool {
		pc.mu.Lock()
		defer pc.mu.Unlock()
		a := pc.asks[len(pc.asks)-1]
		return taps == 2 && a.Do == "put" && a.Value == "705"
	})
	waitFor(t, "the note again", func() bool { n, _ := doc(); return n.kind == "note" })
	time.Sleep(100 * time.Millisecond)
	tap(20)
	waitFor(t, "the link", func() bool { return c.vltTop().path == "Plan.md" })

	// Without the PC, the kept picture shows.
	vault.wire.hangUp()
	drawMu.Lock()
	vaultWeb = newVaultLives()
	c.vltPop()
	drawMu.Unlock()
	waitFor(t, "the kept picture", func() bool { _, h := doc(); return h.r.Dy() == 340 })
	if len(pc.get("Live.md")) == 0 {
		t.Error("the note is gone")
	}
}

func TestVaultTodos(t *testing.T) {
	got := mdTodos("journal/2027-01-02 x.md", "- [ ] own\n```\n- [ ] code\n```\n> - **Fri** ^d20270105\n> \t- [ ] a\n> \t- [x] b\n> - [ ] c\n- [ ] due 📅 2027-02-03\n- [ ] \n- [-] off\ntext [ ] no\n")
	want := []string{"own 2027-01-02 false", "a 2027-01-05 false", "b 2027-01-05 true", "c 2027-01-02 false", "due 2027-02-03 false"}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i, g := range got {
		if s := g.text + " " + g.day + " " + map[bool]string{true: "true", false: "false"}[g.done]; s != want[i] {
			t.Errorf("%q, want %q", s, want[i])
		}
	}
}

// TestVaultHomeTasksCalendar draws the tab's own pages and ticks a to-do on one.
func TestVaultHomeTasksCalendar(t *testing.T) {
	c, pc := linkedVault(t)
	now := time.Now().In(displayZone)
	day := "journal/" + now.Format("2006-01-02") + ".md"
	pc.set(day, "- [ ] of today\n- [x] done\n")
	vault.sync(false)
	drawMu.Lock()
	defer drawMu.Unlock()
	c.setMode(modeVault)
	press := func(at func(b button) bool) {
		t.Helper()
		for _, b := range c.page.buttons {
			if strings.HasPrefix(b.id, "px:") && at(b) {
				c.tapAt = b.r.Min.Add(image.Pt(5, 5))
				c.vltTap(b.id)
				return
			}
		}
		t.Fatal("no such button")
	}
	vault.pin("Plan.md")
	for _, v := range []string{"home", "tasks", "calendar", "files"} {
		c.vltView(v)
		c.showPage()
		shot(t, c, "test-"+v)
	}
	if p := vault.pins(); len(p) != 1 || p[0] != "Plan.md" {
		t.Error("pins", p)
	}
	c.vltView("tasks")
	c.showPage()
	press(func(b button) bool { return b.r.Dx() == 88 && b.r.Dy() == 82 })
	if s, _, _ := vault.text(day); !strings.HasPrefix(s, "- [x] of today") {
		t.Errorf("not ticked: %q", s)
	}
	c.vltView("calendar")
	c.showPage()
	c.vlt.day = time.Date(2027, 1, 31, 12, 0, 0, 0, displayZone)
	c.showPage()
	press(func(b button) bool { return b.r.Dx() == 96 && b.r.Max.X > c.s.W-60 }) // the next month
	if c.vlt.day.Month() != time.February {
		t.Error("after January:", c.vlt.day)
	}
}

func TestVaultMove(t *testing.T) {
	c, pc := linkedVault(t)
	pc.set("a/Links.md", "[[Plan]] [[plan#x|the plan]] [[Home]] ![[Plan]]\n")
	vault.sync(false)
	drawMu.Lock()
	c.setMode(modeVault)
	drawMu.Unlock()
	vault.pin("Plan.md")
	if err := vault.move("Plan.md", "Big Plan.md"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the links", func() bool {
		return pc.get("a/Links.md") == "[[Big Plan]] [[Big Plan#x|the plan]] [[Home]] ![[Big Plan]]\n" && strings.Contains(pc.get("Home.md"), "[[Big Plan]] and [[Nowhere]]")
	})
	if s, ok, _ := vault.text("Big Plan.md"); !ok || !strings.Contains(s, "first") {
		t.Error("not here under its new name")
	}
	if _, ok, _ := vault.text("Plan.md"); ok || vault.pins()[0] != "Big Plan.md" {
		t.Error("still under its old name")
	}
	waitFor(t, "quiet", func() bool { return vault.waiting() == 0 })
	if err := vault.move("Big Plan.md", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := vault.text("Big Plan.md"); ok || len(vault.pins()) != 0 || pc.get("Big Plan.md") != "" {
		t.Error("not in the trash")
	}
}

// TestVaultLiveTap ticks through a live block in the PC's real browser, in a vault made for it:
// MARGIN_VAULT_PC, Windows' program.
func TestVaultLiveTap(t *testing.T) {
	if !strings.HasSuffix(os.Getenv("MARGIN_VAULT_PC"), ".exe") {
		t.Skip("needs Windows' program")
	}
	c := vaultConsole(t)
	icloud, err := os.MkdirTemp(os.Getenv("MARGIN_SHOTS"), "icloud")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(icloud)
	root := filepath.Join(icloud, "iCloud~md~obsidian", "Mine")
	os.MkdirAll(filepath.Join(root, ".obsidian"), 0o755)
	os.WriteFile(filepath.Join(root, "Day.md"), []byte("- [ ] milk\n\n```dataviewjs\ndv.taskList(dv.current().file.tasks, false)\n```\n"), 0o644)
	vaultPC(t, c, icloud)
	waitFor(t, "the note", func() bool { s, _, _ := vault.text("Day.md"); return s != "" })
	drawMu.Lock()
	c.setMode(modeVault)
	c.vltOpen("Day.md", "")
	drawMu.Unlock()
	var hit mdHit
	for range 900 { // the browser's first start here is slow
		time.Sleep(50 * time.Millisecond)
		drawMu.Lock()
		c.vltLiveKeep()
		if n := c.vltTop(); n.doc != nil {
			for _, h := range n.doc.hits {
				if h.live != "" {
					hit = h
				}
			}
		}
		drawMu.Unlock()
		if hit.live != "" {
			break
		}
	}
	if hit.live == "" {
		t.Fatalf("no picture came: %v %+v", vault.wire.has(2), vaultWeb.m)
	}
	drawMu.Lock()
	n := c.vltTop()
	c.vltLiveDo(n, n.doc.lives[0], 18, 30, "tap", nil)
	drawMu.Unlock()
	waitFor(t, "the tick on the PC", func() bool {
		b, _ := os.ReadFile(filepath.Join(root, "Day.md"))
		return strings.HasPrefix(string(b), "- [x] milk\n")
	})
	waitFor(t, "the tick here", func() bool { s, _, _ := vault.text("Day.md"); return strings.HasPrefix(s, "- [x] milk") })
	drawMu.Lock()
	c.showPage()
	shot(t, c, "test-live-tap")
	drawMu.Unlock()
}
