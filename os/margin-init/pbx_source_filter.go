package main

import (
	"sort"
	"strings"
	"unicode"
)

// What the user wants from sources, kept between titles ("web,4K,english") and followed by
// Play, the next episode and the player's own list: SourceFilter.swift.

var sourceChoices = []struct{ tag, title string }{
	{"web", "Web"}, {"torrent", "Torrent"}, {"4K", "4K"}, {"1080p", "1080p"}, {"720p", "720p"}, {"english", "English / VO"}, {"HDR", "HDR"},
}

var streamSorts = []string{"Best", "Quality", "Seeders", "Largest", "Smallest"}

func tagSet(tags string) map[string]bool {
	set := map[string]bool{}
	for _, t := range strings.Split(tags, ",") {
		if t != "" {
			set[t] = true
		}
	}
	return set
}

func toggledTag(tag, tags string) string {
	set := tagSet(tags)
	if set[tag] {
		delete(set, tag)
	} else {
		set[tag] = true
	}
	all := make([]string, 0, len(set))
	for t := range set {
		all = append(all, t)
	}
	sort.Strings(all)
	return strings.Join(all, ",")
}

// signInWords: what add-ons send as a "source" when it's only a message to the user.
var signInWords = []string{"must sign in", "sign in to", "please sign in", "log in to", "login required", "please login", "please log in", "not configured",
	"configure the addon", "configure this addon", "invalid api key", "missing api key"}

// messageSource: the source is an add-on's message ("You must sign in"), not a film.
func messageSource(s *addonStream) bool {
	t := strings.ToLower(s.Name + "\n" + s.title())
	for _, w := range signInWords {
		if strings.Contains(t, w) {
			return true
		}
	}
	return false
}

type sourceRow struct {
	s      *addonStream
	web    bool
	health int
	rank   int
	seeds  int
	bytes  float64 // MB
	key    string
}

func sourceHealth(s *addonStream) int {
	gb := s.sizeMB() / 1000
	if gb <= 0 {
		switch s.quality() {
		case "4K":
			gb = 15
		case "1080p":
			gb = 4
		default:
			gb = 1.5
		}
	}
	part := float64(s.seeders()) / max(12, gb*8)
	switch {
	case part >= 1:
		return 3
	case part >= 0.5:
		return 2
	case part >= 0.2:
		return 1
	}
	return 0
}

// filterSources: the playable sources that fit the choices, in their order. Choices of the
// same kind add up (4K or 1080p); different kinds narrow.
func filterSources(list []*addonStream, tags, how, title string) []*addonStream {
	want := tagSet(tags)
	kinds := want["web"] || want["torrent"]
	quals := want["4K"] || want["1080p"] || want["720p"]
	rows := make([]sourceRow, 0, len(list))
	for _, s := range list {
		web := s.playableURL() != ""
		if !web && !s.isTorrent() || messageSource(s) {
			continue
		}
		if kinds && !(web && want["web"] || !web && want["torrent"]) {
			continue
		}
		if quals && !want[s.quality()] {
			continue
		}
		if want["HDR"] && s.dynamicRange() == "" {
			continue
		}
		if want["english"] && !originalSound(s.Name+"\n"+s.title(), title) {
			continue
		}
		rows = append(rows, sourceRow{s, web, sourceHealth(s), s.qualityRank(), s.seeders(), s.sizeMB(), s.key()})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		x, y := &rows[i], &rows[j]
		switch how {
		case "Quality":
		case "Seeders":
			if x.seeds != y.seeds {
				return x.seeds > y.seeds
			}
		case "Largest":
			if x.bytes != y.bytes {
				return x.bytes > y.bytes
			}
		case "Smallest":
			if x.bytes != y.bytes {
				return x.bytes > 0 && (y.bytes == 0 || x.bytes < y.bytes)
			}
		default: // Best
			if x.web != y.web {
				return x.web
			}
			// Very large files need more speed than most connections give: after the others.
			if bx, by := x.bytes > 25000, y.bytes > 25000; bx != by {
				return by
			}
			if !x.web && x.health != y.health {
				return x.health > y.health
			}
		}
		if x.rank != y.rank {
			return x.rank > y.rank
		}
		if x.seeds != y.seeds {
			return x.seeds > y.seeds
		}
		return x.key < y.key
	})
	out := make([]*addonStream, len(rows))
	for i := range rows {
		out[i] = rows[i].s
	}
	return out
}

func wordSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

var originalWords = wordSet("eng english ingles vo vost vostfr vose original multi multidub dual legendado subbed subfrench")
var otherWords = wordSet("dublado dublada dub dubbed doblado latino castellano espanol spanish french truefrench vf vff vfq vfi " +
	"german deutsch ita italian italiano rus russian ukr hindi tamil telugu polish lektor turkish " +
	"portuguese nacional korean arabic hun czech")

// plainWords is s in lower case without accents, its words separated by single spaces.
func plainWords(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(foldAccents(s)), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }), " ")
}

// originalSound: a source that names another language, and not English or the original, is
// dubbed. One that names none is the original: that's how releases are named.
func originalSound(text, title string) bool {
	words := " " + plainWords(text) + " "
	if name := " " + plainWords(title) + " "; len(name) > 2 { // "The French Dispatch" says nothing of the sound
		words = strings.ReplaceAll(words, name, " ")
	}
	flags, first := map[string]bool{}, rune(0)
	cyrillic := false
	for _, r := range text {
		cyrillic = cyrillic || r >= 0x0400 && r <= 0x04ff
		if r < 0x1f1e6 || r > 0x1f1ff {
			first = 0
			continue
		}
		l := r - 0x1f1e6 + 'A'
		if first != 0 {
			flags[string([]rune{first, l})] = true
			first = 0
		} else {
			first = l
		}
	}
	other := len(flags) > 0
	for _, w := range strings.Fields(words) {
		if originalWords[w] {
			return true
		}
		other = other || otherWords[w]
	}
	if flags["GB"] || flags["US"] {
		return true
	}
	return !other && !cyrillic
}

// sourceList keeps the last answer until the sources or the choices change: a page asks often.
type sourceList struct {
	n                int
	last             *addonStream
	tags, how, title string
	done             bool
	out              []*addonStream
}

func (l *sourceList) get(streams []*addonStream, tags, how, title string) []*addonStream {
	var last *addonStream
	if len(streams) > 0 {
		last = streams[len(streams)-1]
	}
	if l.done && l.n == len(streams) && l.last == last && l.tags == tags && l.how == how && l.title == title {
		return l.out
	}
	l.out = filterSources(streams, tags, how, title)
	l.n, l.last, l.tags, l.how, l.title, l.done = len(streams), last, tags, how, title, true
	return l.out
}

func (l *sourceList) forget() { l.done = false }
