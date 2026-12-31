package main

import (
	"bytes"
	"context"
	"image"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	xdraw "golang.org/x/image/draw"
)

// The titles' own lettering (metahub's logos): pictures with nothing behind the letters, drawn
// over the wide picture, kept on the tablet. Until one is here, or when a title has none, its
// name is written.

type logoBook struct {
	mu   sync.Mutex
	imgs map[string]*image.RGBA // nil: there's none, or it's on its way
	sem  chan struct{}
}

var logos = &logoBook{imgs: map[string]*image.RGBA{}, sem: make(chan struct{}, 3)}

const logoW, logoH = 600, 208

func (b *logoBook) get(u string) *image.RGBA {
	if u == "" {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if img, asked := b.imgs[u]; asked {
		return img
	}
	if len(b.imgs) > 60 {
		clear(b.imgs)
	}
	b.imgs[u] = nil
	go b.load(coverDir, u)
	return nil
}

func (b *logoBook) load(dir, u string) {
	b.sem <- struct{}{}
	defer func() { <-b.sem }()
	file := filepath.Join(dir, "logo-"+hash(u))
	raw, err := os.ReadFile(file)
	if err != nil {
		if noneKnown(dir, u) {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		resp, err := webGetCtx(ctx, u)
		if err != nil {
			if coverGone(err) {
				markNone(dir, u)
			} else { // no internet: asked again the next time it's drawn
				time.AfterFunc(time.Minute, func() { b.mu.Lock(); delete(b.imgs, u); b.mu.Unlock() })
			}
			return
		}
		raw, err = io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if err != nil {
			return
		}
		os.MkdirAll(dir, 0o755)
		os.WriteFile(file, raw, 0o644)
	}
	img := fitLogo(raw)
	if img == nil {
		os.Remove(file)
		markNone(dir, u)
		return
	}
	b.mu.Lock()
	b.imgs[u] = img
	b.mu.Unlock()
	covers.mu.Lock()
	loaded := covers.loaded
	covers.mu.Unlock()
	if loaded != nil {
		loaded(u)
	}
}

// fitLogo scales the lettering into its box; dark letters, lost on a dark picture, turn white.
func fitLogo(raw []byte) *image.RGBA {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width < 8 || cfg.Height < 4 || cfg.Width*cfg.Height > 16<<20 {
		return nil
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	k := min(float64(logoW)/float64(cfg.Width), float64(logoH)/float64(cfg.Height))
	img := image.NewRGBA(image.Rect(0, 0, max(int(float64(cfg.Width)*k), 1), max(int(float64(cfg.Height)*k), 1)))
	xdraw.ApproxBiLinear.Scale(img, img.Rect, src, src.Bounds(), xdraw.Src, nil)
	light, cover := 0, 0
	for i := 0; i < len(img.Pix); i += 4 { // the colours are already times their cover
		light += (int(img.Pix[i])*3 + int(img.Pix[i+1])*6 + int(img.Pix[i+2])) / 10
		cover += int(img.Pix[i+3])
	}
	if cover > 0 && float64(light)/float64(cover) < 0.22 {
		for i := 0; i < len(img.Pix); i += 4 {
			a := img.Pix[i+3]
			img.Pix[i], img.Pix[i+1], img.Pix[i+2] = a, a, a
		}
	}
	return img
}

// pxLogo draws a title's lettering at the foot of box, or its name.
func pxLogo(img *image.RGBA, it metaItem, u string, box image.Rectangle, left bool) {
	lg := logos.get(u)
	if lg == nil {
		f := pxf()
		face := f.large
		if box.Dy() < 160 {
			face = f.title
		}
		if left {
			apText(img, face, box.Min.X, box.Max.Y-14, pxWhite, clip(face, it.Name, 900))
			return
		}
		ls := wrapText(face, it.Name, img.Rect.Dx()-160)
		if len(ls) > 2 {
			ls = ls[:2]
		}
		y := box.Max.Y - len(ls)*78
		for _, l := range ls {
			apTextCenter(img, face, (box.Min.X+box.Max.X)/2, y+39, pxWhite, l)
			y += 78
		}
		return
	}
	k := min(float64(box.Dx())/float64(lg.Rect.Dx()), float64(box.Dy())/float64(lg.Rect.Dy()), 1)
	w, h := int(float64(lg.Rect.Dx())*k), int(float64(lg.Rect.Dy())*k)
	x := box.Min.X
	if !left {
		x += (box.Dx() - w) / 2
	}
	r := image.Rect(x, box.Max.Y-h, x+w, box.Max.Y)
	if w == lg.Rect.Dx() && h == lg.Rect.Dy() {
		xdraw.Draw(img, r, lg, image.Point{}, xdraw.Over)
		return
	}
	small := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.ApproxBiLinear.Scale(small, small.Rect, lg, lg.Rect, xdraw.Src, nil)
	xdraw.Draw(img, r, small, image.Point{}, xdraw.Over)
}

// newestFirst sorts titles by year, the latest first.
func newestFirst(items []metaItem) []metaItem {
	out := append([]metaItem(nil), items...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].ReleaseInfo > out[j].ReleaseInfo })
	return out
}
