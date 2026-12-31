package main

import (
	"html"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"
)

// Obsidian's Markdown, read into blocks. Each block knows the note's lines it came from, so
// holding a finger on it can change exactly those.

type mdKind int

const (
	mdPara mdKind = iota
	mdHead
	mdItem  // a bullet, a numbered line, a to-do
	mdQuote // and callouts
	mdTable
	mdCode
	mdRule
	mdPicture
	mdProps // the properties at the top
)

type mdBlock struct {
	kind     mdKind
	from, to int // the note's lines, to not included
	text     string
	level    int    // a heading's, an item's depth
	mark     string // an item's: "•", "3."
	task     bool
	done     bool
	callout  string // its type; "" = a plain quote
	meta     string // what's after its |
	fold     bool   // starts folded
	folds    bool
	kids     []*mdBlock
	rows     [][]string // a table's
	head     bool       // the table's first row is its header
	pic      string     // what's embedded
	width    int
	lang     string
}

type mdSrc struct {
	s string
	n int // the note's line
}

var (
	mdItemRE    = regexp.MustCompile(`^([ \t]*)([-*+]|\d{1,9}[.)])(?:[ \t]+(.*))?$`)
	mdTaskRE    = regexp.MustCompile(`^\[(.)\](?:[ \t]+(.*))?$`)
	mdHeadRE    = regexp.MustCompile(`^(#{1,6})[ \t]+(.*?)[ \t]*#*$`)
	mdSepRE     = regexp.MustCompile(`^[ \t]*\|?[ \t]*:?-+:?[ \t]*(\|[ \t]*:?-+:?[ \t]*)*\|?[ \t]*$`)
	mdCalloutRE = regexp.MustCompile(`^\[!([^\]|]+)(?:\|([^\]]*))?\]([-+]?)[ \t]*(.*)$`)
	mdPicRE     = regexp.MustCompile(`^!\[\[([^\]]+)\]\]$|^!\[([^\]]*)\]\(([^)]+)\)$`)
	mdTagRE     = regexp.MustCompile(`^</?([a-zA-Z][a-zA-Z0-9]*)(\s[^<>]*)?/?>`)
	mdBlockIDRE = regexp.MustCompile(`[ \t]+\^[a-zA-Z0-9-]+$`)
	mdNoteRE    = regexp.MustCompile(`(?s)<!--.*?-->|%%.*?%%`)
)

var mdHTMLBlocks = map[string]bool{"div": true, "table": true, "ul": true, "ol": true, "p": true, "details": true, "section": true, "center": true, "h1": true, "h2": true,
	"h3": true, "h4": true, "h5": true, "h6": true, "style": true, "script": true, "iframe": true, "figure": true, "header": true, "footer": true, "progress": true, "hr": true}

func mdRead(text string) []*mdBlock {
	text = strings.TrimPrefix(text, "\ufeff")
	lines := strings.Split(text, "\n")
	src := make([]mdSrc, len(lines))
	for i, l := range lines {
		src[i] = mdSrc{strings.TrimRight(l, "\r"), i}
	}
	var out []*mdBlock
	if len(src) > 1 && strings.TrimRight(src[0].s, " ") == "---" {
		for i := 1; i < len(src); i++ {
			if s := strings.TrimRight(src[i].s, " "); s == "---" || s == "..." {
				if b := mdProperties(src[1:i]); b != nil {
					b.to = i + 1
					out = append(out, b)
				}
				src = src[i+1:]
				break
			}
		}
	}
	return append(out, mdBlocks(src, 0)...)
}

func mdProperties(src []mdSrc) *mdBlock {
	b := &mdBlock{kind: mdProps}
	for _, l := range src {
		t := strings.TrimSpace(l.s)
		if v, ok := strings.CutPrefix(t, "- "); ok && len(b.rows) > 0 {
			r := b.rows[len(b.rows)-1]
			if r[1] != "" {
				r[1] += ", "
			}
			r[1] += strings.Trim(v, `"'`)
			continue
		}
		if k, v, ok := strings.Cut(t, ":"); ok && !strings.HasPrefix(l.s, " ") {
			if k == "cssclasses" || k == "cssclass" { // how the PC draws it: nothing to read
				b.rows = append(b.rows, []string{"", ""})
				continue
			}
			b.rows = append(b.rows, []string{k, strings.Trim(strings.Trim(strings.TrimSpace(v), "[]"), `"'`)})
		}
	}
	keep := b.rows[:0]
	for _, r := range b.rows {
		if r[0] != "" {
			keep = append(keep, r)
		}
	}
	if b.rows = keep; len(keep) == 0 {
		return nil
	}
	return b
}

// mdBlocks reads lines (a note's, or what's inside a quote).
func mdBlocks(src []mdSrc, depth int) []*mdBlock {
	var out []*mdBlock
	for i := 0; i < len(src); {
		l := src[i]
		t := strings.TrimSpace(l.s)
		end := func(j int) int { return src[j-1].n + 1 }
		switch {
		case t == "":
			i++
			continue
		case strings.HasPrefix(t, "%%") || strings.HasPrefix(t, "<!--"): // a comment, over more lines perhaps
			stop := "%%"
			if t[0] == '<' {
				stop = "-->"
			}
			j := i
			if k := strings.Index(t[2:], stop); k >= 0 {
				if rest := strings.TrimSpace(t[2+k+len(stop):]); rest != "" {
					src[i].s = rest
					continue
				}
			} else {
				for j++; j < len(src) && !strings.Contains(src[j].s, stop); j++ {
				}
				if j >= len(src) { // never closed: only that line
					j = i
				}
			}
			i = j + 1
			continue
		case strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~"):
			fence := t[:3]
			for len(fence) < len(t) && t[len(fence)] == fence[0] {
				fence += fence[:1]
			}
			b := &mdBlock{kind: mdCode, from: l.n, lang: strings.ToLower(strings.TrimSpace(t[len(fence):]))}
			b.lang, _, _ = strings.Cut(b.lang, " ")
			var code []string
			j := i + 1
			for ; j < len(src) && !strings.HasPrefix(strings.TrimSpace(src[j].s), fence); j++ {
				code = append(code, src[j].s)
			}
			j = min(j+1, len(src))
			b.text, b.to = strings.Join(code, "\n"), end(j)
			out = append(out, b)
			i = j
			continue
		case t[0] == '>' && depth < 12:
			var in []mdSrc
			j := i
			for ; j < len(src); j++ {
				s := strings.TrimLeft(src[j].s, " \t")
				if !strings.HasPrefix(s, ">") {
					break
				}
				in = append(in, mdSrc{strings.TrimPrefix(s[1:], " "), src[j].n})
			}
			b := &mdBlock{kind: mdQuote, from: l.n, to: end(j)}
			if m := mdCalloutRE.FindStringSubmatch(strings.TrimSpace(in[0].s)); m != nil {
				b.callout, b.meta, b.folds, b.fold, b.text = strings.ToLower(strings.TrimSpace(m[1])), strings.TrimSpace(m[2]), m[3] != "", m[3] == "-", strings.TrimSpace(m[4])
				in = in[1:]
			}
			b.kids = mdBlocks(in, depth+1)
			out = append(out, b)
			i = j
			continue
		}
		if m := mdHeadRE.FindStringSubmatch(t); m != nil {
			out = append(out, &mdBlock{kind: mdHead, from: l.n, to: l.n + 1, level: len(m[1]), text: m[2]})
			i++
			continue
		}
		if mdIsRule(t) {
			out = append(out, &mdBlock{kind: mdRule, from: l.n, to: l.n + 1})
			i++
			continue
		}
		if strings.Contains(t, "|") && i+1 < len(src) && strings.Contains(src[i+1].s, "-") && mdSepRE.MatchString(src[i+1].s) {
			b := &mdBlock{kind: mdTable, from: l.n, head: true, rows: [][]string{mdCells(t)}}
			j := i + 2
			for ; j < len(src) && strings.Contains(src[j].s, "|"); j++ {
				b.rows = append(b.rows, mdCells(src[j].s))
			}
			b.to = end(j)
			out = append(out, b)
			i = j
			continue
		}
		if m := mdItemRE.FindStringSubmatch(l.s); m != nil {
			b := &mdBlock{kind: mdItem, from: l.n, level: mdIndent(m[1]), mark: "•", text: m[3]}
			if len(m[2]) > 1 {
				b.mark = m[2]
			} else if tm := mdTaskRE.FindStringSubmatch(m[3]); tm != nil {
				b.task, b.done, b.text = true, tm[1] != " ", tm[2]
			}
			j := i + 1
			for ; j < len(src) && mdGoesOn(src, j) && mdItemRE.FindString(src[j].s) == ""; j++ {
				b.text += "\n" + strings.TrimSpace(src[j].s)
			}
			b.to = end(j)
			out = append(out, b)
			i = j
			continue
		}
		if m := mdTagRE.FindStringSubmatch(t); m != nil && mdHTMLBlocks[strings.ToLower(m[1])] {
			var s []string
			j := i
			for ; j < len(src) && strings.TrimSpace(src[j].s) != ""; j++ {
				s = append(s, src[j].s)
			}
			for _, b := range mdHTML(strings.Join(s, "\n")) {
				b.from, b.to = l.n, end(j)
				out = append(out, b)
			}
			i = j
			continue
		}
		if b := mdEmbed(t); b != nil {
			b.from, b.to = l.n, l.n+1
			out = append(out, b)
			i++
			continue
		}
		b := &mdBlock{kind: mdPara, from: l.n, text: t}
		j := i + 1
		for ; j < len(src) && mdGoesOn(src, j) && mdItemRE.FindString(src[j].s) == ""; j++ {
			b.text += "\n" + strings.TrimSpace(src[j].s)
		}
		b.to = end(j)
		out = append(out, b)
		i = j
	}
	return out
}

// mdGoesOn: line j carries the paragraph before it on.
func mdGoesOn(src []mdSrc, j int) bool {
	t := strings.TrimSpace(src[j].s)
	if t == "" || t[0] == '>' || strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") || strings.HasPrefix(t, "%%") || strings.HasPrefix(t, "<!--") ||
		mdHeadRE.MatchString(t) || mdIsRule(t) || mdEmbed(t) != nil {
		return false
	}
	if m := mdTagRE.FindStringSubmatch(t); m != nil && mdHTMLBlocks[strings.ToLower(m[1])] {
		return false
	}
	return !(strings.Contains(t, "|") && j+1 < len(src) && strings.Contains(src[j+1].s, "-") && mdSepRE.MatchString(src[j+1].s))
}

func mdIsRule(t string) bool {
	s := strings.ReplaceAll(t, " ", "")
	return len(s) >= 3 && (strings.Trim(s, "-") == "" || strings.Trim(s, "*") == "" || strings.Trim(s, "_") == "")
}

func mdIndent(s string) int {
	n := 0
	for _, r := range s {
		if n++; r == '\t' {
			n += 3
		}
	}
	return min((n+1)/3, 6)
}

func mdCells(l string) []string {
	l = strings.TrimSpace(l)
	l = strings.TrimPrefix(l, "|")
	if strings.HasSuffix(l, "|") && !strings.HasSuffix(l, `\|`) {
		l = l[:len(l)-1]
	}
	var out []string
	cell, code, link := "", false, 0
	for i := 0; i < len(l); i++ {
		switch {
		case l[i] == '\\' && i+1 < len(l) && l[i+1] == '|':
			cell += "|"
			i++
			continue
		case l[i] == '`':
			code = !code
		case strings.HasPrefix(l[i:], "[["):
			link = 1
		case strings.HasPrefix(l[i:], "]]"):
			link = 0
		case l[i] == '|' && !code && link == 0:
			out = append(out, strings.TrimSpace(cell))
			cell = ""
			continue
		}
		cell += l[i : i+1]
	}
	return append(out, strings.TrimSpace(cell))
}

// mdEmbed reads a line that's only an embedded picture or note.
func mdEmbed(t string) *mdBlock {
	if !strings.HasPrefix(t, "![") {
		return nil
	}
	m := mdPicRE.FindStringSubmatch(t)
	if m == nil {
		return nil
	}
	b := &mdBlock{kind: mdPicture}
	size := ""
	if m[1] != "" {
		b.pic, size, _ = strings.Cut(m[1], "|")
	} else {
		b.pic, _, _ = strings.Cut(strings.TrimSpace(m[3]), ` "`)
		if u, err := url.PathUnescape(b.pic); err == nil && !strings.Contains(b.pic, "://") {
			b.pic = u
		}
		if i := strings.LastIndex(m[2], "|"); i >= 0 {
			size = m[2][i+1:]
		}
	}
	size, _, _ = strings.Cut(size, "x")
	b.width, _ = strconv.Atoi(strings.TrimSpace(size))
	b.pic = strings.TrimSpace(b.pic)
	return b
}

func mdIsPicture(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	}
	return false
}

// mdHTML reads a piece of HTML into the same blocks: tables, headings, lists, lines of text.
func mdHTML(s string) []*mdBlock {
	root, err := xhtml.Parse(strings.NewReader(s))
	if err != nil {
		return nil
	}
	var out []*mdBlock
	line := ""
	flush := func() {
		if t := strings.TrimSpace(line); t != "" {
			out = append(out, &mdBlock{kind: mdPara, text: t})
		}
		line = ""
	}
	var inline func(n *xhtml.Node) string
	inline = func(n *xhtml.Node) string { // its text, with Markdown for what's bold and what's a link
		if n.Type == xhtml.TextNode {
			t := strings.Join(strings.Fields(n.Data), " ")
			if t == "" {
				if n.Data != "" {
					return " "
				}
				return ""
			}
			if unicode.IsSpace(rune(n.Data[0])) {
				t = " " + t
			}
			if r, _ := utf8.DecodeLastRuneInString(n.Data); unicode.IsSpace(r) {
				t += " "
			}
			return t
		}
		if n.Type == xhtml.CommentNode || n.Data == "style" || n.Data == "script" {
			return ""
		}
		var b strings.Builder
		for k := n.FirstChild; k != nil; k = k.NextSibling {
			b.WriteString(inline(k))
		}
		t := b.String()
		switch n.Data {
		case "br":
			return "\n"
		case "b", "strong":
			if in := strings.TrimSpace(t); in != "" && !strings.Contains(in, "**") {
				return "**" + in + "**"
			}
		case "a":
			if h := mdAttr(n, "href"); strings.HasPrefix(h, "http") && strings.TrimSpace(t) != "" {
				return "[" + strings.TrimSpace(t) + "](" + h + ")"
			}
		case "progress":
			if v, m := mdAttr(n, "value"), mdAttr(n, "max"); v != "" {
				if m != "" {
					v += " / " + m
				}
				return v
			}
		case "div", "p", "li", "small", "h3", "h4":
			return " " + t + " "
		}
		return t
	}
	var walk func(n *xhtml.Node)
	walk = func(n *xhtml.Node) {
		for k := n.FirstChild; k != nil; k = k.NextSibling {
			if k.Type != xhtml.ElementNode {
				line += inline(k)
				continue
			}
			switch k.Data {
			case "style", "script":
			case "table":
				flush()
				if b := mdHTMLTable(k, inline); b != nil {
					out = append(out, b)
				}
			case "h1", "h2", "h3", "h4", "h5", "h6":
				flush()
				if t := strings.TrimSpace(inline(k)); t != "" {
					out = append(out, &mdBlock{kind: mdHead, level: max(int(k.Data[1]-'0'), 3), text: t})
				}
			case "li":
				flush()
				if t := strings.TrimSpace(inline(k)); t != "" {
					out = append(out, &mdBlock{kind: mdItem, mark: "•", text: t})
				}
			case "hr":
				flush()
				out = append(out, &mdBlock{kind: mdRule})
			case "div", "p", "section", "details", "summary", "ul", "ol", "center", "header", "footer", "figure", "body", "html", "head", "article", "main":
				if mdLeaf(k) && line != "" && k.Data == "div" { // label and value side by side
					line += "  " + strings.TrimSpace(inline(k))
					continue
				}
				if mdLeaf(k) {
					line = strings.TrimSpace(inline(k))
					if k.NextSibling == nil || k.NextSibling.Type != xhtml.ElementNode || !mdLeaf(k.NextSibling) || k.Data != "div" {
						flush()
					}
					continue
				}
				flush()
				walk(k)
				flush()
			default:
				line += inline(k)
			}
		}
	}
	walk(root)
	flush()
	return out
}

func mdAttr(n *xhtml.Node, name string) string {
	for _, a := range n.Attr {
		if a.Key == name {
			return strings.TrimSpace(a.Val)
		}
	}
	return ""
}

// mdLeaf: nothing in n is a block of its own.
func mdLeaf(n *xhtml.Node) bool {
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		if k.Type == xhtml.ElementNode && (mdHTMLBlocks[k.Data] || k.Data == "li" || !mdLeaf(k)) && k.Data != "progress" {
			return false
		}
	}
	return true
}

func mdHTMLTable(n *xhtml.Node, inline func(*xhtml.Node) string) *mdBlock {
	b := &mdBlock{kind: mdTable}
	type held struct{ left int }
	down := map[int]*held{} // columns a taller cell above still fills
	var rows func(n *xhtml.Node)
	rows = func(n *xhtml.Node) {
		for k := n.FirstChild; k != nil; k = k.NextSibling {
			if k.Type != xhtml.ElementNode {
				continue
			}
			if k.Data != "tr" {
				rows(k)
				continue
			}
			var r []string
			heads := 0
			skip := func() {
				for down[len(r)] != nil {
					if h := down[len(r)]; h.left > 1 {
						h.left--
					} else {
						delete(down, len(r))
					}
					r = append(r, "")
				}
			}
			for d := k.FirstChild; d != nil; d = d.NextSibling {
				if d.Type != xhtml.ElementNode || d.Data != "td" && d.Data != "th" {
					continue
				}
				skip()
				if d.Data == "th" {
					heads++
				}
				if s, _ := strconv.Atoi(mdAttr(d, "rowspan")); s > 1 {
					down[len(r)] = &held{min(s, 1000) - 1}
				}
				r = append(r, strings.Join(strings.Fields(inline(d)), " "))
				if s, _ := strconv.Atoi(mdAttr(d, "colspan")); s > 1 {
					for range min(s, 30) - 1 {
						r = append(r, "")
					}
				}
			}
			skip()
			if len(b.rows) == 0 {
				b.head = heads > 0 && heads == len(r)
			}
			if len(r) > 0 {
				b.rows = append(b.rows, r)
			}
		}
	}
	rows(n)
	if len(b.rows) == 0 {
		return nil
	}
	return b
}

// --- inside a line -----------------------------------------------------------------------------------

const (
	mdBold = 1 << iota
	mdItalic
	mdMono
	mdStruck
	mdMarked
	mdLink
	mdTagged
)

type mdSpan struct {
	text  string
	style int
	note  string // where it leads: a note, or a web page
	web   string
}

// mdSpans reads a line's styles and links.
func mdSpans(s string) []mdSpan {
	if strings.Contains(s, "<!--") || strings.Contains(s, "%%") {
		s = mdNoteRE.ReplaceAllString(s, "")
	}
	s = mdBlockIDRE.ReplaceAllString(s, "")
	var out []mdSpan
	style := 0
	var buf strings.Builder
	add := func(sp mdSpan) {
		if buf.Len() > 0 {
			out = append(out, mdSpan{text: buf.String(), style: style})
			buf.Reset()
		}
		if sp.text != "" {
			out = append(out, sp)
		}
	}
	prev := ' '
	for i := 0; i < len(s); {
		rest := s[i:]
		toggled := false
		for _, m := range []struct {
			mark string
			bit  int
		}{{"**", mdBold}, {"__", mdBold}, {"~~", mdStruck}, {"==", mdMarked}, {"*", mdItalic}, {"_", mdItalic}} {
			if !strings.HasPrefix(rest, m.mark) {
				continue
			}
			after := rest[len(m.mark):]
			an, _ := utf8.DecodeRuneInString(after)
			if style&m.bit != 0 {
				if m.mark[0] == '_' && mdWordy(an) {
					continue
				}
			} else if after == "" || unicode.IsSpace(an) || !strings.Contains(after[1:], m.mark) || m.mark[0] == '_' && mdWordy(prev) {
				continue
			}
			add(mdSpan{})
			style ^= m.bit
			i += len(m.mark)
			toggled = true
			break
		}
		if toggled {
			prev = ' '
			continue
		}
		switch {
		case rest[0] == '\\' && len(rest) > 1 && strings.IndexByte("\\`*_{}[]()#+-.!|~=<>$", rest[1]) >= 0:
			buf.WriteByte(rest[1])
			prev = rune(rest[1])
			i += 2
			continue
		case rest[0] == '`':
			n := 1
			for n < len(rest) && rest[n] == '`' {
				n++
			}
			if j := strings.Index(rest[n:], rest[:n]); j > 0 {
				add(mdSpan{text: strings.TrimSpace(rest[n : n+j]), style: style | mdMono})
				i += 2*n + j
				prev = 'a'
				continue
			}
		case strings.HasPrefix(rest, "[[") || strings.HasPrefix(rest, "![["):
			at := strings.Index(rest, "[[") + 2
			if j := strings.Index(rest[at:], "]]"); j > 0 {
				to, name, named := strings.Cut(rest[at:at+j], "|")
				to = strings.TrimSuffix(to, `\`)
				if !named || at == 3 {
					name = strings.Trim(strings.ReplaceAll(to, "#", " > "), " >")
					if at == 3 {
						name = name[strings.LastIndex(name, "/")+1:]
					}
				}
				add(mdSpan{text: name, style: style | mdLink, note: to})
				i += at + j + 2
				prev = 'a'
				continue
			}
		case rest[0] == '[' || strings.HasPrefix(rest, "!["):
			at := strings.IndexByte(rest, '[')
			if j := strings.Index(rest, "]("); j > at {
				depth, k := 1, j+2
				for ; k < len(rest) && depth > 0; k++ {
					switch rest[k] {
					case '(':
						depth++
					case ')':
						depth--
					}
				}
				if depth == 0 && !strings.Contains(rest[at+1:j], "[") {
					to, _, _ := strings.Cut(strings.TrimSpace(rest[j+2:k-1]), ` "`)
					sp := mdSpan{text: mdPlain(rest[at+1 : j]), style: style | mdLink}
					if strings.Contains(to, "://") || strings.HasPrefix(to, "mailto:") {
						sp.web = to
					} else {
						if u, err := url.PathUnescape(to); err == nil {
							to = u
						}
						sp.note = strings.Trim(to, "<>")
					}
					if sp.text == "" {
						sp.text = to
					}
					add(sp)
					i += k
					prev = 'a'
					continue
				}
			}
		case (strings.HasPrefix(rest, "https://") || strings.HasPrefix(rest, "http://")) && !mdWordy(prev):
			n := strings.IndexFunc(rest, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("<>\"|", r) })
			if n < 0 {
				n = len(rest)
			}
			u := strings.TrimRight(rest[:n], ".,;:!?*_")
			if strings.HasSuffix(u, ")") && !strings.Contains(u, "(") {
				u = strings.TrimRight(u, ")")
			}
			add(mdSpan{text: u, style: style | mdLink, web: u})
			i += len(u)
			prev = 'a'
			continue
		case rest[0] == '<':
			if m := mdTagRE.FindStringSubmatch(rest); m != nil {
				switch strings.ToLower(m[1]) {
				case "br":
					buf.WriteByte('\n')
				case "b", "strong":
					add(mdSpan{})
					if rest[1] == '/' {
						style &^= mdBold
					} else {
						style |= mdBold
					}
				}
				i += len(m[0])
				continue
			}
		case rest[0] == '&':
			if j := strings.IndexByte(rest, ';'); j > 1 && j < 10 {
				if u := html.UnescapeString(rest[:j+1]); u != rest[:j+1] {
					buf.WriteString(strings.ReplaceAll(u, "\u00a0", " "))
					i += j + 1
					continue
				}
			}
		case rest[0] == '#' && !mdWordy(prev) && prev != '#' && prev != '&':
			n := 1
			letters := false
			for _, r := range rest[1:] {
				if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' && r != '/' {
					break
				}
				letters = letters || unicode.IsLetter(r)
				n += utf8.RuneLen(r)
			}
			if letters {
				add(mdSpan{text: rest[:n], style: style | mdTagged})
				i += n
				prev = 'a'
				continue
			}
		}
		r, n := utf8.DecodeRuneInString(rest)
		if !strings.ContainsRune("\ufe0f\u200d\u200b", r) && (r < 0x1f000 || r > 0x1faff) { // joiners the fonts here have no picture for
			buf.WriteString(rest[:n])
		}
		prev = r
		i += n
	}
	add(mdSpan{})
	return out
}

func mdWordy(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// mdPlain is a line without its marks.
func mdPlain(s string) string {
	s = strings.TrimLeft(strings.TrimSpace(s), "> ")
	s = strings.TrimSpace(strings.TrimLeft(s, "#"))
	if m := mdCalloutRE.FindStringSubmatch(s); m != nil {
		s = m[4]
	}
	if m := mdItemRE.FindStringSubmatch(s); m != nil {
		s = m[3]
		if t := mdTaskRE.FindStringSubmatch(s); t != nil {
			s = t[2]
		}
	}
	var b strings.Builder
	for _, sp := range mdSpans(s) {
		b.WriteString(sp.text)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// mdTick ticks or unticks the to-do on a line, whatever quote it's in.
func mdTick(l string) (string, bool) {
	at := 0
	for at < len(l) && (l[at] == '>' || l[at] == ' ' || l[at] == '\t') {
		at++
	}
	m := mdItemRE.FindStringSubmatchIndex(l[at:])
	if m == nil || m[6] < 0 {
		return l, false
	}
	k := at + m[6]
	if k+3 > len(l) || l[k] != '[' {
		return l, false
	}
	j := strings.IndexByte(l[k:], ']')
	if j < 2 || utf8.RuneCountInString(l[k+1:k+j]) != 1 {
		return l, false
	}
	to := "x"
	if l[k+1:k+j] != " " {
		to = " "
	}
	return l[:k+1] + to + l[k+j:], true
}
