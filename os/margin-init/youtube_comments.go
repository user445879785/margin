package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// A video's comments (2026-12-11, the user: "a comment tab that shows from the side"), asked
// straight from YouTube's web API like the search (youtube_inner.go): /next with the video's id
// gives the comments section's continuation; /next with that gives a page of about 20 comments
// and the next continuation. YouTube sends comments two ways: the older commentRenderer, and
// (since 2024) commentViewModel entries with their text in frameworkUpdates' mutations
// (commentEntityPayload). Both are read.

type ytComment struct {
	Author  string
	Text    string
	When    string // "2 days ago"
	Likes   string // "1.2K" ("" or "0": none)
	Replies string // "12"
	Pinned  bool
}

type ytComments struct {
	List  []ytComment
	Next  string // the continuation for more ("" = no more)
	Count string // "1,234" (the header's, when sent)
}

func ytInnerNext(ctx context.Context, body map[string]any) ([]byte, error) {
	body["context"] = map[string]any{"client": map[string]any{"clientName": "WEB", "clientVersion": "2.20251201.01.00", "hl": "en", "gl": "US"}}
	b, _ := json.Marshal(body)
	cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, "POST", ytInnerBase+"/youtubei/v1/next?prettyPrint=false", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", ytInnerUA)
	resp, err := relayClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("YouTube answered %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 16<<20))
}

// ytCommentsFirst asks for a video's first page of comments.
func ytCommentsFirst(ctx context.Context, id string) (*ytComments, error) {
	b, err := ytInnerNext(ctx, map[string]any{"videoId": id})
	if err != nil {
		return nil, err
	}
	tok := commentsToken(b)
	if tok == "" {
		return nil, fmt.Errorf("comments are turned off for this video")
	}
	return ytCommentsMore(ctx, tok)
}

// ytCommentsMore asks for the page after continuation tok.
func ytCommentsMore(ctx context.Context, tok string) (*ytComments, error) {
	b, err := ytInnerNext(ctx, map[string]any{"continuation": tok})
	if err != nil {
		return nil, err
	}
	return parseComments(b)
}

// commentsToken finds the comments section's continuation in the watch page's /next answer:
// the itemSectionRenderer whose sectionIdentifier is "comment-item-section" (else the
// engagement panel's "comments-section").
func commentsToken(b []byte) string {
	var root any
	if json.Unmarshal(b, &root) != nil {
		return ""
	}
	tok := ""
	var walk func(o any, inComments bool)
	walk = func(o any, in bool) {
		if tok != "" {
			return
		}
		switch o := o.(type) {
		case map[string]any:
			if s, _ := o["sectionIdentifier"].(string); strings.Contains(s, "comment") {
				in = true
			}
			if s, _ := o["targetId"].(string); strings.Contains(s, "comments-section") || strings.Contains(s, "engagement-panel-comments") {
				in = true
			}
			if in {
				if cc, ok := o["continuationCommand"].(map[string]any); ok {
					if t, _ := cc["token"].(string); t != "" {
						tok = t
						return
					}
				}
			}
			for _, v := range o {
				walk(v, in)
			}
		case []any:
			for _, v := range o {
				walk(v, in)
			}
		}
	}
	walk(root, false)
	return tok
}

// parseComments reads a page of comments, in order.
func parseComments(b []byte) (*ytComments, error) {
	var root any
	if err := json.Unmarshal(b, &root); err != nil {
		return nil, err
	}
	out := &ytComments{}
	// The newer form's texts, by comment key.
	ents := map[string]ytComment{}
	var keys []string // commentViewModel's keys, in order
	var walk func(o any)
	walk = func(o any) {
		switch o := o.(type) {
		case map[string]any:
			if k, _ := o["entityKey"].(string); k != "" { // a mutation: the key is beside the payload
				if p, ok := jpath(o, "payload", "commentEntityPayload").(map[string]any); ok {
					ents[k] = entityComment(p)
					return
				}
			}
			if p, ok := o["commentEntityPayload"].(map[string]any); ok {
				k, _ := o["entityKey"].(string)
				if k == "" {
					k, _ = p["key"].(string)
				}
				ents[k] = entityComment(p)
				return
			}
			if vm, ok := o["commentViewModel"].(map[string]any); ok {
				if in, ok := vm["commentViewModel"].(map[string]any); ok {
					vm = in
				}
				if k, _ := vm["commentKey"].(string); k != "" {
					keys = append(keys, k)
					if pin, ok := vm["pinnedText"]; ok && pin != nil {
						ents[k+"#pin"] = ytComment{Pinned: true}
					}
				}
				return
			}
			if cr, ok := o["commentRenderer"].(map[string]any); ok {
				out.List = append(out.List, rendererComment(cr))
				return
			}
			if h, ok := o["commentsHeaderRenderer"].(map[string]any); ok {
				out.Count = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(innerString(h["countText"]), "Comments"), "Comment"))
			}
			if ci, ok := o["continuationItemRenderer"].(map[string]any); ok {
				if t := findToken(ci); t != "" {
					out.Next = t
				}
				return
			}
			for _, v := range o {
				walk(v)
			}
		case []any:
			for _, v := range o {
				walk(v)
			}
		}
	}
	walk(root)
	for _, k := range keys {
		cm, ok := ents[k]
		if !ok {
			continue
		}
		_, cm.Pinned = ents[k+"#pin"]
		out.List = append(out.List, cm)
	}
	if len(keys) == 0 { // the payloads alone (no view models seen): in the order they came
		for _, k := range sortedKeys(ents) {
			if !strings.HasSuffix(k, "#pin") {
				out.List = append(out.List, ents[k])
			}
		}
	}
	if len(out.List) == 0 && out.Next == "" {
		return nil, fmt.Errorf("no comments")
	}
	return out, nil
}

func sortedKeys(m map[string]ytComment) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	for i := 1; i < len(ks); i++ {
		for j := i; j > 0 && ks[j] < ks[j-1]; j-- {
			ks[j], ks[j-1] = ks[j-1], ks[j]
		}
	}
	return ks
}

func findToken(o any) string {
	switch o := o.(type) {
	case map[string]any:
		if cc, ok := o["continuationCommand"].(map[string]any); ok {
			if t, _ := cc["token"].(string); t != "" {
				return t
			}
		}
		for _, v := range o {
			if t := findToken(v); t != "" {
				return t
			}
		}
	case []any:
		for _, v := range o {
			if t := findToken(v); t != "" {
				return t
			}
		}
	}
	return ""
}

// innerString reads a {simpleText} or {runs:[{text}]} or {content} text.
func innerString(o any) string {
	m, ok := o.(map[string]any)
	if !ok {
		s, _ := o.(string)
		return s
	}
	if s, ok := m["simpleText"].(string); ok {
		return s
	}
	if s, ok := m["content"].(string); ok {
		return s
	}
	var b strings.Builder
	if runs, ok := m["runs"].([]any); ok {
		for _, r := range runs {
			if rm, ok := r.(map[string]any); ok {
				s, _ := rm["text"].(string)
				b.WriteString(s)
			}
		}
	}
	return b.String()
}

func jpath(o any, keys ...string) any {
	for _, k := range keys {
		m, ok := o.(map[string]any)
		if !ok {
			return nil
		}
		o = m[k]
	}
	return o
}

func entityComment(p map[string]any) ytComment {
	s := func(keys ...string) string { return strings.TrimSpace(innerString(jpath(p, keys...))) }
	return ytComment{
		Author:  s("author", "displayName"),
		Text:    s("properties", "content"),
		When:    s("properties", "publishedTime"),
		Likes:   s("toolbar", "likeCountNotliked"),
		Replies: s("toolbar", "replyCount"),
	}
}

func rendererComment(cr map[string]any) ytComment {
	cm := ytComment{
		Author: strings.TrimSpace(innerString(cr["authorText"])),
		Text:   strings.TrimSpace(innerString(cr["contentText"])),
		When:   strings.TrimSpace(innerString(cr["publishedTimeText"])),
		Likes:  strings.TrimSpace(innerString(cr["voteCount"])),
	}
	if n, ok := cr["replyCount"].(float64); ok && n > 0 {
		cm.Replies = fmt.Sprint(int(n))
	}
	_, cm.Pinned = cr["pinnedCommentBadge"]
	return cm
}
