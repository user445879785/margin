package main

import (
	"net/url"
	"regexp"
	"strings"
)

// Which lists Home shows: HomeLists.swift. One taken away stays away.

type homeSource struct {
	title, base, typ, catalog string
	addon                     string // "" = Playbox's own
	extra                     string // "genre=Action"
	paged, adult, ranked      bool
}

func (h homeSource) key() string { return h.base + "|" + h.typ + "|" + h.catalog }

func (c addonCatalog) supportsSkip() bool {
	for _, e := range c.Extra {
		if e.Name == "skip" {
			return true
		}
	}
	return containsStr(c.ExtraSupported, "skip")
}

func allHomeSources(installed []installedAddon) []homeSource {
	cm := cinemetaBase
	out := []homeSource{
		{title: "Top 10 Movies", base: cm, typ: "movie", catalog: "top", paged: true, ranked: true},
		{title: "Top 10 Series", base: cm, typ: "series", catalog: "top", paged: true, ranked: true},
		{title: "Top Rated Movies", base: cm, typ: "movie", catalog: "imdbRating", paged: true},
		{title: "Top Rated Series", base: cm, typ: "series", catalog: "imdbRating", paged: true},
	}
	for _, a := range installed {
		if a.Manifest.ID == "com.linvo.cinemeta" {
			continue
		}
		for _, cat := range a.Manifest.Catalogs {
			extra, ok := cat.listExtra()
			if !ok || strings.Contains(extra, "&") {
				continue
			}
			title := cat.Name
			if title == "" {
				title = a.Manifest.Name
			}
			if _, v, has := strings.Cut(extra, "="); has {
				if u, err := url.PathUnescape(v); err == nil {
					v = u
				}
				title += " · " + v
			}
			out = append(out, homeSource{title: title, base: a.Base, typ: cat.Type, catalog: cat.ID, addon: a.Manifest.Name, extra: extra,
				paged: cat.supportsSkip(), adult: a.Manifest.adult() || adultWords(cat.Name, cat.ID, cat.Type)})
		}
	}
	return out
}

func setHidden(list []string, keys []string, hidden bool) []string {
	var out []string
	for _, k := range list {
		if !containsStr(keys, k) {
			out = append(out, k)
		}
	}
	if hidden {
		out = append(out, keys...)
	}
	return out
}

var adultRe = regexp.MustCompile(`(?i)(^|[^a-z0-9])(porn|porno|pornhub|xxx|nsfw|hentai|18\+|erotic|erotica|onlyfans|xvideos|xhamster|xnxx|redtube|youporn|brazzers|milf|jav|sex|sexy|nude|nudes|camgirls?|adults?)([^a-z0-9]|$)`)
var adultStrongRe = regexp.MustCompile(`(?i)(^|[^a-z0-9])(porn|porno|pornhub|xxx|nsfw|hentai|onlyfans|xvideos|xhamster|xnxx|redtube|youporn|brazzers)([^a-z0-9]|$)`)
var adultSwimRe = regexp.MustCompile(`(?i)adult swim`)

func adultWords(texts ...string) bool {
	for _, t := range texts {
		if adultRe.MatchString(adultSwimRe.ReplaceAllString(t, "")) {
			return true
		}
	}
	return false
}

func (m addonManifest) adult() bool {
	return m.BehaviorHints.Adult || adultWords(append([]string{m.Name, m.ID}, m.Types...)...) || adultStrongRe.MatchString(m.Description)
}

func (m addonManifest) anime() bool {
	if len(m.Types) == 1 && m.Types[0] == "anime" {
		return true
	}
	for _, w := range strings.Fields(plainWords(m.Name + " " + m.ID)) {
		if w == "anime" || w == "animes" || w == "kitsu" {
			return true
		}
	}
	return false
}

// adult: said by its own kind and genres; a film's title says nothing ("Sex Education").
func (m metaItem) adult() bool { return adultWords(append([]string{m.Type}, m.Genres...)...) }

// recentSearch puts q first: "bat" on the way to "batman" isn't worth a line of its own.
func recentSearch(list []string, q string) []string {
	out := []string{q}
	lq := strings.ToLower(q)
	for _, o := range list {
		if lo := strings.ToLower(o); lo != lq && !strings.HasPrefix(lq, lo) && len(out) < 8 {
			out = append(out, o)
		}
	}
	return out
}
