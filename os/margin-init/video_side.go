package main

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"log"
	"strings"
	"time"

	"margin-init/ui"
)

// Comments beside the film (2026-12-11, the user: "a comment tab that shows from the side and
// minimizes the player window so I can see both the comments and the video"). A "Comments"
// capsule in the bottom row opens a panel on the right of the landscape screen; the film
// shrinks into the left part (on the processor shown at half size, on the video chip its layer
// is placed there) with the title, the channel (tap: its page, the film in a mini player),
// views, date, likes and dislikes under it. The list is drawn once into a tall picture; a
// scroll frame copies the rows on show, follows the finger once a frame and flings.

const (
	sideW     = 760 // the panel's width (landscape pixels)
	sideHeadH = 210 // its fixed header
	sideFilmY = 90  // the film's top while the panel is open
)

var (
	sideBG    = color.RGBA{24, 24, 26, 255}
	sideSep   = color.RGBA{58, 58, 62, 255}
	sideGrey  = color.RGBA{152, 152, 160, 255}
	sideLabel = color.RGBA{240, 240, 245, 255}
)

type videoSide struct {
	open    bool
	loading bool
	more    bool // the next page is being asked for
	err     string
	list    []ytComment
	next    string
	count   string
	off     int
	img     *image.RGBA // the list, drawn once
	imgN    int         // comments in it
	imgMore bool        // its footer says "loading more"
	glide   frameJob
}

// videoAreaW is the width the film and its controls have (the whole screen, less the panel).
func (c *console) videoAreaW() int {
	if v := c.vid; v != nil && v.side.open {
		return c.s.fbW - sideW
	}
	return c.s.fbW
}

// videoFilmAt places a film shown w x h: centred, or (the panel open) at the top of the left part.
func (c *console) videoFilmAt(w, h int) image.Point {
	W, H := c.s.fbW, c.s.fbH
	if v := c.vid; v != nil && v.side.open {
		return image.Pt((W-sideW-w)/2, sideFilmY)
	}
	return image.Pt((W-w)/2, (H-h)/2)
}

// videoFilmBox is the most the film may take: the whole screen, or the left part's top.
func (c *console) videoFilmBox() (int, int) {
	if v := c.vid; v != nil && v.side.open {
		return c.s.fbW - sideW - 60, c.s.fbH - sideFilmY - 440
	}
	return c.s.fbW, c.s.fbH
}

// videoSideToggle opens the comments (asking YouTube the first time) or closes them. Caller
// holds drawMu.
func (c *console) videoSideToggle() {
	v := c.vid
	if v == nil {
		return
	}
	sd := &v.side
	sd.open = !sd.open
	v.more.open, v.menuOpen, v.qualityOpen, v.ccOpen = false, false, false, false
	sd.glide.drop()
	if sd.open && sd.list == nil && !sd.loading {
		sd.loading, sd.err = true, ""
		id := strings.TrimPrefix(v.req.item.ID, "yt:")
		votesNeed(id)
		c.votesWatch()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			cs, err := ytCommentsFirst(ctx, id)
			drawMu.Lock()
			defer drawMu.Unlock()
			sd.loading = false
			if err != nil {
				sd.err = shortErr(err)
				log.Printf("youtube: comments of %s: %v", id, err)
			} else {
				sd.list, sd.next, sd.count = cs.List, cs.Next, cs.Count
				sd.img = nil
			}
			if c.vid == v {
				c.videoRedraw()
			}
		}()
	}
	if v.hw != nil {
		c.hwPlace(v)
	}
	c.videoRedraw()
}

// videoSideMore asks for the next page of comments when the list is scrolled near its end.
// Caller holds drawMu.
func (c *console) videoSideMore() {
	v := c.vid
	sd := &v.side
	if sd.more || sd.next == "" || sd.img == nil || sd.off+c.s.fbH < sd.img.Rect.Dy()-900 {
		return
	}
	sd.more = true
	tok := sd.next
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		cs, err := ytCommentsMore(ctx, tok)
		drawMu.Lock()
		defer drawMu.Unlock()
		sd.more = false
		if err != nil {
			log.Printf("youtube: more comments: %v", err)
			sd.next = "" // no endless retries; the list ends here
		} else {
			sd.list = append(sd.list, cs.List...)
			sd.next = cs.Next
		}
		sd.img = nil
		if c.vid == v {
			c.videoRedraw()
		}
	}()
}

// sideListImage is the list as one tall picture, drawn again only when comments are added.
func (c *console) sideListImage() *image.RGBA {
	sd := &c.vid.side
	loadingMore := sd.next != ""
	if sd.img != nil && sd.imgN == len(sd.list) && sd.imgMore == loadingMore {
		return sd.img
	}
	f := apple()
	tw := sideW - 80
	type laid struct {
		lines []string
		h     int
	}
	ls := make([]laid, len(sd.list))
	total := 20
	for i, cm := range sd.list {
		var lines []string
		for _, para := range strings.Split(cm.Text, "\n") {
			lines = append(lines, wrapText(f.callout, para, tw)...)
		}
		if len(lines) > 9 {
			lines = append(lines[:8], clip(f.callout, lines[8]+" …", tw))
		}
		h := 60 + len(lines)*42 + 70
		ls[i] = laid{lines, h}
		total += h
	}
	total += 160
	img := image.NewRGBA(image.Rect(0, 0, sideW, total))
	ui.Fill(img, img.Rect, sideBG)
	y := 20
	for i, cm := range sd.list {
		head := cm.Author
		if cm.When != "" {
			head += " · " + cm.When
		}
		if cm.Pinned {
			head = "Pinned · " + head
		}
		ui.DrawText(img, f.captionBold, 40, y+40, sideGrey, visual(clip(f.captionBold, head, tw)))
		ty := y + 60 + 32
		for _, l := range ls[i].lines {
			ui.DrawText(img, f.callout, 40, ty, sideLabel, visual(l))
			ty += 42
		}
		var foot []string
		if cm.Likes != "" && cm.Likes != "0" {
			foot = append(foot, "♥ "+cm.Likes)
		}
		if cm.Replies != "" && cm.Replies != "0" {
			n := cm.Replies
			if n == "1" {
				foot = append(foot, "1 reply")
			} else {
				foot = append(foot, n+" replies")
			}
		}
		if len(foot) > 0 {
			ui.DrawText(img, f.caption, 40, ty+20, sideGrey, visual(strings.Join(foot, "   ·   ")))
		}
		y += ls[i].h
		ui.Fill(img, image.Rect(40, y-2, sideW-40, y), sideSep)
	}
	note := "No more comments."
	if loadingMore {
		note = "Loading more…"
	}
	if len(sd.list) > 0 {
		ui.DrawText(img, f.callout, 40, y+80, sideGrey, note)
	}
	sd.img, sd.imgN, sd.imgMore = img, len(sd.list), loadingMore
	return img
}

// sideMaxOff is how far the list scrolls.
func (c *console) sideMaxOff() int {
	sd := &c.vid.side
	if sd.img == nil {
		return 0
	}
	return max(0, sd.img.Rect.Dy()-(c.s.fbH-sideHeadH))
}

// sideKey sums up what the panel and the info under the film show (the overlay's key).
func (c *console) sideKey() string {
	v := c.vid
	if v == nil || !v.side.open {
		return ""
	}
	sd := &v.side
	id := strings.TrimPrefix(v.req.item.ID, "yt:")
	return fmt.Sprint("side", sd.loading, sd.err, len(sd.list), sd.next != "", sd.off, sd.count, votesText(id), v.req.yt.ChannelID, v.req.ytLikes)
}

// opaque marks every row of a part as ink (no transparent pixels to look for).
func (o *ovPart) opaque() *ovPart {
	o.solid = true
	o.spans = make([][]ovSpan, o.img.Rect.Dy())
	for y := range o.spans {
		o.spans[y] = []ovSpan{{0, o.img.Rect.Dx()}}
	}
	return o
}

// videoSideParts draws the panel and the film's details under it. Caller holds drawMu.
func (c *console) videoSideParts() []*ovPart {
	v := c.vid
	if v == nil || !v.side.open {
		return nil
	}
	sd := &v.side
	f := apple()
	W, H := c.s.fbW, c.s.fbH
	px := W - sideW
	p := newOvPart(sideW, H, px, 0)
	ui.Fill(p.img, p.img.Rect, sideBG)
	// The list under the header, from the tall picture: one copy per row.
	if sd.img != nil || len(sd.list) > 0 {
		li := c.sideListImage()
		sd.off = min(max(sd.off, 0), c.sideMaxOff())
		for y := sideHeadH; y < H; y++ {
			sy := y - sideHeadH + sd.off
			if sy >= li.Rect.Dy() {
				break
			}
			copy(p.img.Pix[y*p.img.Stride:y*p.img.Stride+4*sideW], li.Pix[sy*li.Stride:sy*li.Stride+4*sideW])
		}
	}
	// The header: title and count, close; the video's likes and dislikes.
	ui.Fill(p.img, image.Rect(0, 0, sideW, sideHeadH), sideBG)
	ui.DrawText(p.img, f.title, 40, 84, sideLabel, "Comments")
	if sd.count != "" {
		ui.DrawText(p.img, f.headline, 40+ui.TextWidth(f.title, "Comments")+22, 84, sideGrey, visual(sd.count))
	}
	line(p.img, sideW-90, 44, sideW-54, 80, 5, sideLabel) // close: a cross
	line(p.img, sideW-54, 44, sideW-90, 80, 5, sideLabel)
	v.buttons = append(v.buttons, button{"v:side:close", image.Rect(px+sideW-150, 0, W, 130)})
	id := strings.TrimPrefix(v.req.item.ID, "yt:")
	stats := votesText(id)
	if stats == "" && v.req.ytLikes > 0 {
		stats = ytCount(v.req.ytLikes) + " likes"
	}
	if stats != "" {
		ui.DrawText(p.img, f.callout, 40, 150, sideGrey, visual(clip(f.callout, stats, sideW-80)))
	}
	ui.Fill(p.img, image.Rect(0, sideHeadH-2, sideW, sideHeadH), sideSep)
	switch {
	case sd.loading:
		ui.DrawText(p.img, f.callout, 40, sideHeadH+80, sideGrey, "Loading comments…")
	case sd.err != "":
		for i, l := range wrapText(f.callout, "Couldn't load the comments: "+sd.err, sideW-80) {
			if i == 4 {
				break
			}
			ui.DrawText(p.img, f.callout, 40, sideHeadH+80+i*42, sideGrey, visual(l))
		}
	case len(sd.list) == 0:
		ui.DrawText(p.img, f.callout, 40, sideHeadH+80, sideGrey, "No comments yet.")
	}
	ui.Fill(p.img, image.Rect(0, 0, 2, H), sideSep) // an edge against the film
	parts := []*ovPart{p.opaque()}
	// Under the film: the title, the channel, views and date, likes and dislikes.
	aw := W - sideW
	bw, bh := c.videoFilmBox()
	_ = bw
	y0 := sideFilmY + min(bh, (aw-60)*9/16) + 30
	info := newOvPart(aw, 330, 0, y0)
	tw := aw - 120
	tl := wrapText(f.headline, v.req.title, tw)
	ty := 40
	for i, l := range tl[:min(len(tl), 2)] {
		ovText(info.img, f.headline, 60, ty+i*44, l, false)
	}
	ty += min(len(tl), 2)*44 + 14
	yv := v.req.yt
	if yv.Channel != "" {
		label := yv.Channel + "  ›"
		ui.DrawText(info.img, f.headline, 60, ty+10, color.RGBA{255, 255, 255, 255}, visual(clip(f.headline, label, tw)))
		if yv.ChannelID != "" {
			cw := min(ui.TextWidth(f.headline, label)+40, tw)
			v.buttons = append(v.buttons, button{"v:channel", image.Rect(40, y0+ty-40, 60+cw, y0+ty+40)})
		}
		ty += 56
	}
	var meta []string
	views := yv.Views
	if vt := votesFor(id); vt != nil && views == 0 {
		views = vt.Views
	}
	for _, s := range []string{ytViews(views), ytAgo(yv.Uploaded)} {
		if s != "" {
			meta = append(meta, s)
		}
	}
	if len(meta) > 0 {
		ui.DrawText(info.img, f.callout, 60, ty, sideGrey, visual(strings.Join(meta, " · ")))
	}
	parts = append(parts, info.seal())
	return parts
}

// videoSideTouch: a finger on the panel scrolls the list (once a frame, with a fling); a tap
// presses its buttons. Caller holds drawMu. True if the panel took the touch.
func (c *console) videoSideTouch(p TouchPoint, x, y int) bool {
	v := c.vid
	t := &v.touch
	sd := &v.side
	switch {
	case p.Down:
		if !sd.open || x < c.s.fbW-sideW {
			return false
		}
		sd.glide.drop() // a finger on a moving list catches it
		t.kind, t.startVal = "side", sd.off
		return true
	case t.kind != "side":
		return false
	case p.Moved:
		dy := y - t.y0
		if !t.moved && abs(dy) < 14 {
			return true
		}
		if !t.moved {
			t.moved, t.y0, dy = true, y, 0 // from where the slop ended: no jump
			t.startVal = sd.off
		}
		sd.off = min(max(t.startVal-dy, 0), c.sideMaxOff())
		c.onFrame(&v.gest, func() {
			c.videoRedraw()
			c.videoSideMore()
		})
		return true
	case p.Up:
		if t.moved {
			vel := -t.velY()
			if abs(int(vel)) > 200 {
				c.videoGlide(&sd.glide, flingMotion(float64(sd.off), vel, 0, float64(c.sideMaxOff())), func(o int) {
					sd.off = min(max(o, 0), c.sideMaxOff())
					c.videoSideMore()
				})
			}
			return true
		}
		for _, b := range v.buttons {
			if (image.Point{x, y}).In(b.r) {
				c.videoTap(b.id)
				return true
			}
		}
		return true
	}
	return true
}

// videoGlide moves something on its own after the finger lifts (a fling), one step a frame,
// until the motion ends or a finger stops it (j.drop). Caller holds drawMu.
func (c *console) videoGlide(j *frameJob, motion func(float64) (float64, bool), set func(int)) {
	c.videoGlideWith(j, c.videoRedraw, motion, set)
}

// videoGlideWith is videoGlide drawing each step with draw (only the rows that move).
func (c *console) videoGlideWith(j *frameJob, draw func(), motion func(float64) (float64, bool), set func(int)) {
	v := c.vid
	t0 := time.Now()
	var step func()
	step = func() {
		if c.vid != v {
			return
		}
		x, done := motion(time.Since(t0).Seconds())
		set(int(x))
		draw()
		if !done {
			c.onFrame(j, step)
		}
	}
	c.onFrame(j, step)
}

// noteMove keeps the finger's speed (pixels a second, smoothed) for flings.
func (t *videoTouch) noteMove(x, y int) {
	now := time.Now()
	if !t.lastAt.IsZero() {
		if dt := now.Sub(t.lastAt).Seconds(); dt > 0.002 {
			t.vx = 0.6*float64(x-t.lx)/dt + 0.4*t.vx
			t.vy = 0.6*float64(y-t.ly)/dt + 0.4*t.vy
		}
	}
	t.lx, t.ly, t.lastAt = x, y, now
}

// velY/velX: the finger's speed at the lift (0 if it had stopped before lifting).
func (t *videoTouch) velY() float64 {
	if time.Since(t.lastAt) > 90*time.Millisecond {
		return 0
	}
	return t.vy
}

func (t *videoTouch) velX() float64 {
	if time.Since(t.lastAt) > 90*time.Millisecond {
		return 0
	}
	return t.vx
}
