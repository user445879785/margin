package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const innerSample = `{"contents":{"twoColumnSearchResultsRenderer":{"primaryContents":{"sectionListRenderer":{"contents":[{"itemSectionRenderer":{"contents":[
{"videoRenderer":{"videoId":"6C-xmYnZ_Rc","title":{"runs":[{"text":"Drive Around Earth In Lamborghini, Keep It!"}]},
 "lengthText":{"simpleText":"49:40"},"viewCountText":{"simpleText":"119,570,923 views"},"publishedTimeText":{"simpleText":"7 days ago"},
 "ownerText":{"runs":[{"text":"MrBeast","navigationEndpoint":{"browseEndpoint":{"browseId":"UCX6OQ3DkcsbYNE6H8uQQuVA"}}}]}}},
{"shortsLockupViewModel":{"entityId":"x"}},
{"videoRenderer":{"videoId":"aaaaaaaaaaa","title":{"runs":[{"text":"A short"}]},"lengthText":{"simpleText":"0:45"}}},
{"videoRenderer":{"videoId":"bbbbbbbbbbb","title":{"runs":[{"text":"Long one"}]},"lengthText":{"simpleText":"1:02:03"},
 "viewCountText":{"simpleText":"1,234 views"},"publishedTimeText":{"simpleText":"Streamed 2 weeks ago"}}}
]}}]}}}}}`

func TestParseInnerSearch(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	vs, err := parseInnerSearch([]byte(innerSample), now)
	if err != nil || len(vs) != 2 {
		t.Fatalf("%+v %v", vs, err)
	}
	v := vs[0]
	if v.ID != "6C-xmYnZ_Rc" || v.Duration != 2980 || v.Views != 119570923 || v.Uploaded != "20261128" || v.Channel != "MrBeast" || v.ChannelID != "UCX6OQ3DkcsbYNE6H8uQQuVA" {
		t.Fatalf("first %+v", v)
	}
	if vs[1].Duration != 3723 || vs[1].Uploaded != "20261121" || vs[1].Views != 1234 {
		t.Fatalf("second %+v", vs[1])
	}
	if parseViews("1.2M views") != 1200000 || parseViews("No views") != 0 {
		t.Fatal("views")
	}
}

func TestYtSearchUsesYouTubesOwn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/youtubei/v1/search" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(innerSample))
	}))
	defer srv.Close()
	oldBase, oldClient, oldIn, oldHook := ytInnerBase, relayClient, ytInnerInTests, runYtdlpHook
	ytInnerBase, relayClient, ytInnerInTests = srv.URL, func() *http.Client { return srv.Client() }, true
	runYtdlpHook = func([]string) ([]byte, error) { t.Error("yt-dlp asked"); return nil, nil }
	defer func() { ytInnerBase, relayClient, ytInnerInTests, runYtdlpHook = oldBase, oldClient, oldIn, oldHook }()
	vs, err := ytSearch(context.Background(), "mrbeast", 1)
	if err != nil || len(vs) != 1 || vs[0].Views == 0 {
		t.Fatalf("%+v %v", vs, err)
	}
}
