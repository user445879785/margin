package main

import (
	"context"
	"image"
	"testing"
	"time"
)

func pbTempSettings(t *testing.T) {
	old, oldCfg := playboxDir, pbCfg
	playboxDir = t.TempDir()
	pbCfgMu.Lock()
	pbCfg = nil
	pbCfgMu.Unlock()
	t.Cleanup(func() {
		playboxDir = old
		pbCfgMu.Lock()
		pbCfg = oldCfg
		pbCfgMu.Unlock()
	})
}

// ⚙ > Subtitle style: each row steps through its choices; the subtitle is drawn in the style.
func TestSubtitleStyleFromPlayer(t *testing.T) {
	pbTempSettings(t)
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	v := gestPlayer(t, c)
	for i := range v.frame {
		v.frame[i] = byte(150 + (i/4%1920)/20)
	}
	v.subLangs, v.subLang = []string{"en"}, "en"
	v.cues = []subCue{{start: 0, end: 1000, text: "So what would you do if you had a million dollars?"}}
	v.menuOpen = true
	tapID(t, c, v, "v:m:subs")
	if v.menuPage != "subs" || !v.menuOpen {
		t.Fatalf("page %q open %v", v.menuPage, v.menuOpen)
	}
	shot(t, c, "player-substyle-menu")
	tapID(t, c, v, "v:m:pg:ss-size")
	tapID(t, c, v, "v:m:pick:ss-size:2") // Large
	tapID(t, c, v, "v:m:pg:ss-colour")
	tapID(t, c, v, "v:m:pick:ss-colour:1") // Yellow
	tapID(t, c, v, "v:m:pg:ss-bg")
	tapID(t, c, v, "v:m:pick:ss-bg:1") // Dark box
	tapID(t, c, v, "v:m:ss:later")
	st := subStyleNow()
	if subSizes[st.size].name != "Large" || subColours[st.colour].name != "Yellow" || subBGs[st.bg] != "Dark box" || st.delay != 0.25 {
		t.Fatalf("style %+v", st)
	}
	pbCfgMu.Lock()
	pbCfg = nil // read back from the file
	pbCfgMu.Unlock()
	if s := subStyleNow(); s != st {
		t.Fatalf("not saved: %+v vs %+v", s, st)
	}
	tapID(t, c, v, "v:m:back")
	if v.menuPage != "" {
		t.Fatal("back didn't go back")
	}
	v.menuOpen, v.controls = false, false
	v.pos = 5
	c.videoCompose()
	// Yellow text somewhere low on the picture.
	yellow := false
	H := c.s.fbH
	for y := H - 400; y < H && !yellow; y++ {
		for x := 0; x < c.s.fbW; x++ {
			o := y*c.s.stride + 4*x
			if b := c.s.buf[o : o+4]; b[2] > 240 && b[1] > 200 && b[0] < 40 {
				yellow = true
				break
			}
		}
	}
	if !yellow {
		t.Fatal("no yellow subtitle")
	}
	shot(t, c, "player-subtitle-styled")
}

// While the film loads its new place there's no play button, only the spinner; once it plays
// the controls go away soon.
func TestSeekShowsSpinnerOnly(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	v := gestPlayer(t, c)
	v.state = "seeking"
	c.videoCompose()
	for _, b := range v.buttons {
		if b.id == "v:play" {
			t.Fatal("play button shown while loading")
		}
	}
	v.state = "playing"
	v.ctlUntil = time.Now().Add(time.Hour)
	c.videoSeekDone(v)
	if time.Until(v.ctlUntil) > 2*time.Second {
		t.Fatal("controls kept up after the seek")
	}
	c.videoCompose()
	found := false
	for _, b := range v.buttons {
		found = found || b.id == "v:play"
	}
	if !found {
		t.Fatal("no play button once playing")
	}
}

// The preview pictures are all fetched 10 s into the film, nearest first.
func TestPreviewsFetchedAhead(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	v := gestPlayer(t, c)
	v.probe.duration = 120 // 2 s stretches: 61 pictures
	v.pos = 60
	old := previewGrab
	var order []float64
	previewGrab = func(ctx context.Context, url string, at float64, w, h int) *image.RGBA {
		drawMu.Lock()
		order = append(order, at)
		drawMu.Unlock()
		return image.NewRGBA(image.Rect(0, 0, w, h))
	}
	defer func() { previewGrab = old }()
	v.loadAt = time.Now()
	c.videoPreviewsAhead(v)
	if v.prev.ahead {
		t.Fatal("started before 10 s")
	}
	v.loadAt = time.Now().Add(-11 * time.Second)
	c.videoPreviewsAhead(v)
	drawMu.Unlock()
	for i := 0; i < 300; i++ {
		drawMu.Lock()
		done := !v.prev.busy
		drawMu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	drawMu.Lock()
	defer drawMu.Unlock()
	if len(v.prev.pics) != 61 || len(order) != 61 {
		t.Fatalf("%d pictures, %d fetched", len(v.prev.pics), len(order))
	}
	if order[0] != 61 { // the stretch where it plays (60 s → stretch 30, its middle 61 s)
		t.Fatalf("first fetched at %v", order[0])
	}
}

// A finger on the timeline: the knob under it and the preview over it (shot only).
func TestScrubShot(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	v := gestPlayer(t, c)
	for i := range v.frame {
		v.frame[i] = byte(90 + (i/4%960)/12)
	}
	v.req.item.ID, v.req.item.Type = "yt:abc", "youtube"
	w, h := previewSize(v.probe)
	pic := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(pic.Pix); i += 4 {
		pic.Pix[i], pic.Pix[i+1], pic.Pix[i+2], pic.Pix[i+3] = 40, byte(80+i/4%w/3), 160, 255
	}
	v.prev.pics = map[int]*image.RGBA{}
	for k := 0; k < 130; k++ {
		v.prev.pics[k] = pic
	}
	c.videoCompose()
	v.scrub = 412
	c.videoGestureFrame("scrub")
	shot(t, c, "player-scrub")
}
