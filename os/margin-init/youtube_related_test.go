package main

import (
	"context"
	"testing"
	"time"
)

func TestParseRelated(t *testing.T) {
	b := []byte(`{"contents":{"twoColumnWatchNextResults":{"secondaryResults":{"secondaryResults":{"results":[
	 {"compactVideoRenderer":{"videoId":"aaaaaaaaaa1","title":{"simpleText":"First related"},"lengthText":{"simpleText":"12:34"},
	   "viewCountText":{"simpleText":"1,234,567 views"},"publishedTimeText":{"simpleText":"3 days ago"},
	   "longBylineText":{"runs":[{"text":"Chan A","navigationEndpoint":{"browseEndpoint":{"browseId":"UCa"}}}]}}},
	 {"lockupViewModel":{"contentId":"bbbbbbbbbb2","contentType":"LOCKUP_CONTENT_TYPE_VIDEO",
	   "contentImage":{"thumbnailViewModel":{"overlays":[{"thumbnailOverlayBadgeViewModel":{"thumbnailBadges":[{"thumbnailBadgeViewModel":{"text":"1:02:03"}}]}}]}},
	   "metadata":{"lockupMetadataViewModel":{"title":{"content":"Second related"},
	     "metadata":{"contentMetadataViewModel":{"metadataRows":[{"metadataParts":[{"text":{"content":"Chan B"}}]},
	       {"metadataParts":[{"text":{"content":"56K views"}},{"text":{"content":"2 weeks ago"}}]}]}}}}}},
	 {"lockupViewModel":{"contentId":"PLxyz","contentType":"LOCKUP_CONTENT_TYPE_PLAYLIST","metadata":{"lockupMetadataViewModel":{"title":{"content":"A mix"}}}}},
	 {"lockupViewModel":{"contentId":"dddddddddd4","metadata":{"lockupMetadataViewModel":{"title":{"content":"Third"},
	   "metadata":{"contentMetadataViewModel":{"metadataRows":[{"metadataParts":[{"text":{"content":"Chan C"}}]}],
	   "delimiter":" • "}},"accessibilityText":"Third, 1.8B views • 16 years ago"}}}},
	 {"compactVideoRenderer":{"videoId":"cccccccccc3","title":{"simpleText":"A short"},"lengthText":{"simpleText":"0:45"}}}
	]}}}}}`)
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	vs := parseRelated(b, now)
	if len(vs) != 3 || vs[2].Views != 1800000000 || vs[2].Uploaded == "" {
		t.Fatalf("got %d videos: %+v", len(vs), vs)
	}
	a, c := vs[0], vs[1]
	if a.ID != "aaaaaaaaaa1" || a.Title != "First related" || a.Duration != 754 || a.Views != 1234567 || a.Channel != "Chan A" || a.ChannelID != "UCa" || a.Uploaded == "" {
		t.Fatalf("compact: %+v", a)
	}
	if c.ID != "bbbbbbbbbb2" || c.Title != "Second related" || c.Duration != 3723 || c.Views != 56000 || c.Channel != "Chan B" || c.Uploaded == "" {
		t.Fatalf("lockup: %+v", c)
	}
}

// The sheet takes YouTube's own list beside the video, not a search.
func TestVideoMoreUsesRelated(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	v := gestPlayer(t, c)
	v.req.item.ID, v.req.item.Type = "yt:selfselfse", "youtube"
	old, oldIn := ytRelatedHook, relatedInTests
	ytRelatedHook, relatedInTests = func(ctx context.Context, id string) ([]ytVideo, error) {
		return []ytVideo{{ID: "selfselfse"[:10] + "x", Title: "A"}, {ID: "rrrrrrrrrr1", Title: "B"}, {ID: "rrrrrrrrrr2", Title: "C"}, {ID: "selfselfse", Title: "self"}}, nil
	}, true
	defer func() { ytRelatedHook, relatedInTests = old, oldIn }()
	c.videoMoreToggle()
	drawMu.Unlock()
	for i := 0; i < 100; i++ {
		drawMu.Lock()
		done := !v.more.loading
		drawMu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	drawMu.Lock()
	defer drawMu.Unlock()
	if len(v.more.list) != 3 || v.more.list[1].ID != "rrrrrrrrrr1" {
		t.Fatalf("list %+v", v.more.list)
	}
}

func TestSubRefsAutoMatchesRoot(t *testing.T) {
	ref := func(u string) []ytSubtitleRef { return []ytSubtitleRef{{Ext: "vtt", URL: u}} }
	m := map[string][]ytSubtitleRef{"en": ref("https://x/en"), "en-orig": ref("https://x/orig"), "fr": ref("https://x/fr?tlang=fr")}
	got := subRefs(m, "en-US", true)
	if len(got) != 1 || got[0].URL != "https://x/orig" || got[0].ID != "yt-auto:en-orig" {
		t.Fatalf("en-US spoken: %+v", got)
	}
	got = subRefs(map[string][]ytSubtitleRef{"en": ref("https://x/en"), "de": ref("https://x/de")}, "", true)
	if len(got) != 1 || got[0].Lang != "en" {
		t.Fatalf("no spoken language: %+v", got)
	}
}

func TestYtProbeFromFormats(t *testing.T) {
	split := ytPick{video: ytFormat{URL: "v", Ext: "mp4", VCodec: "avc1.64001f", ACodec: "none", Width: 1280, Height: 720, FPS: 29.97},
		audio: ytFormat{URL: "a", ACodec: "mp4a.40.2", VCodec: "none"}}
	p := ytProbe(split, 600)
	if p == nil || p.w != 1280 || p.h != 720 || p.audio != -1 || p.videoCodec != "h264" || p.format != "mov,mp4,m4a,3gp,3g2,mj2" || p.rateVal < 29 || p.rateVal > 30.1 || p.duration != 600 {
		t.Fatalf("split: %+v", p)
	}
	muxed := ytPick{video: ytFormat{URL: "v", Ext: "mp4", VCodec: "avc1.42001E", ACodec: "mp4a.40.2", Width: 640, Height: 360, FPS: 30}}
	if p := ytProbe(muxed, 60); p == nil || p.audio != 1 || p.audioCodec != "aac" {
		t.Fatalf("muxed: %+v", p)
	}
	if ytProbe(ytPick{video: ytFormat{Ext: "webm", VCodec: "vp9", Width: 1, Height: 1, FPS: 30}}, 1) != nil {
		t.Fatal("vp9 should be read by ffprobe")
	}
}
