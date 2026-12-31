package main

import (
	"errors"
	"fmt"
	"image"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"margin-init/ui"
)

// The Obsidian tab's own pages over the vault: Home (today, the pinned notes, the last ones),
// Tasks (what's still to do in every note) and Calendar (the daily notes); and what's done to a
// whole note: pinned, given another name, put in the vault's trash.

// --- to-dos ------------------------------------------------------------------------------------------------

type vaultTodo struct {
	path string
	line int
	raw  string // the line, to change exactly that one
	text string
	done bool
	day  string // 2026-12-31, when it's for a day
	when string // said beside it
}

var (
	todoDayRE = regexp.MustCompile(`\^d(\d{4})-?(\d{2})-?(\d{2})\s*$`)
	todoDueRE = regexp.MustCompile(`📅\s*(\d{4}-\d{2}-\d{2})`)
)

// mdTodos is the to-dos of a note. One is for a day when it says so (📅), when it's under a line
// named after it (^d20261231), or when the note is that day's.
func mdTodos(path, text string) []vaultTodo {
	var out []vaultTodo
	own := ""
	if t := vaultTitle(path); dated(t) {
		own = t[:10]
	}
	under, depth, code := "", 0, false
	for i, l := range strings.Split(text, "\n") {
		quote := strings.TrimLeft(l, "> ")
		if strings.HasPrefix(strings.TrimSpace(quote), "```") {
			code = !code
			continue
		}
		if code {
			continue
		}
		_, item, _ := strings.Cut(l, ">")
		if !strings.HasPrefix(l, ">") {
			item = l
		}
		in := mdIndent(item[:len(item)-len(strings.TrimLeft(item, " \t"))])
		if m := todoDayRE.FindStringSubmatch(l); m != nil {
			under, depth = m[1]+"-"+m[2]+"-"+m[3], in
		} else if strings.TrimSpace(quote) != "" && in <= depth {
			under = ""
		}
		if !strings.Contains(quote, "[") {
			continue
		}
		m := mdItemRE.FindStringSubmatch(strings.TrimLeft(quote, " \t"))
		if m == nil {
			continue
		}
		t := mdTaskRE.FindStringSubmatch(m[3])
		if t == nil || t[1] == "-" || strings.TrimSpace(t[2]) == "" { // called off, or nothing written yet
			continue
		}
		d := vaultTodo{path: path, line: i, raw: l, text: mdPlain(l), done: t[1] != " ", day: own}
		if under != "" {
			d.day = under
		}
		if m := todoDueRE.FindStringSubmatch(l); m != nil {
			d.day, d.text = m[1], strings.TrimSpace(mdPlain(todoDueRE.ReplaceAllString(l, "")))
		}
		out = append(out, d)
	}
	return out
}

type vaultTodosOf struct {
	text  string
	todos []vaultTodo
}

// todos is every note's to-dos, the notes changed last first.
func (v *vaultStore) todos() []vaultTodo {
	cur, _ := v.info()
	skip := vaultFolder(strings.Trim(cur.Daily.Template, "/"))
	notes, _ := v.all()
	sort.SliceStable(notes, func(i, j int) bool { return notes[i].Mtime > notes[j].Mtime })
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.todoGen == v.gen && v.todoAll != nil {
		return v.todoAll
	}
	was := v.todoOf
	v.todoOf = map[string]vaultTodosOf{}
	v.todoAll = []vaultTodo{}
	for _, f := range notes {
		if skip != "" && strings.HasPrefix(f.Path, skip+"/") {
			continue
		}
		text, ok, bad := v.textLocked(f.Path)
		if !ok || bad {
			continue
		}
		t, ok := was[f.Path]
		if !ok || t.text != text {
			t = vaultTodosOf{text, mdTodos(f.Path, text)}
		}
		v.todoOf[f.Path] = t
		v.todoAll = append(v.todoAll, t.todos...)
	}
	v.todoGen = v.gen
	return v.todoAll
}

func (c *console) vltTodoTick(t vaultTodo) {
	if to, ok := mdTick(t.raw); ok {
		c.vltChange(vaultOp{Path: t.path, Kind: "lines", Line: t.line, Old: t.raw, New: to})
	}
}

// vltTodoRow draws one to-do; tapped at its box it's ticked, elsewhere its note opens there.
func (p *pxPage) vltTodoRow(t vaultTodo, x, w int, line bool) {
	const rh = 82
	c, f := p.c, p.f
	cy := p.y + rh/2
	if line {
		ui.Fill(p.img, image.Rect(x+88, p.y, x+w, p.y+1), pxLine)
	}
	box := image.Rect(x+30, cy-18, x+66, cy+18)
	col := pxWhite
	if t.done {
		col = pxGrey
		ui.RoundRect(p.img, box, 9, obPurple)
		lucideIcon(p.img, "check", x+48, cy, 28, pxBlack)
	} else {
		ui.RoundRect(p.img, box, 9, pxGrey)
		ui.RoundRect(p.img, box.Inset(3), 7, pxCard)
	}
	right := w - 120
	if t.when != "" {
		apTextRight(p.img, f.cap, x+w-28, cy+9, pxDim, t.when)
		right -= ui.TextWidth(f.cap, t.when) + 24
	}
	p.text(f.sub, x+90, cy+11, col, clip(f.sub, t.text, right))
	p.act(image.Rect(x, p.y, x+88, p.y+rh), func() { c.vltTodoTick(t) })
	p.act(image.Rect(x+88, p.y, x+w, p.y+rh), func() { c.vltOpenAt(t.path, t.line) })
	p.y += rh
}

// vltTodos is a card of to-dos; more says how many are left out, and goes to them.
func (p *pxPage) vltTodos(ts []vaultTodo, more int, fn func()) {
	if len(ts) == 0 {
		return
	}
	h := 82 * len(ts)
	if more > 0 {
		h += 76
	}
	p.need(h + 60)
	x, w := pageGutter, p.w-2*pageGutter
	ui.RoundRect(p.img, image.Rect(x, p.y, x+w, p.y+h), 24, pxCard)
	for i, t := range ts {
		p.vltTodoRow(t, x, w, i > 0)
	}
	if more > 0 {
		ui.Fill(p.img, image.Rect(x+88, p.y, x+w, p.y+1), pxLine)
		p.text(p.f.foot, x+90, p.y+47, obPurple, fmt.Sprintf("%d more in the note", more))
		p.act(image.Rect(x, p.y, x+w, p.y+76), fn)
		p.y += 76
	}
}

func openTodos(ts []vaultTodo, want func(vaultTodo) bool) (out []vaultTodo) {
	for _, t := range ts {
		if !t.done && want(t) {
			out = append(out, t)
		}
	}
	return out
}

func (p *pxPage) vltTasks() {
	c := p.c
	now := time.Now().In(displayZone)
	day, week := now.Format("2006-01-02"), now.AddDate(0, 0, -7).Format("2006-01-02")
	all := vault.todos()
	today := openTodos(all, func(t vaultTodo) bool { return t.day == day })
	late := openTodos(all, func(t vaultTodo) bool { return t.day != "" && t.day < day && t.day >= week })
	rest := openTodos(all, func(t vaultTodo) bool { return t.day == "" })
	if len(today)+len(late)+len(rest) == 0 {
		p.empty("circle-check", "Nothing Left to Do", "The open to-dos of every note show here.", "", nil)
		return
	}
	if len(today) > 0 {
		p.groupHeader("Today")
		p.vltTodos(today, 0, nil)
	}
	if len(late) > 0 {
		p.groupHeader("From the last 7 days")
		sort.SliceStable(late, func(i, j int) bool { return late[i].day > late[j].day })
		n := min(len(late), 12)
		for i, t := range late {
			if d, err := time.Parse("2006-01-02", t.day); err == nil {
				late[i].when = d.Format("Mon 2")
			}
		}
		p.vltTodos(late[:n], len(late)-n, func() { c.vltOpenAt(late[n].path, late[n].line) })
	}
	for i, notes := 0, 0; i < len(rest) && notes < 25; notes++ {
		j := i
		for j < len(rest) && rest[j].path == rest[i].path {
			j++
		}
		path, k := rest[i].path, min(j, i+6)
		p.need(80)
		p.text(p.f.footSemi, pageGutter+30, p.y+44, rgb(0xd0d0d5), clip(p.f.footSemi, vaultTitle(path), p.w-2*pageGutter-120))
		apTextRight(p.img, p.f.foot, p.w-pageGutter-30, p.y+44, pxGrey, strconv.Itoa(j-i))
		p.act(image.Rect(0, p.y, p.w, p.y+62), func() { c.vltOpen(path, "") })
		p.y += 62
		next := rest[min(k, len(rest)-1)]
		p.vltTodos(rest[i:k], j-k, func() { c.vltOpenAt(next.path, next.line) })
		i = j
	}
}

// --- home ------------------------------------------------------------------------------------------------------

// mdPeek is how a note begins, without its title and what's not text.
func mdPeek(title, text string, most int) string {
	if strings.HasPrefix(text, "---\n") {
		if i := strings.Index(text[4:], "\n---"); i >= 0 {
			text = text[4+i+4:]
		}
	}
	var out []string
	n, code := 0, false
	for l := range strings.SplitSeq(text, "\n") {
		t := strings.TrimLeft(l, "> ")
		if strings.HasPrefix(t, "```") {
			code = !code
			continue
		}
		if code || strings.HasPrefix(t, "|") || strings.HasPrefix(t, "%%") || strings.HasPrefix(t, "<") || mdIsRule(strings.TrimSpace(t)) {
			continue
		}
		s := strings.TrimSpace(mdPlain(l))
		if s == "" || strings.EqualFold(s, title) {
			continue
		}
		out = append(out, s)
		if n += len(s); n >= most {
			break
		}
	}
	return strings.Join(out, "  ")
}

// vltCards shows notes two by two, with how they begin.
func (p *pxPage) vltCards(files []vaultFile) {
	const gap, h = 20, 236
	c, f := p.c, p.f
	cw := (p.w - 2*pageGutter - gap) / 2
	for i, n := range files {
		if i%2 == 0 {
			p.need(h + gap + 40)
		}
		x := pageGutter + (i%2)*(cw+gap)
		r := image.Rect(x, p.y, x+cw, p.y+h)
		ui.RoundRect(p.img, r, 26, pxCard)
		title := vaultTitle(n.Path)
		p.text(f.subSemi, x+28, p.y+52, pxWhite, clip(f.subSemi, title, cw-56))
		text, _, bad := vault.text(n.Path)
		peek := mdPeek(title, text, 260)
		switch {
		case bad:
			peek = "A sheet: it opens on the PC"
		case peek == "" && strings.Contains(text, "```"):
			peek = "Live blocks"
		case peek == "":
			peek = "Nothing written yet"
		}
		pxLines(p.img, f.cap, peek, x+28, p.y+70, cw-56, 3, pxGrey)
		when := vltWhen(n.Mtime)
		ww := ui.TextWidth(f.cap2, when)
		p.text(f.cap2, x+28, r.Max.Y-24, pxDim, when)
		if d := vaultFolder(n.Path); d != "" {
			apTextRight(p.img, f.cap2, r.Max.X-28, r.Max.Y-24, pxDim, clip(f.cap2, d, cw-90-ww))
		}
		p.act(r, func() { c.vltOpen(n.Path, "") })
		if i%2 == 1 || i == len(files)-1 {
			p.y += h + gap
		}
	}
	p.y -= gap
}

func (p *pxPage) vltHome(notes []vaultFile) {
	p.vltTodayCard()
	at := map[string]vaultFile{}
	for _, f := range notes {
		at[f.Path] = f
	}
	seen := map[string]bool{}
	pick := func(paths []string, most int) (out []vaultFile) {
		for _, s := range paths {
			if f, ok := at[s]; ok && !seen[s] && len(out) < most {
				seen[s] = true
				out = append(out, f)
			}
		}
		return out
	}
	if pins := pick(vault.pins(), 40); len(pins) > 0 {
		p.groupHeader("Pinned")
		p.vltCards(pins)
	}
	if opened := pick(vault.recent(), 6); len(opened) > 0 {
		p.groupHeader("Opened here")
		p.vltCards(opened)
	}
	sort.SliceStable(notes, func(i, j int) bool { return notes[i].Mtime > notes[j].Mtime })
	var paths []string
	from := map[string]int{}
	for _, f := range notes { // two of a folder at most: a report made anew fills one at once
		d, _, in := strings.Cut(f.Path, "/")
		if in {
			if from[d]++; from[d] > 2 {
				continue
			}
		}
		paths = append(paths, f.Path)
	}
	if last := pick(paths, 10); len(last) > 0 {
		p.groupHeader("Changed last")
		p.vltCards(last)
	}
}

// vltTodayCard is the day: its date, how much of it is done, what's left, its note.
func (p *pxPage) vltTodayCard() {
	c, f := p.c, p.f
	now := time.Now().In(displayZone)
	day := now.Format("2006-01-02")
	var left []vaultTodo
	done := 0
	for _, t := range vault.todos() {
		if t.day != day {
			continue
		}
		if t.done {
			done++
		} else {
			left = append(left, t)
		}
	}
	show := left[:min(len(left), 5)]
	h := 160 + 82*len(show)
	if len(show) > 0 {
		h += 16
	}
	if len(left) > len(show) {
		h += 64
	}
	p.need(h + 40)
	x, w := pageGutter, p.w-2*pageGutter
	r := image.Rect(x, p.y, x+w, p.y+h)
	ui.RoundRect(p.img, r, 30, pxCard)
	top := image.Rect(x, p.y, x+w, p.y+160)
	under := 0
	if len(show) > 0 { // square below, where the to-dos go on
		under = 60
	}
	pxGradient(p.img.SubImage(top).(*image.RGBA), image.Rect(x, p.y, x+w, top.Max.Y+under), 30, pxBlack, rgb(0x4a3a86), rgb(0x7a5ae0))
	p.text(f.title, x+34, p.y+70, pxWhite, now.Format("Monday"))
	p.text(f.sub, x+34, p.y+120, rgb(0xddd3ff), now.Format("2 January 2006"))
	if all := done + len(left); all > 0 {
		apTextRight(p.img, f.title, x+w-34, p.y+70, pxWhite, fmt.Sprintf("%d/%d", done, all))
		bar := image.Rect(x+w-34-240, p.y+104, x+w-34, p.y+116)
		pxRound(p.img, bar, 6, pxWhite, 0.25)
		if done > 0 {
			ui.RoundRect(p.img, image.Rect(bar.Min.X, bar.Min.Y, bar.Min.X+max(12, 240*done/all), bar.Max.Y), 6, pxWhite)
		}
	} else {
		label := "Open today's note"
		if _, ok, _ := vault.text(vault.dayPath(now)); !ok {
			label = "Start today's note"
		}
		apTextRight(p.img, f.footSemi, x+w-34, p.y+92, pxWhite, label)
	}
	p.act(top, func() { c.vltToday() })
	p.y += 160
	if len(show) == 0 {
		p.y = r.Max.Y
		return
	}
	p.y += 8
	for i, t := range show {
		p.vltTodoRow(t, x, w, i > 0)
	}
	if n := len(left) - len(show); n > 0 {
		p.text(f.foot, x+90, p.y+40, obPurple, fmt.Sprintf("%d more", n))
		p.act(image.Rect(x, p.y, x+w, p.y+64), func() { c.vltView("tasks") })
	}
	p.y = r.Max.Y
}

// vltView opens one of the tab's own pages.
func (c *console) vltView(view string) {
	u := &c.vlt
	u.view, u.query, u.hits, u.found = view, "", nil, ""
	u.gen++
	c.setScroll(modeVault, 0)
}

// --- calendar ------------------------------------------------------------------------------------------------------

func (p *pxPage) vltCalendar() {
	c, f, u := p.c, p.f, &p.c.vlt
	now := time.Now().In(displayZone)
	if u.day.IsZero() {
		u.day = now
	}
	first := time.Date(u.day.Year(), u.day.Month(), 1, 12, 0, 0, 0, displayZone)
	// Months move by whole months from the first: the 31st has no place in some.
	month := func(d int) func() {
		return func() {
			t := first.AddDate(0, d, 0)
			if t.Year() == now.Year() && t.Month() == now.Month() {
				t = now
			}
			u.day = t
		}
	}
	p.y += 6
	p.text(f.title, pageGutter+10, p.y+54, pxWhite, first.Format("January 2006"))
	for i, b := range []struct {
		icon string
		fn   func()
	}{{"chevron-right", month(1)}, {"calendar", func() { u.day = now }}, {"chevron-left", month(-1)}} {
		cx := p.w - pageGutter - 38 - i*96
		ui.Circle(p.img, cx, p.y+40, 38, pxCard)
		lucideIcon(p.img, b.icon, cx, p.y+40, 32, pxWhite)
		p.act(image.Rect(cx-48, p.y-8, cx+48, p.y+88), b.fn)
	}
	p.y += 104
	left, all := map[string]int{}, map[string]int{}
	todos := vault.todos()
	for _, t := range todos {
		if t.day != "" {
			all[t.day]++
			if !t.done {
				left[t.day]++
			}
		}
	}
	const ch = 116
	cw := (p.w - 2*pageGutter) / 7
	for i, s := range []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"} { // as the vault's own calendar
		apTextCenter(p.img, f.cap, pageGutter+i*cw+cw/2, p.y+16, pxDim, s)
	}
	p.y += 40
	col := int(first.Weekday())
	days := first.AddDate(0, 1, -1).Day()
	p.need(ch*6 + 200)
	for d := 1; d <= days; d++ {
		t := time.Date(first.Year(), first.Month(), d, 12, 0, 0, 0, displayZone)
		k := t.Format("2006-01-02")
		at := col + d - 1
		cx, cy := pageGutter+(at%7)*cw+cw/2, p.y+(at/7)*ch+ch/2-8
		on, isToday := d == u.day.Day(), k == now.Format("2006-01-02")
		fg := rgb(0xd0d0d5)
		switch {
		case isToday:
			ui.Circle(p.img, cx, cy-6, 36, obPurple)
			fg = pxBlack
			if on {
				pxRim(p.img, image.Rect(cx-43, cy-49, cx+43, cy+37), 43, 3, pxWhite, 0.9)
			}
		case on:
			ui.Circle(p.img, cx, cy-6, 36, pxWhite)
			fg = pxBlack
		}
		apTextCenter(p.img, f.subSemi, cx, cy-6, fg, strconv.Itoa(d))
		if _, ok, _ := vault.text(vault.dayPath(t)); ok { // it has a note
			ui.Circle(p.img, cx-10, cy+44, 5, obPurple)
		}
		if all[k] > 0 { // to-dos: done, or some left
			dot := pxGreen
			if left[k] > 0 {
				dot = pxOrange
			}
			ui.Circle(p.img, cx+10, cy+44, 5, dot)
		}
		p.act(image.Rect(cx-cw/2, p.y+(at/7)*ch, cx+cw/2, p.y+(at/7+1)*ch), func() { u.day = t })
	}
	p.y += ((col+days+6)/7)*ch + 16
	day := u.day
	p.groupHeader(day.Format("Monday 2 January"))
	path := vault.dayPath(day)
	row := vltRow{icon: "file-text", label: vaultTitle(path), sub: "This day's note", col: obPurple, opens: true, fn: func() { c.vltOpen(path, "") }}
	if _, ok, _ := vault.text(path); !ok {
		row = vltRow{icon: "plus", label: "Make This Day's Note", col: obPurple, fn: func() { c.vltDay(day) }}
	}
	p.vltRows([]vltRow{row})
	var ts []vaultTodo
	for _, t := range todos {
		if t.day == day.Format("2006-01-02") {
			ts = append(ts, t)
		}
	}
	p.y += 20
	p.vltTodos(ts, 0, nil)
}

// --- a whole note -------------------------------------------------------------------------------------------------------

func (v *vaultStore) pins() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.load()
	return slices.Clone(v.st.Pins[v.st.Cur])
}

// pin keeps a note on Home, or takes it from there.
func (v *vaultStore) pin(path string) (on bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.st.Pins == nil {
		v.st.Pins = map[string][]string{}
	}
	was := v.st.Pins[v.st.Cur]
	now := slices.DeleteFunc(slices.Clone(was), func(p string) bool { return p == path })
	if on = len(now) == len(was); on {
		now = append(now, path)
	}
	v.st.Pins[v.st.Cur] = now
	v.gen++
	v.saveState()
	return on
}

// vaultRelink gives a line's links to the note from its new name.
func vaultRelink(l, from, to string, find func(string) (string, bool), short bool) string {
	var out strings.Builder
	for {
		i := strings.Index(l, "[[")
		if i < 0 {
			break
		}
		out.WriteString(l[:i+2])
		l = l[i+2:]
		j := strings.IndexAny(l, `]|#\`)
		if j < 0 {
			break
		}
		name := l[:j]
		if p, ok := find(name); ok && p == from && strings.TrimSpace(name) != "" {
			if name = vaultTitle(to); !short || strings.Contains(l[:j], "/") {
				name = strings.TrimSuffix(to, ".md")
			}
		}
		out.WriteString(name)
		l = l[j:]
	}
	return out.String() + l
}

// move gives a note another path on the PC, and the links to it with it. to "": the vault's trash.
func (v *vaultStore) move(path, to string) error {
	v.mu.Lock()
	id := v.st.Cur
	for _, o := range v.ops {
		if o.Path == path {
			v.mu.Unlock()
			return errors.New("it's still being saved")
		}
	}
	var fix []vaultOp
	if to != "" {
		names := v.names()
		find := vaultFinder(names)
		short := false
		if _, taken := find(vaultTitle(to)); !taken || strings.EqualFold(vaultTitle(to), vaultTitle(path)) {
			short = true
		}
		for p := range v.notes {
			text, ok, bad := v.textLocked(p)
			if !ok || bad || !strings.Contains(text, "[[") {
				continue
			}
			for i, l := range strings.Split(text, "\n") {
				if !strings.Contains(l, "[[") {
					continue
				}
				if now := vaultRelink(l, path, to, find, short); now != l {
					o := vaultOp{Path: p, Kind: "lines", Line: i, Old: l, New: now}
					if p == path {
						o.Path = to
					}
					fix = append(fix, o)
				}
			}
		}
	}
	v.mu.Unlock()
	q := "/move?v=" + id + "&p=" + url.QueryEscape(path) + "&to=" + url.QueryEscape(to)
	if _, err := v.askJSON("POST", q, nil, &struct{}{}); err != nil {
		return err
	}
	v.mu.Lock()
	if v.st.Cur == id {
		n := v.notes[path]
		delete(v.notes, path)
		old := vaultTextFile(v.dir(), path)
		if n != nil && to != "" {
			n.Path = to
			if err := v.keep(n); err != nil {
				delete(v.notes, to) // fetched again
			}
		}
		os.Remove(old)
		v.files = slices.Clone(v.files)
		for i := range v.files {
			if v.files[i].Path == path {
				v.files[i].Path = to
			}
		}
		v.files = slices.DeleteFunc(v.files, func(f vaultFile) bool { return f.Path == "" })
		for _, m := range []map[string][]string{v.st.Recent, v.st.Pins} {
			l := slices.Clone(m[id])
			for i := range l {
				if l[i] == path {
					l[i] = to
				}
			}
			if m != nil {
				m[id] = slices.DeleteFunc(l, func(s string) bool { return s == "" })
			}
		}
		v.gen++
		v.saveIndex()
		v.saveState()
	}
	v.mu.Unlock()
	for _, o := range fix {
		if err := v.change(o); err != nil {
			return err
		}
	}
	go v.sync(false)
	return nil
}

// dayPath is where t's daily note is, or would be.
func (v *vaultStore) dayPath(t time.Time) string {
	cur, _ := v.info()
	path := momentDate(cur.Daily.Format, t) + ".md"
	if d := strings.Trim(cur.Daily.Folder, "/"); d != "" {
		path = d + "/" + path
	}
	return path
}

func (c *console) vltMove(n *vltNav, to string, done string) {
	path := n.path
	go func() {
		err := vault.move(path, to)
		drawMu.Lock()
		defer drawMu.Unlock()
		if err != nil {
			c.toastMsg("Couldn't do that: " + shortErr(err))
			return
		}
		for _, t := range c.vlt.nav {
			if t.kind == "note" && t.path == path && to != "" {
				t.path = to
			}
		}
		if to == "" {
			c.vlt.nav = slices.DeleteFunc(c.vlt.nav, func(t *vltNav) bool { return t != n && t.kind == "note" && t.path == path })
			if c.vltTop() == n && c.mode == modeVault {
				c.vltPop()
			}
		}
		c.toastMsg(done)
		c.vltRefresh(true)
	}()
}

func (c *console) vltRename(n *vltNav) {
	if !vault.wire.online() {
		c.toastMsg("The PC isn't connected")
		return
	}
	was := vaultTitle(n.path)
	c.vltAsk("Rename", "Its name", was, "The links to it in other notes change with it.", func(s string) {
		name := vaultName(s)
		if name == "" || name == was {
			return
		}
		to := name + ".md"
		if d := vaultFolder(n.path); d != "" {
			to = d + "/" + to
		}
		c.vltMove(n, to, "Renamed")
	})
}

func (c *console) vltTrash(n *vltNav, r image.Rectangle) {
	if !vault.wire.online() {
		c.toastMsg("The PC isn't connected")
		return
	}
	c.pbMenuOpen(r, 1, []pbMenuItem{{label: "It stays in the vault's .trash folder", head: true},
		{label: "Move to Trash", icon: "trash-2", red: true, fn: func() { c.vltMove(n, "", "In the vault's trash") }},
		{label: "Keep It", icon: "undo-2", fn: func() { c.showPage() }}})
}

// vltSweep lets go of live pictures nobody opened for two months.
func vltSweep() {
	files, _ := filepath.Glob(filepath.Join(vaultDir, "*", "live", "*"))
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && time.Since(fi.ModTime()) > 60*24*time.Hour {
			os.Remove(f)
		}
	}
}
