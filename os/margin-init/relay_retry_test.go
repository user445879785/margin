package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A piece the source can't give at once (a DNS hiccup on the tablet) is asked for again: the
// film carries on instead of ending (bridge 0022: YouTube stopped and reloaded after minutes).
func TestRelayPieceTriedAgain(t *testing.T) {
	data := make([]byte, 1000)
	for i := range data {
		data[i] = byte(i * 7)
	}
	var fails atomic.Int32
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a, b int
		fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &a, &b)
		if a == 512 && fails.Add(1) <= 2 { // the third piece fails twice
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		b = min(b, len(data)-1)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, len(data)))
		w.Header().Set("Content-Length", fmt.Sprint(b-a+1))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(data[a : b+1])
	}))
	defer src.Close()
	oldClient, oldChunk, oldWait := relayClient, relayChunk, relayPieceWait
	relayClient, relayChunk, relayPieceWait = func() *http.Client { return src.Client() }, 256, 2*time.Second
	defer func() { relayClient, relayChunk, relayPieceWait = oldClient, oldChunk, oldWait }()
	relay := httptest.NewServer(http.HandlerFunc(serveRelay))
	defer relay.Close()
	resp, err := http.Get(relay.URL + "/r?chunk=1&u=" + strings.ReplaceAll(src.URL, ":", "%3A") + "%2Fv.mp4")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Equal(got, data) {
		t.Fatalf("%d of %d bytes came through", len(got), len(data))
	}
	if fails.Load() != 3 {
		t.Fatalf("the failing piece was asked %d times", fails.Load())
	}
}

// A name's addresses are kept, and an old answer is used when a new lookup fails.
func TestDNSCacheKeepsOldAnswer(t *testing.T) {
	dnsCache.Lock()
	dnsCache.m["film.example.invalid"] = dnsEntry{[]string{"10.1.2.3"}, time.Now().Add(-time.Hour)}
	dnsCache.Unlock()
	defer func() {
		dnsCache.Lock()
		delete(dnsCache.m, "film.example.invalid")
		dnsCache.Unlock()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	ips, err := lookupHost(ctx, "film.example.invalid")
	if err != nil || len(ips) != 1 || ips[0] != "10.1.2.3" {
		t.Fatalf("got %v %v", ips, err)
	}
	if ips, _ := lookupHost(context.Background(), "127.0.0.1"); len(ips) != 1 || ips[0] != "127.0.0.1" {
		t.Fatalf("an address is its own answer: %v", ips)
	}
}

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// YouTube refusing a caption (429) has yt-dlp fetch it instead, and the rolling automatic
// lines are read as usual.
func TestYtCaptionFallsBackToYtdlp(t *testing.T) {
	oldClient, oldHook := relayClient, ytCaptionHook
	defer func() { relayClient, ytCaptionHook = oldClient, oldHook }()
	asked := 0
	relayClient = func() *http.Client {
		return &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			asked++
			return &http.Response{StatusCode: 429, Status: "429 Too Many Requests", Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
		})}
	}
	var gotID, gotLang string
	ytCaptionHook = func(id, lang string, auto bool) ([]byte, error) {
		gotID, gotLang = id, lang
		if !auto {
			t.Error("automatic captions asked as the video's own")
		}
		return []byte("WEBVTT\n\n00:00:01.000 --> 00:00:03.000\nhello there\n"), nil
	}
	cues, err := loadSubtitles(addonSubtitle{ID: "yt-auto:en-orig", Lang: "en",
		URL: "https://www.youtube.com/api/timedtext?v=2c81cbv0SKk&lang=en&kind=asr&fmt=vtt"})
	if err != nil || len(cues) != 1 || cues[0].text != "hello there" {
		t.Fatalf("cues %+v, %v", cues, err)
	}
	if asked != 1 || gotID != "2c81cbv0SKk" || gotLang != "en-orig" {
		t.Fatalf("asked YouTube %d times, yt-dlp for %q %q", asked, gotID, gotLang)
	}
}
