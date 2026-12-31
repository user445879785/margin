package main

import (
	"image"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/image/font"

	"margin-init/ui"
)

// Writing in a note: its Markdown, as it is, above the keyboard. A key draws only the rows it
// changed, as the terminal does, so a long note types as fast as a short one.

type vltEdit struct {
	path string
	line int    // where in the note what's edited begins
	old  string // what it was
	end  bool   // something new, for the note's end

	lines  []string
	breaks [][]int // where each line's rows begin, in bytes
	cl, cc int     // the cursor: its line, and byte in it
	top    int     // the first row shown

	area  image.Rectangle // on the screen
	lh    int
	drawn []string // the rows as they're on the screen
	undo  []vltUndo
	typed time.Time
}

type vltUndo struct {
	lines  []string
	cl, cc int
}

func (e *vltEdit) face() font.Face { return pxf().sub }

func newVltEdit(path, text string, line int) *vltEdit {
	e := &vltEdit{path: path, line: line, old: text, lines: strings.Split(text, "\n")}
	e.cl = len(e.lines) - 1
	e.cc = len(e.lines[e.cl])
	e.wrapAll()
	return e
}

func (e *vltEdit) text() string { return strings.Join(e.lines, "\n") }

func (e *vltEdit) width() int { return max(e.area.Dx(), 600) }

func (e *vltEdit) wrapAll() {
	e.breaks = make([][]int, len(e.lines))
	for i, l := range e.lines {
		e.breaks[i] = e.wrap(l)
	}
}

// wrap says where line's rows begin: at a word, or inside one longer than a row.
func (e *vltEdit) wrap(l string) []int {
	f, w := e.face(), e.width()
	out := []int{0}
	start, word, x, wordX := 0, 0, 0, 0
	for i, r := range l {
		a, _ := f.GlyphAdvance(r)
		aw := a.Ceil()
		if x+aw > w && i > start && r != ' ' {
			if word > start {
				start = word
				x -= wordX
			} else {
				start, x = i, 0
			}
			out = append(out, start)
			word, wordX = start, 0
		}
		x += aw
		if unicode.IsSpace(r) {
			word, wordX = i+utf8.RuneLen(r), x
		}
	}
	return out
}

// place is which row the cursor is on, over the whole text.
func (e *vltEdit) place() (row int) {
	for i := range e.cl {
		row += len(e.breaks[i])
	}
	for k, b := range e.breaks[e.cl] {
		if k > 0 && b <= e.cc {
			row++
		}
	}
	return row
}

// at is the line and the part of it that a row shows.
func (e *vltEdit) at(row int) (line, from, to int, ok bool) {
	for i, b := range e.breaks {
		if row < len(b) {
			to = len(e.lines[i])
			if row+1 < len(b) {
				to = b[row+1]
			}
			return i, b[row], to, true
		}
		row -= len(b)
	}
	return 0, 0, 0, false
}

func (e *vltEdit) rows() int { return max(e.area.Dy()/max(e.lh, 1), 1) }

func (e *vltEdit) total() (n int) {
	for _, b := range e.breaks {
		n += len(b)
	}
	return n
}

// follow scrolls so that the cursor shows.
func (e *vltEdit) follow() {
	row, n := e.place(), e.rows()
	if row < e.top {
		e.top = row
	}
	if row >= e.top+n {
		e.top = row - n + 1
	}
	e.top = max(min(e.top, e.total()-1), 0)
}

func (e *vltEdit) remember(coarse bool) {
	if !coarse && time.Since(e.typed) < 900*time.Millisecond && len(e.undo) > 0 {
		e.typed = time.Now()
		return
	}
	e.typed = time.Now()
	if coarse {
		e.typed = time.Time{}
	}
	e.undo = append(e.undo, vltUndo{slices.Clone(e.lines), e.cl, e.cc})
	if len(e.undo) > 60 {
		e.undo = e.undo[1:]
	}
}

func (e *vltEdit) goBack() {
	if n := len(e.undo); n > 0 {
		u := e.undo[n-1]
		e.undo = e.undo[:n-1]
		e.lines, e.cl, e.cc = u.lines, u.cl, u.cc
		e.typed = time.Time{}
		e.wrapAll()
	}
}

func (e *vltEdit) set(i int, s string) {
	e.lines[i] = s
	e.breaks[i] = e.wrap(s)
}

func (e *vltEdit) insert(s string) {
	l := e.lines[e.cl]
	e.set(e.cl, l[:e.cc]+s+l[e.cc:])
	e.cc += len(s)
}

// lead is what begins a line: its quote marks, its indent, its bullet or box.
func mdLead(l string) (quote, item string) {
	at := 0
	for at < len(l) && (l[at] == '>' || l[at] == ' ' && at > 0 && l[at-1] == '>') {
		at++
	}
	quote = l[:at]
	if m := mdItemRE.FindStringSubmatchIndex(l[at:]); m != nil {
		end := m[5]
		if m[6] >= 0 {
			end = m[6]
			if t := mdTaskRE.FindStringSubmatchIndex(l[at+m[6]:]); t != nil {
				if end = m[6] + 3; t[4] >= 0 {
					end = m[6] + t[4]
				}
			}
		}
		item = l[at : at+end]
	}
	return quote, item
}

func (e *vltEdit) enter() {
	e.remember(true)
	l := e.lines[e.cl]
	quote, item := mdLead(l)
	if item != "" && strings.TrimSpace(l[len(quote)+len(item):]) == "" && e.cc >= len(quote)+len(item) { // an empty item: the list ends
		e.set(e.cl, quote)
		e.cc = len(quote)
		return
	}
	next := quote
	if item != "" && e.cc >= len(quote)+len(item) {
		if m := mdItemRE.FindStringSubmatch(item); m != nil && len(m[2]) > 1 { // numbered: the next one
			n := 0
			for _, r := range m[2][:len(m[2])-1] {
				n = n*10 + int(r-'0')
			}
			item = m[1] + ordinalMark(n+1, m[2][len(m[2])-1:])
		} else if i := strings.Index(item, "["); i >= 0 {
			item = item[:i] + "[ ] "
		}
		next += item
	} else if e.cc < len(quote) {
		next = ""
	}
	if !strings.HasSuffix(next, " ") && next != "" {
		next += " "
	}
	rest := l[e.cc:]
	e.set(e.cl, l[:e.cc])
	e.cl++
	e.lines = slices.Insert(e.lines, e.cl, next+rest)
	e.breaks = slices.Insert(e.breaks, e.cl, e.wrap(next+rest))
	e.cc = len(next)
}

func ordinalMark(n int, dot string) string {
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	return s + dot + " "
}

func (e *vltEdit) erase() {
	l := e.lines[e.cl]
	if e.cc > 0 {
		e.remember(false)
		_, n := utf8.DecodeLastRuneInString(l[:e.cc])
		e.set(e.cl, l[:e.cc-n]+l[e.cc:])
		e.cc -= n
		return
	}
	if e.cl == 0 {
		return
	}
	e.remember(true)
	e.cc = len(e.lines[e.cl-1])
	e.set(e.cl-1, e.lines[e.cl-1]+l)
	e.lines = slices.Delete(e.lines, e.cl, e.cl+1)
	e.breaks = slices.Delete(e.breaks, e.cl, e.cl+1)
	e.cl--
}

func (e *vltEdit) left() {
	if e.cc > 0 {
		_, n := utf8.DecodeLastRuneInString(e.lines[e.cl][:e.cc])
		e.cc -= n
	} else if e.cl > 0 {
		e.cl--
		e.cc = len(e.lines[e.cl])
	}
}

func (e *vltEdit) right() {
	if l := e.lines[e.cl]; e.cc < len(l) {
		_, n := utf8.DecodeRuneInString(l[e.cc:])
		e.cc += n
	} else if e.cl < len(e.lines)-1 {
		e.cl, e.cc = e.cl+1, 0
	}
}

// goRow puts the cursor on a row, about x from its left.
func (e *vltEdit) goRow(row, x int) {
	row = min(max(row, 0), e.total()-1)
	i, from, to, ok := e.at(row)
	if !ok {
		return
	}
	s := e.lines[i][from:to]
	at, w := len(s), 0
	for k, r := range s {
		a, _ := e.face().GlyphAdvance(r)
		if w+a.Ceil()/2 > x {
			at = k
			break
		}
		w += a.Ceil()
	}
	if at == len(s) && to < len(e.lines[i]) && at > 0 { // a row's end is the next one's beginning
		_, n := utf8.DecodeLastRuneInString(s)
		at -= n
	}
	e.cl, e.cc = i, from+at
}

func (e *vltEdit) cursorX() int {
	_, from, _, _ := e.at(e.place())
	return ui.TextWidth(e.face(), e.lines[e.cl][from:e.cc])
}

// key takes what the keyboard sends.
func (e *vltEdit) key(b []byte) {
	for s := string(b); s != ""; {
		switch {
		case strings.HasPrefix(s, "\x1b[D"):
			e.left()
			s = s[3:]
			continue
		case strings.HasPrefix(s, "\x1b[C"):
			e.right()
			s = s[3:]
			continue
		case strings.HasPrefix(s, "\x1b[A"), strings.HasPrefix(s, "\x1b[B"):
			d := 1
			if s[2] == 'A' {
				d = -1
			}
			e.goRow(e.place()+d, e.cursorX())
			s = s[3:]
			continue
		case s[0] == 0x1b:
			s = strings.TrimLeft(s[1:], "[0123456789;HF~")
			continue
		}
		r, n := utf8.DecodeRuneInString(s)
		s = s[n:]
		switch {
		case r == '\r' || r == '\n':
			e.enter()
		case r == 0x7f || r == 0x08:
			e.erase()
		case r == 0x15:
			e.remember(true)
			e.set(e.cl, "")
			e.cc = 0
		case r >= ' ' || r == '\t':
			e.remember(false)
			e.insert(string(r))
		}
	}
	e.follow()
}

// mark changes how the cursor's line begins: "- [ ] ", "- ", "## ", or not at all.
func (e *vltEdit) mark(m string) {
	e.remember(true)
	l := e.lines[e.cl]
	quote, item := mdLead(l)
	rest := l[len(quote)+len(item):]
	indent := item[:len(item)-len(strings.TrimLeft(item, " \t"))]
	if h := mdHeadRE.FindStringSubmatch(rest); h != nil && item == "" {
		item = h[1] + " "
		rest = strings.TrimPrefix(rest, h[1])
		rest = strings.TrimLeft(rest, " ")
	}
	fromEnd := len(l) - e.cc
	if strings.TrimSpace(item) == strings.TrimSpace(m) || strings.Contains(m, "[ ]") && strings.Contains(item, "[") {
		m, indent = "", ""
	}
	if strings.HasPrefix(m, "#") {
		indent = ""
	}
	n := quote + indent + m + rest
	e.set(e.cl, n)
	e.cc = min(max(len(n)-fromEnd, len(n)-len(rest)), len(n))
	e.follow()
}

func (e *vltEdit) shift(in bool) {
	e.remember(true)
	quote, _ := mdLead(e.lines[e.cl])
	l := e.lines[e.cl][len(quote):]
	n := l
	if in {
		n = "\t" + l
	} else if s, ok := strings.CutPrefix(l, "\t"); ok {
		n = s
	} else {
		k := 0
		for k < 4 && k < len(l) && l[k] == ' ' {
			k++
		}
		n = l[k:]
	}
	e.set(e.cl, quote+n)
	e.cc = min(max(e.cc+len(n)-len(l), 0), len(quote+n))
	e.follow()
}

func (e *vltEdit) around(a, b string) {
	e.remember(true)
	e.insert(a + b)
	e.cc -= len(b)
	e.follow()
}

func (e *vltEdit) page(d int) {
	e.top = min(max(e.top+d*(e.rows()-2), 0), max(e.total()-e.rows()+2, 0))
	e.goRow(min(max(e.place(), e.top), e.top+e.rows()-1), e.cursorX())
}

// vltEditDraw shows the rows that aren't on the screen as they should be. Caller holds drawMu.
func (c *console) vltEditDraw(all bool) {
	e := c.vlt.ed
	if e == nil || !c.screenOn || c.mode != modeVault {
		return
	}
	n := e.rows()
	if all || len(e.drawn) != n {
		e.drawn = make([]string, n)
		all = true
	}
	f, asc := e.face(), e.face().Metrics().Ascent.Ceil()
	cur := e.place()
	for i := range n {
		li, from, to, ok := e.at(e.top + i)
		s, key := "", "-"
		if ok {
			s = e.lines[li][from:to]
			key = "=" + s
			if from > 0 {
				key = "+" + s
			}
		}
		x := -1
		if e.top+i == cur {
			x = ui.TextWidth(f, strings.ReplaceAll(s[:e.cc-from], "\t", "    "))
			key += "\x00" + s[:e.cc-from]
		}
		if !all && e.drawn[i] == key {
			continue
		}
		e.drawn[i] = key
		img := image.NewRGBA(image.Rect(0, 0, c.s.W, e.lh))
		ui.Fill(img, img.Rect, pxBlack)
		col := pxWhite
		if q, item := mdLead(s); from == 0 && (item != "" || q != "") { // the marks stand back
			m := strings.ReplaceAll(q+item, "\t", "    ")
			apText(img, f, e.area.Min.X, asc+2, obPurple, m)
			apText(img, f, e.area.Min.X+ui.TextWidth(f, m), asc+2, col, strings.ReplaceAll(s[len(q+item):], "\t", "    "))
		} else {
			if from == 0 && strings.HasPrefix(s, "#") {
				col = obPurple
			}
			apText(img, f, e.area.Min.X, asc+2, col, strings.ReplaceAll(s, "\t", "    "))
		}
		if x >= 0 {
			ui.Fill(img, image.Rect(e.area.Min.X+x, 3, e.area.Min.X+x+4, e.lh-3), obPurple)
		}
		c.s.blitRGBA(img, 0, e.area.Min.Y+i*e.lh)
	}
}

// vaultDiff is the change that makes text (from line at in the note) into to: only the lines
// that differ, with one beside them when there's nothing old to find the place by.
func vaultDiff(path string, at int, from, to string) vaultOp {
	a, b := strings.Split(from, "\n"), strings.Split(to, "\n")
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	j := 0
	for j < len(a)-i && j < len(b)-i && a[len(a)-1-j] == b[len(b)-1-j] {
		j++
	}
	ea, eb := len(a)-j, len(b)-j
	for blank := true; blank; { // lines to find it by, not only empty ones
		blank = strings.TrimSpace(strings.Join(a[i:ea], "")) == ""
		if !blank {
			break
		}
		switch {
		case i > 0:
			i--
		case ea < len(a):
			ea, eb = ea+1, eb+1
		default:
			blank = false
		}
	}
	o := vaultOp{Path: path, Kind: "lines", Line: at + i, Old: strings.Join(a[i:ea], "\n"), New: "\x00"}
	if eb > i {
		o.New = strings.Join(b[i:eb], "\n")
	}
	return o
}
