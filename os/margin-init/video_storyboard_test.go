package main

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// yt-dlp's storyboard formats are read, the right cell of the right sheet is picked by time,
// each sheet is fetched once, and the player gets every preview of a 2-hour video from them
// (no ffmpeg run), at once.
func TestStoryboardPreviews(t *testing.T) {
	var fetched atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetched.Add(1)
		// A 2x2 sheet of 40x20 cells; cell k is grey 60*k+20, sheet number in red.
		sheet := image.NewRGBA(image.Rect(0, 0, 80, 40))
		n := int(r.URL.Path[len(r.URL.Path)-5] - '0')
		for y := 0; y < 40; y++ {
			for x := 0; x < 80; x++ {
				k := y/20*2 + x/40
				g := uint8(60*k + 20)
				sheet.Set(x, y, color.RGBA{uint8(40 * n), g, g, 255})
			}
		}
		var b bytes.Buffer
		jpeg.Encode(&b, sheet, &jpeg.Options{Quality: 100})
		w.Write(b.Bytes())
	}))
	defer srv.Close()
	old := relayClient
	relayClient = func() *http.Client { return srv.Client() }
	defer func() { relayClient = old }()

	var frags []ytFragment
	for i := 0; i < 3; i++ { // 3 sheets of 2400 s: 600 s a cell, 7200 s in all
		frags = append(frags, ytFragment{URL: srv.URL + "/M" + itoa(i) + ".jpg", Duration: 2400})
	}
	formats := []ytFormat{
		{ID: "sb2", Protocol: "mhtml", Note: "storyboard", Width: 48, Height: 27, Rows: 10, Columns: 10, Fragments: frags},
		{ID: "sb0", Protocol: "mhtml", Note: "storyboard", Width: 40, Height: 20, Rows: 2, Columns: 2, Fragments: frags},
		{ID: "sbbig", Protocol: "mhtml", Width: 640, Height: 360, Rows: 1, Columns: 1, Fragments: frags},
		{ID: "18", Protocol: "https", VCodec: "avc1", Width: 640, Height: 360},
	}
	sb := ytStoryboard(formats)
	if sb == nil || sb.w != 48 {
		t.Fatalf("picked %+v", sb)
	}
	sb = ytStoryboard(formats[1:2])
	if i, col, row, ok := sb.cellAt(2400 + 3*600 + 10); !ok || i != 1 || col != 1 || row != 1 {
		t.Fatalf("cell %d %d,%d %v", i, col, row, ok)
	}
	pic := sb.grab(context.Background(), 2400+600+5, 80, 40) // sheet 1, cell 1
	if pic == nil {
		t.Fatal("no picture")
	}
	if c := pic.RGBAAt(40, 20); c.G < 70 || c.G > 90 || c.R < 30 || c.R > 50 {
		t.Fatalf("wrong cell: %v", c)
	}

	c := testConsole(t)
	drawMu.Lock()
	v := gestPlayer(t, c)
	v.probe.duration = 7200
	v.req.storyboard = ytStoryboard(formats[1:2])
	ff := previewGrab
	previewGrab = func(ctx context.Context, url string, at float64, w, h int) *image.RGBA {
		t.Errorf("ffmpeg asked at %v", at)
		return nil
	}
	defer func() { previewGrab = ff }()
	v.loadAt = time.Now().Add(-2 * time.Second)
	fetched.Store(0)
	c.videoPreviewsAhead(v)
	drawMu.Unlock()
	waitFor(t, "every preview", func() bool { return !v.prev.busy })
	drawMu.Lock()
	defer drawMu.Unlock()
	want := int(7200/previewStep(7200)) + 1
	if len(v.prev.pics) != want {
		t.Fatalf("%d previews, want %d", len(v.prev.pics), want)
	}
	if n := fetched.Load(); n != 3 {
		t.Fatalf("%d sheets fetched, want 3", n)
	}
	_ = strings.TrimSpace
}

// A preview that can't be fetched isn't kept as missing for good: it's asked again later.
func TestPreviewRetriedAfterFailure(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	v := gestPlayer(t, c)
	v.probe.duration = 120
	v.prev.pics = map[int]*image.RGBA{}
	v.prev.ahead = true
	v.prev.fail = map[int]time.Time{}
	for k := 0; k <= 60; k++ {
		v.prev.fail[k] = time.Now()
	}
	if k := videoPreviewNext(v); k != -1 {
		t.Fatalf("asked %d again at once", k)
	}
	v.prev.fail[30] = time.Now().Add(-21 * time.Second)
	if k := videoPreviewNext(v); k != 30 {
		t.Fatalf("next %d, want 30 (failed 21 s ago)", k)
	}
}
