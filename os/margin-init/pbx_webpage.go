package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Web pages read as text (WebPage in TitleScores.swift), and Wikidata's answers.

const pageMaxBytes = 4 << 20

// webText is a page's text (at most pageMaxBytes of it).
func webText(ctx context.Context, u string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, err := webGetCtx(ctx, u)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, pageMaxBytes))
	return string(b), err
}

var reCache sync.Map

// re is the pattern compiled once; a dot also matches a line's end.
func re(p string) *regexp.Regexp {
	if r, ok := reCache.Load(p); ok {
		return r.(*regexp.Regexp)
	}
	r := regexp.MustCompile("(?s)" + p)
	reCache.Store(p, r)
	return r
}

// firstMatch is the last group of the first match ("" without one).
func firstMatch(p, text string) string {
	m := re(p).FindStringSubmatch(text)
	if len(m) == 0 {
		return ""
	}
	return m[len(m)-1]
}

// plainHTML is HTML as plain text: paragraphs and line breaks kept, tags dropped.
func plainHTML(s string) string {
	s = re(`\s+`).ReplaceAllString(s, " ")
	s = re(`<br\s*/?>`).ReplaceAllString(s, "\n")
	s = strings.ReplaceAll(s, "</p>", "\n\n")
	s = re(`<[^>]+>`).ReplaceAllString(s, "")
	s = strings.NewReplacer("\u00a0", " ", "\u200e", "").Replace(html.UnescapeString(s))
	return strings.TrimSpace(re(`\n{3,}`).ReplaceAllString(s, "\n\n"))
}

// slugOf: "The Dark Knight" is the-dark-knight (or with another separator).
func slugOf(title, sep string) string {
	s := strings.ToLower(title)
	if sep == "_" {
		s = strings.ReplaceAll(s, "&", "and")
	} else {
		s = strings.ReplaceAll(s, "&", "")
	}
	return strings.ReplaceAll(plainWords(strings.NewReplacer("'", "", "’", "", ".", "").Replace(s)), " ", sep)
}

// wikidata asks a SPARQL question.
func wikidata(ctx context.Context, q string) ([]map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	form := url.Values{"format": {"json"}, "query": {q}}
	req, err := http.NewRequestWithContext(ctx, "POST", "https://query.wikidata.org/sparql", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "margin-books/1.0 (Condor TRA-901G tablet reader)")
	resp, err := webClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &httpStatusError{"wikidata", resp.Status}
	}
	var a struct {
		Results struct {
			Bindings []map[string]struct {
				Value string `json:"value"`
			} `json:"bindings"`
		} `json:"results"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&a); err != nil {
		return nil, err
	}
	out := make([]map[string]string, 0, len(a.Results.Bindings))
	for _, b := range a.Results.Bindings {
		row := map[string]string{}
		for k, v := range b {
			row[k] = v.Value
		}
		out = append(out, row)
	}
	return out, nil
}

var imdbRe = regexp.MustCompile(`^tt\d+$`)

// imdbOf is the title's IMDb id ("" for other kinds of ids).
func imdbOf(id string) string {
	id, _, _ = strings.Cut(id, ":")
	if !imdbRe.MatchString(id) {
		return ""
	}
	return id
}

// letterboxdIMDb: Letterboxd's films to IMDb ids, for the ones Wikidata knows.
func letterboxdIMDb(ctx context.Context, slugs []string) map[string]string {
	out := map[string]string{}
	var vals []string
	for _, s := range slugs {
		if re(`^[a-z0-9-]+$`).MatchString(s) {
			vals = append(vals, `"`+s+`"`)
		}
	}
	if len(vals) == 0 {
		return out
	}
	rows, _ := wikidata(ctx, fmt.Sprintf("SELECT ?i ?lb WHERE { VALUES ?lb { %s } ?x wdt:P6127 ?lb; wdt:P345 ?i }", strings.Join(vals, " ")))
	for _, r := range rows {
		if imdbRe.MatchString(r["i"]) {
			out[r["lb"]] = r["i"]
		}
	}
	return out
}

// readJSONFile and writeJSONLater keep small things in the Playbox folder.
func readJSONFile(path string, v any) bool {
	b, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(b, v) == nil
}

func writeJSONLater(w *laterWrite, path string, v any) {
	if b, err := json.Marshal(v); err == nil {
		w.write(path, b)
	}
}
