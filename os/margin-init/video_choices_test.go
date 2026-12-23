package main

import (
	"strings"
	"testing"
)

// Every row of ⚙ opens the list of its choices, the one in use ticked; picking one sets it.
func TestVideoSettingsLists(t *testing.T) {
	pbTempSettings(t)
	hwTestSetup(t)
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	v := gestPlayer(t, c)
	for i := range v.frame {
		v.frame[i] = byte(90 + (i/4%1920)/20)
	}
	v.req.noHW = true
	v.probe.audios = []audioTrack{{1, "aac", "eng", ""}, {2, "ac3", "fre", "VFF"}}
	v.probe.audio, v.probe.pixFmt = 1, "yuv420p"
	bt.Lock()
	bt.on, bt.known, bt.conn, bt.speaker = true, []btDev{{"AA", "soundcore K20i"}, {"BB", "Car"}}, "AA", true
	bt.Unlock()
	defer func() {
		bt.Lock()
		bt.on, bt.known, bt.conn, bt.speaker, bt.noauto, bt.tryNext = false, nil, "", false, nil, 0
		bt.Unlock()
	}()
	var got *videoReq
	videoOpenHook = func(_ *console, r videoReq) { got = &r }
	defer func() { videoOpenHook = nil }()
	v.menuOpen = true
	c.videoCompose()
	shot(t, c, "player-settings")
	ticked := func() (on []string) {
		for _, r := range c.videoMenuRows() {
			if r.on {
				on = append(on, r.name)
			}
		}
		return
	}
	is := func(want string) {
		t.Helper()
		if s := strings.Join(ticked(), "|"); s != want {
			t.Fatalf("%s: ticked %q, want %q", v.menuPage, s, want)
		}
	}
	tapID(t, c, v, "v:m:pg:sound")
	is("Speaker")
	c.videoCompose()
	shot(t, c, "player-settings-sound")
	// The earbuds, with the film on the processor: it goes to the chip, which can reach them.
	tapID(t, c, v, "v:m:pick:sound:AA")
	if got == nil || got.noHW || got.start != v.pos || btSpeaker() {
		t.Fatalf("earbuds picked: reopened %+v, speaker %v", got != nil, btSpeaker())
	}
	tapID(t, c, v, "v:m:pick:sound:speaker")
	if !btSpeaker() {
		t.Fatal("speaker not picked")
	}
	tapID(t, c, v, "v:m:back")
	tapID(t, c, v, "v:m:pg:decode")
	is("Processor")
	c.videoCompose()
	shot(t, c, "player-settings-decoding")
	got = nil
	tapID(t, c, v, "v:m:pick:decode:chip")
	if got == nil || got.noHW {
		t.Fatal("the video chip wasn't asked for")
	}
	v.menuPage = ""
	tapID(t, c, v, "v:m:pg:audio")
	is("English")
	got = nil
	tapID(t, c, v, "v:m:pick:audio:2")
	if got == nil || got.audioPick != 2 {
		t.Fatal("the second sound track wasn't picked")
	}
	v.menuPage = ""
	v.req.noHW = true
	tapID(t, c, v, "v:m:pg:speed")
	is("Normal")
	v.state = "ended" // no ffmpeg here: only the choice
	tapID(t, c, v, "v:m:pick:speed:1.5")
	if v.speed != 1.5 || v.menuPage != "" || !v.menuOpen {
		t.Fatalf("speed %v, page %q", v.speed, v.menuPage)
	}
}

// Thirty recommendations slide as one picture, not painted again under the finger.
func TestYtRowSlidable(t *testing.T) {
	c := testConsole(t)
	drawMu.Lock()
	defer drawMu.Unlock()
	var vs []ytVideo
	for i := 0; i < 30; i++ {
		vs = append(vs, ytVideo{ID: "id" + string(rune('a'+i)), Title: "T"})
	}
	p := &page{img: canvas(c.s.W, 1200)}
	c.ytRow(p, "x", "Recommended for You", 100, vs, "")
	if r := &p.rows[0]; !c.slidable(r) || 3*4*r.contentW*r.r.Dy() > rowWholeBudget {
		t.Fatalf("row %d wide, %d high", r.contentW, r.r.Dy())
	}
}
