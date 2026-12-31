package main

import (
	"fmt"
	"image"
	"image/color"
	"slices"
	"strconv"
	"strings"
	"time"

	"margin-init/ui"
)

// The Obsidian tab, beside the web and Pinterest in Browser: the vaults of the PC's iCloud Drive
// (vault_store.go) as folders and recent notes, a note to read (vault_md.go, vault_doc.go), its
// to-dos to tick, its lines to change (vault_edit.go), a search, today's note.

type vltUI struct {
	view    string    // home, files, tasks, calendar
	day     time.Time // the calendar's
	nav     []*vltNav
	rootY   map[string]int
	typing  bool
	field   string // search, name
	editing string
	query   string
	hits    []vaultHit
	found   string // what hits is for
	gen     int    // of the search
	ed      *vltEdit
	folds   map[string]bool
	drawn   string // what the page shows (vltKeyNow)
	queued  bool
}

// vltNav is a page opened over the tab's own.
type vltNav struct {
	kind string // folder, note, name, outline, value
	path string
	y    int
	part int
	want string // a heading to open at
	line int    // or a line, 1 for the first

	hint, val, note string // value: the field's
	put             func(string)

	doc    *mdDoc
	docFor string
}

func (c *console) vltTyping() bool {
	return c.mode == modeVault && (c.vlt.typing || c.vlt.ed != nil)
}

func (c *console) vltTop() *vltNav {
	if n := len(c.vlt.nav); n > 0 {
		return c.vlt.nav[n-1]
	}
	return nil
}

func (c *console) vltPut(n *vltNav) {
	u := &c.vlt
	if t := c.vltTop(); t != nil {
		t.y = c.scrollY()
	} else {
		if u.rootY == nil {
			u.rootY = map[string]int{}
		}
		u.rootY[u.view] = c.scrollY()
	}
	c.pbMenuDrop()
	u.nav = append(u.nav, n)
	if len(u.nav) > 40 {
		u.nav = u.nav[1:]
	}
	c.setScroll(modeVault, 0)
}

func (c *console) vltPush(n *vltNav) {
	c.transition("push", image.Rectangle{}, func() {
		c.vltPut(n)
		c.showPage()
	})
}

func (c *console) vltDrop() {
	u := &c.vlt
	c.pbMenuDrop()
	if len(u.nav) > 0 {
		u.nav = u.nav[:len(u.nav)-1]
	}
	if t := c.vltTop(); t != nil {
		c.setScroll(modeVault, t.y)
	} else {
		c.setScroll(modeVault, u.rootY[u.view])
	}
}

func (c *console) vltPop() {
	c.transition("pop", image.Rectangle{}, func() {
		c.vltDrop()
		c.showPage()
	})
}

// vltHome closes what's open over the tab's own page.
func (c *console) vltHome() {
	c.vltLeft()
	if len(c.vlt.nav) == 0 {
		c.setScroll(modeVault, 0)
	}
	for len(c.vlt.nav) > 0 {
		c.vltDrop()
	}
}

// vltLeft tidies up as another tab opens: what was being written is saved.
func (c *console) vltLeft() {
	if c.vlt.typing {
		c.vltTyped(false)
	}
	if c.vlt.ed != nil {
		c.vltEditDone(true)
	}
	c.pbMenuDrop()
}

func (c *console) vltOpen(path, heading string) {
	vault.opened(path)
	c.vltPush(&vltNav{kind: "note", path: path, want: heading})
}

// vltOpenAt opens a note at a line of it.
func (c *console) vltOpenAt(path string, line int) {
	vault.opened(path)
	c.vltPush(&vltNav{kind: "note", path: path, line: line + 1})
}

// vltFollow opens what a link in a note names.
func (c *console) vltFollow(link string) {
	name, heading, _ := strings.Cut(link, "#")
	if t := c.vltTop(); name == "" && t != nil { // a heading of this note
		c.vltGoTo(t, heading)
		return
	}
	p, ok := vault.find(name)
	switch {
	case ok && strings.HasSuffix(strings.ToLower(p), ".md"):
		c.vltOpen(p, heading)
	case ok, strings.Contains(name[strings.LastIndex(name, "/")+1:], ".") && !strings.HasSuffix(name, ".univer"):
		c.toastMsg("That file opens on the PC")
	default:
		folder, title := vaultFolder(name), name[strings.LastIndex(name, "/")+1:]
		c.pbMenuOpen(c.pb.holdAt, 1, []pbMenuItem{{label: "No note called " + clip(pxf().sub, title, 500), head: true},
			{label: "Make It", icon: "plus", fn: func() { c.vltMake(folder, title) }}})
	}
}

func (c *console) vltMake(folder, name string) {
	p, err := vault.newNote(folder, name)
	if err != nil {
		c.toastMsg(err.Error())
		return
	}
	vault.opened(p)
	c.vltPut(&vltNav{kind: "note", path: p})
	c.vltEditEnd(p)
}

// vltGoTo shows heading of the note on n.
func (c *console) vltGoTo(n *vltNav, heading string) {
	if n.doc == nil {
		return
	}
	heading = heading[strings.LastIndex(heading, "#")+1:]
	for _, h := range n.doc.heads {
		if strings.EqualFold(strings.TrimSpace(h.text), strings.TrimSpace(heading)) {
			c.vltShow(n, h.y)
			return
		}
	}
}

func (c *console) vltShow(n *vltNav, y int) {
	n.part = n.doc.part(y)
	c.setScroll(modeVault, max(y-n.doc.cuts[n.part]-10, 0))
}

// --- keeping up ----------------------------------------------------------------------------------------

// vaultLoop keeps the notes in step with the PC: every few seconds while they're on the screen,
// else once a minute when something waits to be sent.
func (c *console) vaultLoop() {
	vault.changed = c.vaultChanged
	vltSweep()
	last := time.Time{}
	for {
		time.Sleep(time.Second)
		drawMu.Lock()
		on := c.mode == modeVault && c.screenOn && !c.locked
		drawMu.Unlock()
		if on { // the PC came or went, or the code on the screen is too old
			c.vaultChanged()
			drawMu.Lock()
			c.vltLiveKeep()
			drawMu.Unlock()
		}
		every := 8 * time.Second
		if !on {
			if every = time.Minute; vault.waiting() == 0 {
				continue
			}
		}
		if time.Since(last) >= every && vault.wire.online() {
			vault.sync(false)
			last = time.Now()
		}
	}
}

// vltKeyNow is what the page on the screen depends on, to draw it again only when that changed.
func (c *console) vltKeyNow() string {
	v := vault
	if v.secret() == nil {
		return "link|" + v.wire.pairCode() + "|" + sendAddress()
	}
	wait := v.waiting()
	vaultWeb.mu.Lock()
	live := vaultWeb.gen
	vaultWeb.mu.Unlock()
	line := v.wire.has(2)
	v.mu.Lock()
	defer v.mu.Unlock()
	if t := c.vltTop(); t != nil && t.kind == "note" {
		text, ok, bad := v.textLocked(t.path)
		return fmt.Sprint("note|", t.path, ok, bad, hash(text), v.links != nil && v.linkGen == v.gen, len(v.links[t.path]), live, line)
	}
	return fmt.Sprint("list|", v.gen, v.wire.online(), v.err, wait, time.Now().In(displayZone).Day())
}

// vaultChanged shows the page again when what it shows changed. Not called with drawMu held.
func (c *console) vaultChanged() {
	drawMu.Lock()
	defer drawMu.Unlock()
	c.vltRefresh(false)
}

func (c *console) vltRefresh(must bool) {
	u := &c.vlt
	if c.mode != modeVault || !c.screenOn || c.locked || c.alarm != "" || c.pinMode != "" || u.ed != nil || u.typing && u.field != "search" {
		return
	}
	if c.sc.drag || c.sc.gpuOn || c.sc.cpuOn || c.pb.menu != nil {
		if !u.queued {
			u.queued = true
			time.AfterFunc(400*time.Millisecond, func() {
				drawMu.Lock()
				defer drawMu.Unlock()
				u.queued = false
				c.vltRefresh(must)
			})
		}
		return
	}
	if must || c.vltKeyNow() != u.drawn {
		c.showPage()
	}
}

// --- taps and typing --------------------------------------------------------------------------------------

func (c *console) vltTap(id string) bool {
	if c.mode != modeVault {
		return false
	}
	u := &c.vlt
	if u.typing && id != "vlt:type:"+u.field {
		c.vltTyped(false)
	}
	if f, ok := strings.CutPrefix(id, "vlt:type:"); ok {
		if !u.typing || u.field != f {
			u.typing, u.field, c.fieldBack = true, f, 0
			u.editing = u.query
			if f == "name" {
				u.editing = ""
			}
			if t := c.vltTop(); f == "value" && t != nil {
				u.editing = t.val
			}
		}
		c.skb.visible = true
		c.showPage()
		return true
	}
	if id == "pb:back" {
		c.vltPop()
		return true
	}
	if fn := c.page.acts[id]; fn != nil {
		c.pb.holdAt = image.Rect(c.tapAt.X-20, c.tapAt.Y-20, c.tapAt.X+20, c.tapAt.Y+20)
		gen, menu := c.pageGen, c.pb.menu
		fn()
		if c.mode == modeVault && c.pageGen == gen && c.pb.menu == menu {
			c.showPage()
		}
		return true
	}
	return strings.HasPrefix(id, "px:") || strings.HasPrefix(id, "vlt:")
}

func (c *console) vltKey(b []byte) {
	u := &c.vlt
	if len(b) == 0 {
		return
	}
	if u.ed != nil {
		u.ed.key(b)
		c.vltEditDraw(false)
		c.s.Flush()
		return
	}
	if !u.typing {
		return
	}
	var done bool
	if u.editing, done = editLine(u.editing, &c.fieldBack, b, 160); done {
		c.vltTyped(true)
		if c.vlt.ed == nil {
			c.showPage()
		}
		return
	}
	c.fieldTyped()
	if u.field == "search" {
		c.vltSearch(u.editing, 300*time.Millisecond)
	}
}

// vltSearch looks for q away from the screen, and shows what it finds.
func (c *console) vltSearch(q string, wait time.Duration) {
	u := &c.vlt
	u.gen++
	gen := u.gen
	q = strings.TrimSpace(q)
	time.AfterFunc(wait, func() {
		drawMu.Lock()
		stale := gen != u.gen
		drawMu.Unlock()
		if stale {
			return
		}
		hits := vault.search(q, 60)
		drawMu.Lock()
		defer drawMu.Unlock()
		if gen == u.gen {
			u.query, u.hits, u.found = q, hits, q
			c.vltRefresh(true)
		}
	})
}

func (c *console) vltTyped(enter bool) {
	u := &c.vlt
	text := strings.TrimSpace(u.editing)
	u.typing, u.editing = false, ""
	c.skb.visible = false
	switch u.field {
	case "search":
		if u.query = text; text != u.found {
			c.vltSearch(text, 0)
		}
	case "name":
		if t := c.vltTop(); enter && text != "" && t != nil && t.kind == "name" {
			folder := t.path
			c.vltDrop()
			c.vltMake(folder, text)
		}
	case "value":
		if t := c.vltTop(); enter && t != nil && t.kind == "value" {
			c.vltDrop()
			t.put(text)
		}
	}
}

// vltHold: a finger held on a block of the note opens what can be done with it.
func (c *console) vltHold(x, y int) bool {
	n := c.vltTop()
	if n == nil || n.kind != "note" || n.doc == nil || c.vlt.ed != nil || c.page == nil || c.pageY(y) < c.page.header {
		return false
	}
	at := image.Pt(x, c.pageYAt(x, y)-c.vltDY(n))
	var best *mdSpot
	for i, s := range n.doc.spots {
		if at.In(s.r) && (best == nil || s.r.Dx()*s.r.Dy() < best.r.Dx()*best.r.Dy()) {
			best = &n.doc.spots[i]
		}
	}
	if best == nil {
		return false
	}
	text, _, _ := vault.text(n.path)
	ls := strings.Split(text, "\n")
	if best.to > len(ls) {
		return false
	}
	from, to := best.from, best.to
	old := strings.Join(ls[from:to], "\n")
	c.liftAt(x, y)
	vibrate(20)
	py := c.pageYAt(x, y)
	c.pb.holdAt = image.Rect(x-20, py-20, x+20, py+20)
	quote, item := mdLead(ls[to-1])
	if strings.Contains(item, "[") {
		item = item[:strings.Index(item, "[")] + "[ ] "
	}
	c.pbMenuOpen(c.pb.holdAt, 1, []pbMenuItem{
		{label: "Edit", icon: "pencil", fn: func() { c.vltEditStart(newVltEdit(n.path, old, from)) }},
		{label: "Add Below", icon: "plus", fn: func() {
			e := newVltEdit(n.path, old, from)
			e.lines = append(e.lines, quote+item)
			e.cl = len(e.lines) - 1
			e.cc = len(quote + item)
			e.wrapAll()
			c.vltEditStart(e)
		}},
		{label: "Take Out", icon: "trash-2", red: true, fn: func() {
			c.vltChange(vaultOp{Path: n.path, Kind: "lines", Line: from, Old: old, New: "\x00"})
		}},
	})
	return true
}

func (c *console) vltChange(o vaultOp) bool {
	if err := vault.change(o); err != nil {
		c.toastMsg("Couldn't save: " + shortErr(err))
		return false
	}
	return true
}

// vltTick ticks a to-do, drawing only its line.
func (c *console) vltTick(n *vltNav, line int) {
	text, _, _ := vault.text(n.path)
	ls := strings.Split(text, "\n")
	if line >= len(ls) {
		return
	}
	to, ok := mdTick(ls[line])
	if !ok || !c.vltChange(vaultOp{Path: n.path, Kind: "lines", Line: line, Old: ls[line], New: to}) {
		return
	}
	old := n.doc
	d := c.vltDoc(n)
	if old == nil || d.h != old.h || c.page == nil || c.pb.menu != nil {
		c.showPage()
		return
	}
	var r image.Rectangle
	for _, s := range d.spots {
		if s.from <= line && line < s.to && (r.Empty() || s.r.Dy() < r.Dy()) {
			r = s.r
		}
	}
	dy := c.vltDY(n)
	y0, y1 := max(r.Min.Y, d.cuts[n.part]), min(r.Max.Y, d.ends(n.part))
	if y1 <= y0 {
		c.showPage()
		return
	}
	ui.Fill(c.page.img, image.Rect(0, y0+dy, c.s.W, y1+dy), pxBlack)
	d.draw(c.page.img, y0, y1, dy)
	c.vlt.drawn = c.vltKeyNow()
	c.pageGen++
	c.pagePainted(y0+dy, y1+dy)
	c.blitPage()
	c.s.Flush()
}

// --- writing -----------------------------------------------------------------------------------------------

func (c *console) vltEditStart(e *vltEdit) {
	c.vlt.ed = e
	c.skb.visible = true
	c.showPage()
}

// vltEditEnd writes something new at the end of a note.
func (c *console) vltEditEnd(path string) {
	e := newVltEdit(path, "", 0)
	e.end = true
	c.vltEditStart(e)
}

func (c *console) vltEditDone(save bool) {
	e := c.vlt.ed
	if e == nil {
		return
	}
	if text := e.text(); save && text != e.old {
		o := vaultOp{Path: e.path, Kind: "end", New: strings.TrimRight(text, "\n ")}
		if !e.end {
			o = vaultDiff(e.path, e.line, e.old, text)
		}
		if (!e.end || strings.TrimSpace(text) != "") && !c.vltChange(o) {
			return // still there to copy, or to try again
		}
	}
	c.vlt.ed = nil
	c.skb.visible = false
}

func (c *console) vltEditPage() *page {
	e := c.vlt.ed
	p := c.pxWhole(c.viewH())
	f := p.f
	h := c.viewH()
	bottom := c.skb.y0 - c.barH
	const bar, tools = 104, 96
	apTextCenter(p.img, f.head, p.w/2, bar/2, pxWhite, clip(f.head, vaultTitle(e.path), p.w-520))
	p.text(f.sub, pageGutter, bar/2+11, obPurple, "Cancel")
	p.act(image.Rect(0, 0, 260, bar), func() {
		if e.text() == e.old {
			c.vltEditDone(false)
			return
		}
		c.pbMenuOpen(image.Rect(pageGutter, 20, pageGutter+100, bar-10), 1, []pbMenuItem{
			{label: "Throw Away What I Wrote", icon: "trash-2", red: true, fn: func() { c.vltEditDone(false) }},
			{label: "Keep Writing", icon: "pencil", fn: func() { c.showPage() }}})
	})
	dw := ui.TextWidth(f.subSemi, "Done") + 60
	r := image.Rect(p.w-pageGutter-dw, 18, p.w-pageGutter, bar-18)
	ui.RoundRect(p.img, r, r.Dy()/2, obPurple)
	apTextCenter(p.img, f.subSemi, (r.Min.X+r.Max.X)/2, bar/2, pxBlack, "Done")
	p.act(r.Inset(-18), func() { c.vltEditDone(true) })
	ui.Fill(p.img, image.Rect(0, bar-1, p.w, bar), pxLine)

	// What the keyboard hasn't, right above it.
	ty := bottom - tools
	ui.Fill(p.img, image.Rect(0, ty, p.w, ty+1), pxLine)
	type tool struct {
		icon, label string
		fn          func()
	}
	ts := []tool{{"circle-check", "", func() { e.mark("- [ ] ") }}, {"list", "", func() { e.mark("- ") }}, {"", "H", func() { e.mark("## ") }}, {"", "B", func() { e.around("**", "**") }},
		{"link-2", "", func() { e.around("[[", "]]") }}, {"chevron-right", "", func() { e.shift(true) }}, {"chevron-left", "", func() { e.shift(false) }},
		{"undo-2", "", func() { e.goBack(); e.follow() }}, {"arrow-up", "", func() { e.page(-1) }}, {"arrow-down", "", func() { e.page(1) }}}
	tw := (p.w - 2*pageGutter) / len(ts)
	for i, t := range ts {
		cx := pageGutter + i*tw + tw/2
		ui.RoundRect(p.img, image.Rect(cx-tw/2+5, ty+14, cx+tw/2-5, ty+tools-10), 18, pxPill)
		if t.icon != "" {
			lucideIcon(p.img, t.icon, cx, ty+tools/2+2, 34, pxWhite)
		} else {
			apTextCenter(p.img, f.subSemi, cx, ty+tools/2+2, pxWhite, t.label)
		}
		p.act(image.Rect(cx-tw/2, ty, cx+tw/2, ty+tools), func() {
			t.fn()
			c.vltEditDraw(false)
			c.s.Flush()
			c.pageGen++ // drawn
		})
	}
	area := image.Rect(pageGutter, c.barH+bar+16, p.w-pageGutter, c.barH+ty-8)
	if area != e.area {
		e.area, e.lh = area, pxLH(f.sub)+4
		e.wrapAll()
	}
	e.follow()
	p.act(image.Rect(0, bar, p.w, ty), func() {
		row := (c.tapAt.Y + c.barH - e.area.Min.Y) / e.lh
		e.goRow(e.top+max(row, 0), c.tapAt.X-e.area.Min.X)
		if !c.skb.visible {
			c.skb.visible = true
			c.showPage()
			return
		}
		c.vltEditDraw(false)
		c.s.Flush()
		c.pageGen++
	})
	if h < p.img.Rect.Dy() {
		p.img = p.img.SubImage(image.Rect(0, 0, p.w, h)).(*image.RGBA)
	}
	return p.page
}

// --- the pages ------------------------------------------------------------------------------------------------

func (c *console) vltPage() *page {
	if vault.changed == nil {
		vault.changed = c.vaultChanged
	}
	c.vlt.drawn = c.vltKeyNow()
	p := c.vltPageOf()
	if c.pb.menu != nil {
		p = c.pbMenuOver(p)
	}
	return p
}

func (c *console) vltPageOf() *page {
	if vault.secret() == nil {
		return c.vltLinkPage()
	}
	if c.vlt.ed != nil {
		return c.vltEditPage()
	}
	if n := c.vltTop(); n != nil {
		switch n.kind {
		case "note":
			return c.vltNotePage(n)
		case "folder":
			return c.vltFolderPage(n)
		case "name":
			return c.vltNamePage(n)
		case "value":
			return c.vltValuePage(n)
		case "outline":
			return c.vltOutlinePage(n)
		}
	}
	return c.vltHomePage()
}

func (c *console) vltPx(h int) *pxPage { return c.px("brt:vault", h) }

// vltLinkPage says how to link the PC, with the code to type there.
func (c *console) vltLinkPage() *page {
	p := c.vltPx(1500)
	f := p.f
	p.y += 50
	lucideIcon(p.img, "book-open", p.w/2, p.y+50, 100, obPurple)
	p.y += 130
	p.y = pxLinesCenter(p.img, f.title, "Your Obsidian vault, from the PC's iCloud", p.w/2, p.y, p.w-200, 2, pxWhite) + 14
	p.y = pxLinesCenter(p.img, f.sub, "The PC reads the vault in its iCloud Drive and shares it with this tablet over Wi-Fi.", p.w/2, p.y, p.w-260, 3, pxGrey) + 50
	code := vault.wire.pairCode()
	for i, s := range []string{"On the PC, open the Margin folder and double-click vault.cmd", "Type this code there:"} {
		cy := p.y + 26
		ui.Circle(p.img, pageGutter+90, cy, 27, obPurple)
		apTextCenter(p.img, f.subSemi, pageGutter+90, cy, pxBlack, strconv.Itoa(i+1))
		p.y = max(pxLines(p.img, f.sub, s, pageGutter+146, p.y+6, p.w-2*pageGutter-200, 0, pxWhite), p.y+56) + 28
	}
	r := image.Rect(p.w/2-330, p.y+6, p.w/2+330, p.y+156)
	ui.RoundRect(p.img, r, 30, pxCard)
	pxRim(p.img, r, 30, 2, obPurple, 0.6)
	apTextCenter(p.img, mdMonoFace(74), p.w/2, p.y+81, pxWhite, code[:4]+" "+code[4:])
	p.y += 200
	if ip := sendAddress(); ip != "" {
		p.y = pxLinesCenter(p.img, f.cap, "This tablet's address: "+ip, p.w/2, p.y, p.w-200, 1, pxGrey) + 8
	} else {
		p.y = pxLinesCenter(p.img, f.cap, "Wi-Fi is off: turn it on in Settings first.", p.w/2, p.y, p.w-200, 1, pxOrange) + 8
	}
	pxLinesCenter(p.img, f.cap, "Notes are kept here too, to read without the PC.", p.w/2, p.y, p.w-200, 2, pxDim)
	p.y += 50
	return p.done()
}

// vltField is a text field typed into in place.
func (p *pxPage) vltField(id, placeholder, value string, r image.Rectangle, search bool) {
	c, u := p.c, &p.c.vlt
	ui.RoundRect(p.img, r, 24, pxPill)
	x := r.Min.X + 28
	if search {
		iconMagnifier(p.img, r.Min.X+42, (r.Min.Y+r.Max.Y)/2, pxGrey)
		x += 48
	}
	on := u.typing && u.field == id
	if on {
		c.inField = inlineField{mode: c.mode, field: id, r: r, x: x, header: p.header, dark: true, plain: !search}
	}
	face := apple().body
	text, col := value, pxWhite
	switch {
	case on:
		text = withCursor(u.editing, c.fieldBack)
	case text == "":
		text, col = placeholder, pxGrey
	case search:
		ui.Circle(p.img, r.Max.X-46, (r.Min.Y+r.Max.Y)/2, 17, pxDim)
		lucideIcon(p.img, "x", r.Max.X-46, (r.Min.Y+r.Max.Y)/2, 20, pxBlack)
		p.act(image.Rect(r.Max.X-90, r.Min.Y, r.Max.X, r.Max.Y), func() {
			u.gen++
			u.query, u.hits, u.found = "", nil, ""
		})
	}
	for text != "" && ui.TextWidth(face, text) > r.Max.X-x-60 {
		text = string([]rune(text)[1:])
	}
	p.text(face, x, (r.Min.Y+r.Max.Y)/2+12, col, text)
	p.buttons = append(p.buttons, button{"vlt:type:" + id, r})
}

type vltRow struct {
	icon        string
	label, sub  string
	value       string
	col         color.RGBA
	opens, bold bool
	fn          func()
}

// vltRows is a rounded card of lines, a second line under those that have one.
func (p *pxPage) vltRows(rows []vltRow) {
	f := p.f
	h := 0
	for _, r := range rows {
		h += 92
		if r.sub != "" {
			h += 34
		}
	}
	if h == 0 {
		return
	}
	p.need(h + 40)
	x, w := pageGutter, p.w-2*pageGutter
	ui.RoundRect(p.img, image.Rect(x, p.y, x+w, p.y+h), 24, pxCard)
	for i, it := range rows {
		rh := 92
		if it.sub != "" {
			rh += 34
		}
		r := image.Rect(x, p.y, x+w, p.y+rh)
		cy := p.y + 46
		if i > 0 {
			ui.Fill(p.img, image.Rect(x+86, r.Min.Y, x+w, r.Min.Y+1), pxLine)
		}
		col := it.col
		if col.A == 0 {
			col = pxGrey
		}
		lucideIcon(p.img, it.icon, x+48, (r.Min.Y+r.Max.Y)/2, 36, col)
		right := r.Max.X - 30
		if it.opens {
			iconChevronRight(p.img, right-14, (r.Min.Y+r.Max.Y)/2, pxDim)
			right -= 40
		}
		if it.value != "" {
			apTextRight(p.img, f.foot, right, cy+10, pxGrey, it.value)
			right -= ui.TextWidth(f.foot, it.value) + 24
		}
		p.text(f.sub, x+90, cy+11, pxWhite, clip(f.sub, it.label, right-x-90))
		if it.sub != "" {
			p.text(f.cap, x+90, cy+48, pxGrey, clip(f.cap, it.sub, w-130))
		}
		p.act(r, it.fn)
		p.y += rh
	}
}

func vltWhen(ms int64) string {
	if ms == 0 {
		return ""
	}
	t, now := time.UnixMilli(ms).In(displayZone), time.Now().In(displayZone)
	switch {
	case t.Format("2006-01-02") == now.Format("2006-01-02"):
		return t.Format("15:04")
	case t.Year() == now.Year():
		return t.Format("2 Jan")
	}
	return t.Format("2 Jan 2006")
}

func (c *console) vltHomePage() *page {
	u, v := &c.vlt, vault
	if u.view == "" {
		u.view = "home"
	}
	cur, all := v.info()
	p := c.vltPx(1600)
	name := cur.Name
	if name == "" {
		name = "Vaults"
	}
	pill := func(id, label, view string) pxPillItem {
		return pxPillItem{id: id, label: label, on: u.view == view && u.query == "", fn: func(image.Rectangle) {
			c.vltView(view)
		}}
	}
	p.pills("vlt:views", []pxPillItem{pill("vlt:home", "Home", "home"), pill("vlt:files", "Files", "files"), pill("vlt:tasks", "Tasks", "tasks"), pill("vlt:calendar", "Calendar", "calendar"),
		{id: "vlt:new", icon: "plus", fn: func(image.Rectangle) { c.vltPush(&vltNav{kind: "name"}); c.vltTap("vlt:type:name") }},
		{id: "vlt:vault", label: name, icon: "chevron-down", fn: func(r image.Rectangle) { c.vltVaults(r, cur, all) }}})
	p.y += 22
	p.vltField("search", "Search "+name, u.query, image.Rect(pageGutter, p.y, p.w-pageGutter, p.y+84), true)
	p.y += 100
	c.vltStatus(p, cur)
	p.y += 14
	notes, dirs := v.all()
	switch {
	case u.query != "" || u.typing && u.field == "search" && u.found != "":
		var rows []vltRow
		for _, h := range u.hits {
			sub := h.line
			if sub == "" {
				sub = vaultFolder(h.path)
			}
			rows = append(rows, vltRow{icon: "file-text", label: vaultTitle(h.path), sub: sub, col: obPurple, fn: func() {
				if h.at > 0 {
					c.vltOpenAt(h.path, h.at-1)
					return
				}
				c.vltOpen(h.path, "")
			}})
		}
		if len(rows) == 0 && u.found == u.query {
			p.empty("search", "Nothing Found", "No note has all of those words.", "", nil)
			break
		}
		p.vltRows(rows)
	case len(notes) == 0:
		if v.wire.online() && v.syncedAt().IsZero() {
			p.loading(400)
			break
		}
		p.empty("book-open", "No Notes Yet", "This vault is empty, or the PC hasn't sent it yet.", "", nil)
	case u.view == "home":
		p.vltHome(notes)
	case u.view == "tasks":
		p.vltTasks()
	case u.view == "calendar":
		p.vltCalendar()
	default:
		p.vltFiles("", notes, dirs)
	}
	return p.done()
}

func (v *vaultStore) syncedAt() time.Time {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.synced
}

// vltStatus is the line that says whether the PC is there.
func (c *console) vltStatus(p *pxPage, cur vaultInfo) {
	v := vault
	n := v.waiting()
	v.mu.Lock()
	pc, bad := v.st.PC, v.err
	v.mu.Unlock()
	col, s := pxGreen, dotted("Connected to "+pc, cur.Where)
	switch {
	case !v.wire.online():
		col, s = pxOrange, "The PC isn't connected: is vault.cmd running there?"
		if n > 0 {
			s = pinCount(n, "changed note") + " waiting for the PC (vault.cmd)"
		}
	case bad != "":
		col, s = pxRed, bad
	case n > 0:
		s = "Saving " + pinCount(n, "note") + "..."
	}
	ui.Circle(p.img, pageGutter+16, p.y+18, 7, col)
	p.text(p.f.cap, pageGutter+36, p.y+27, pxGrey, clip(p.f.cap, s, p.w-2*pageGutter-50))
	p.y += 40
}

func (c *console) vltVaults(r image.Rectangle, cur vaultInfo, all []vaultInfo) {
	items := []pbMenuItem{{label: "Vaults in iCloud Drive", head: true}}
	for _, i := range all {
		label := fmt.Sprintf("%s  (%s)", i.Name, pinCount(i.Notes, "note"))
		if n := 0; true { // two of the same name: where they are
			for _, o := range all {
				if o.Name == i.Name {
					n++
				}
			}
			if n > 1 {
				label = fmt.Sprintf("%s  (%s, %s)", i.Name, i.Where, pinCount(i.Notes, "note"))
			}
		}
		items = append(items, pbMenuItem{label: label, on: i.ID == cur.ID, icon: "book-open", fn: func() {
			u := &c.vlt
			u.query, u.hits, u.found = "", nil, ""
			u.gen++
			vault.open(i.ID)
			c.setScroll(modeVault, 0)
			c.showPage()
		}})
	}
	items = append(items, pbMenuItem{label: "Unlink the PC", icon: "x", red: true, fn: func() {
		vault.unlink()
		c.showPage()
	}})
	c.pbMenuOpen(r, 1, items)
}

func (c *console) vltToday() { c.vltDay(time.Now().In(displayZone)) }

// vltDay opens a day's note, made when there's none.
func (c *console) vltDay(day time.Time) {
	if vault.syncedAt().IsZero() {
		c.toastMsg("The notes aren't here yet")
		return
	}
	p, err := vault.today(day)
	if err != nil {
		c.toastMsg("Couldn't make the day's note: " + shortErr(err))
		return
	}
	c.vltOpen(p, "")
}

// vltFiles lists a folder: its folders, then its notes, by name.
func (p *pxPage) vltFiles(folder string, notes []vaultFile, dirs []string) {
	c := p.c
	count := map[string]int{}
	for _, f := range notes {
		for d := vaultFolder(f.Path); d != ""; d = vaultFolder(d) {
			count[d]++
		}
	}
	var rows []vltRow
	for _, d := range dirs {
		if vaultFolder(d) == folder && count[d] > 0 {
			rows = append(rows, vltRow{icon: "folder-open", label: d[strings.LastIndex(d, "/")+1:], value: strconv.Itoa(count[d]), col: obPurple, opens: true,
				fn: func() { c.vltPush(&vltNav{kind: "folder", path: d}) }})
		}
	}
	slices.SortStableFunc(rows, func(a, b vltRow) int { return strings.Compare(strings.ToLower(a.label), strings.ToLower(b.label)) })
	var in []vaultFile
	for _, f := range notes {
		if vaultFolder(f.Path) == folder {
			in = append(in, f)
		}
	}
	slices.SortStableFunc(in, func(a, b vaultFile) int {
		x, y := strings.ToLower(vaultTitle(a.Path)), strings.ToLower(vaultTitle(b.Path))
		if dated(x) && dated(y) { // daily notes: the last one first
			return strings.Compare(y, x)
		}
		return strings.Compare(x, y)
	})
	for i, f := range in {
		if i == 300 {
			break
		}
		rows = append(rows, vltRow{icon: "file-text", label: vaultTitle(f.Path), value: vltWhen(f.Mtime), fn: func() { c.vltOpen(f.Path, "") }})
	}
	p.vltRows(rows)
	if len(in) > 300 {
		p.y += 12
		p.note("The first 300 are here. Search finds the others.")
	}
}

func dated(s string) bool {
	_, err := time.Parse("2006-01-02", s[:min(len(s), 10)])
	return err == nil
}

func (c *console) vltFolderPage(n *vltNav) *page {
	p := c.vltPx(1600)
	p.nav(n.path[strings.LastIndex(n.path, "/")+1:])
	p.vltCorner("plus", func(image.Rectangle) { c.vltPush(&vltNav{kind: "name", path: n.path}); c.vltTap("vlt:type:name") })
	notes, dirs := vault.all()
	p.y += 10
	p.vltFiles(n.path, notes, dirs)
	return p.done()
}

// vltCorner is a round button at the right of an opened page's bar.
func (p *pxPage) vltCorner(icon string, fn func(r image.Rectangle)) {
	cy := p.y - 92 + 34
	cx := p.w - pageGutter - 38
	r := image.Rect(cx-38, cy-38, cx+38, cy+38)
	ui.RoundRect(p.img, r, 38, pxCard)
	lucideIcon(p.img, icon, cx, cy, 34, pxWhite)
	p.act(r.Inset(-14), func() { fn(r) })
}

func (c *console) vltNamePage(n *vltNav) *page {
	p := c.vltPx(900)
	p.nav("New Note")
	where := n.path
	if where == "" {
		where = "the vault's top folder"
	}
	p.y += 20
	p.vltField("name", "Its name", "", image.Rect(pageGutter, p.y, p.w-pageGutter, p.y+92), false)
	p.y += 112
	p.note("It goes in " + where + ". Press return to begin writing.")
	return p.done()
}

func (c *console) vltOutlinePage(n *vltNav) *page {
	p := c.vltPx(1200)
	p.nav("Outline")
	p.y += 10
	var on *vltNav
	if k := len(c.vlt.nav); k > 1 {
		on = c.vlt.nav[k-2]
	}
	if on == nil || on.doc == nil {
		return p.done()
	}
	for _, h := range on.doc.heads[:min(len(on.doc.heads), 120)] {
		p.need(90)
		x := pageGutter + 20 + (h.level-1)*36
		face, col := p.f.sub, rgb(0xd0d0d5)
		if h.level < 3 {
			face, col = p.f.subSemi, pxWhite
		}
		p.text(face, x, p.y+50, col, clip(face, h.text, p.w-x-pageGutter))
		p.act(image.Rect(0, p.y, p.w, p.y+78), func() {
			c.vltDrop()
			c.vltShow(on, h.y)
		})
		p.y += 78
	}
	return p.done()
}

// vltDoc is the note on n laid out, as it is now.
func (c *console) vltDoc(n *vltNav) *mdDoc {
	text, _, _ := vault.text(n.path)
	u := &c.vlt
	if u.folds == nil {
		u.folds = map[string]bool{}
	}
	cur, _ := vault.info()
	classes, same, kinds := mdClasses(text), map[string]int{}, []string(nil)
	n.doc = mdLay(mdRead(text), c.s.W, &mdLayout{
		live: func(code string, w int, in []string) (vaultLiveAsk, vaultLive) {
			a := liveAsk(cur.ID, n.path, code, w, in, same)
			return a, vaultWeb.look(a)
		},
		style: func(kind string) (mdCallout, bool) {
			k, ok, asked := vaultWeb.style(cur.ID, classes, kind)
			if !asked && !slices.Contains(kinds, kind) {
				kinds = append(kinds, kind)
			}
			return k, ok
		},
		folded: func(key string, def bool) bool {
			if v, ok := u.folds[n.path+"|"+key]; ok {
				return v
			}
			return def
		},
		pic: func(name string, w int) (*image.RGBA, bool) {
			p, ok := vault.find(name)
			if !ok || !mdIsPicture(p) {
				return nil, false
			}
			return vaultPics.get(vault, p, w, func() {
				drawMu.Lock()
				defer drawMu.Unlock()
				if c.vltTop() == n {
					c.vltRefresh(true)
				}
			}), true
		},
		there: vaultThere(),
	})
	if len(kinds) > 0 {
		vaultWeb.askStyles(cur.ID, n.path, classes, kinds)
	}
	if c.vltTop() == n {
		c.vltLiveKeep()
	}
	return n.doc
}

// vaultThere tells which links lead somewhere, looking the names up once.
func vaultThere() func(string) bool {
	vault.mu.Lock()
	find := vaultFinder(vault.names())
	vault.mu.Unlock()
	return func(link string) bool {
		name, _, _ := strings.Cut(link, "#")
		_, ok := find(name)
		return ok || name == ""
	}
}

const vltNoteTop = marginTabsH + 16 + 92 + 14 // where a note begins on its page

// vltDY is how much lower the note is on the page than in its layout.
func (c *console) vltDY(n *vltNav) int {
	y := vltNoteTop - n.doc.cuts[min(n.part, len(n.doc.cuts)-1)]
	if n.part > 0 {
		y += 110
	}
	return y
}

func (c *console) vltNotePage(n *vltNav) *page {
	text, there, bad := vault.text(n.path)
	if !there || bad || strings.TrimSpace(text) == "" {
		p := c.vltPx(1200)
		p.nav(vaultTitle(n.path))
		n.doc = nil
		switch {
		case bad:
			p.empty("monitor", "Only on the PC", "This one is a big sheet or data file: it opens in Obsidian on the PC.", "", nil)
		case !there:
			p.empty("hourglass", "Not Here Yet", "The note comes when the PC is connected. If it was deleted there, it's gone from here too.", "", nil)
		default:
			p.empty("pencil", "An Empty Note", "", "Write", func() { c.vltEditEnd(n.path) })
		}
		return p.done()
	}
	d := c.vltDoc(n)
	if n.want != "" {
		w := n.want
		n.want = ""
		c.vltGoTo(n, w)
	}
	if n.line > 0 {
		var at *mdSpot
		for i, s := range d.spots {
			if s.from < n.line && n.line <= s.to && (at == nil || s.r.Dy() < at.r.Dy()) {
				at = &d.spots[i]
			}
		}
		if at != nil && at.r.Min.Y > c.viewH()/2 {
			c.vltShow(n, at.r.Min.Y-300)
		}
		n.line = 0
	}
	n.part = min(n.part, len(d.cuts)-1)
	y0, y1 := d.cuts[n.part], d.ends(n.part)
	last := n.part == len(d.cuts)-1
	var from []string
	if last {
		from, _ = vault.linksTo(n.path)
	}
	p := c.vltPx(vltNoteTop + y1 - y0 + 700 + 92*min(len(from), 12))
	p.nav(vaultTitle(n.path))
	p.vltCorner("ellipsis", func(r image.Rectangle) { c.vltNoteMenu(n, r) })
	p.y = vltNoteTop
	go1 := func(part, y int) func() {
		return func() {
			n.part = part
			c.setScroll(modeVault, y)
		}
	}
	if n.part > 0 {
		p.button("Earlier in This Note", p.w/2, pxPill, pxWhite, go1(n.part-1, 1<<20))
		p.y = vltNoteTop + 110
	}
	dy := c.vltDY(n)
	d.draw(p.img, y0, y1, dy)
	for _, h := range d.hits {
		if h.r.Max.Y <= y0 || h.r.Min.Y >= y1 {
			continue
		}
		p.act(h.r.Add(image.Pt(0, dy)), func() {
			switch {
			case h.live != "":
				for _, a := range d.lives {
					if a.Key == h.live {
						c.vltLiveDo(n, a, c.tapAt.X-h.r.Min.X, c.tapAt.Y-dy-h.r.Min.Y, "tap", nil)
					}
				}
			case h.tick > 0:
				c.vltTick(n, h.tick-1)
				c.pageGen++ // drawn
			case h.edit > 0:
				if ls := strings.Split(text, "\n"); h.edit <= len(ls) {
					c.vltEditStart(newVltEdit(n.path, ls[h.edit-1], h.edit-1))
				}
			case h.fold != "":
				key := n.path + "|" + h.fold
				def := false
				if v, ok := c.vlt.folds[key]; ok {
					def = v
				} else {
					def = c.vltFoldDef(n, h.fold)
				}
				c.vlt.folds[key] = !def
			case h.web != "":
				if strings.HasPrefix(h.web, "http") {
					c.setMode(modeBrowser)
					c.brGo(h.web)
					c.showPage()
				}
			default:
				c.vltFollow(h.note)
			}
		})
	}
	p.y = y1 + dy + 40
	if !last {
		p.button("Go On Reading", p.w/2, obPurple, pxBlack, go1(n.part+1, 0))
		return p.done()
	}
	if len(from) > 0 {
		p.groupHeader(pinCount(len(from), "note") + " linking here")
		var rows []vltRow
		for _, f := range from[:min(len(from), 12)] {
			rows = append(rows, vltRow{icon: "link-2", label: vaultTitle(f), col: obPurple, fn: func() { c.vltOpen(f, "") }})
		}
		p.vltRows(rows)
	}
	return p.done()
}

// vltFoldDef: whether the note itself has that callout folded.
func (c *console) vltFoldDef(n *vltNav, key string) bool {
	text, _, _ := vault.text(n.path)
	var look func(bs []*mdBlock) (bool, bool)
	look = func(bs []*mdBlock) (bool, bool) {
		for _, b := range bs {
			if b.folds && strconv.Itoa(b.from)+":"+b.text == key {
				return b.fold, true
			}
			if v, ok := look(b.kids); ok {
				return v, true
			}
		}
		return false, false
	}
	v, _ := look(mdRead(text))
	return v
}

func (c *console) vltNoteMenu(n *vltNav, r image.Rectangle) {
	pin := "Pin to Home"
	if slices.Contains(vault.pins(), n.path) {
		pin = "Take Off Home"
	}
	items := []pbMenuItem{{label: "Add to the End", icon: "plus", fn: func() { c.vltEditEnd(n.path) }},
		{label: "Edit the Whole Note", icon: "pencil", fn: func() {
			text, _, _ := vault.text(n.path)
			e := newVltEdit(n.path, text, 0)
			e.cl, e.cc = 0, 0
			c.vltEditStart(e)
		}},
	}
	if n.doc != nil && len(n.doc.heads) > 1 {
		items = append(items, pbMenuItem{label: "Outline", icon: "list", fn: func() { c.vltPush(&vltNav{kind: "outline"}) }})
	}
	items = append(items, pbMenuItem{label: pin, icon: "flag", fn: func() { vault.pin(n.path); c.showPage() }},
		pbMenuItem{label: "Rename", icon: "tag", fn: func() { c.vltRename(n) }},
		pbMenuItem{label: "Move to Trash", icon: "trash-2", red: true, fn: func() { c.vltTrash(n, r) }})
	c.pbMenuOpen(r, 1, items)
}
