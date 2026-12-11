package main

import (
	"context"
	"fmt"
	"image"
	"image/draw"
	_ "image/jpeg"
	"io"
	"net/http"
	"sync"
	"time"
)

// YouTube's storyboards: the little pictures YouTube's own seek bar shows, a few sheets of
// pictures in a grid, each sheet covering a stretch of the video. yt-dlp lists them as
// formats ("sb0", ...: protocol mhtml, rows x columns, one fragment per sheet). With them the
// whole video's previews come in a handful of small JPEGs (2026-12-11, user: "the preview is
// only showing images in the first minutes, not the whole video": each preview was an ffmpeg
// run over the network, a few seconds each, and far ones timed out).

type ytFragment struct {
	URL      string  `json:"url"`
	Duration float64 `json:"duration"`
}

// storyboard is one storyboard format: cells of w x h, rows x cols on each sheet.
type storyboard struct {
	w, h, rows, cols int
	frags            []ytFragment

	mu     sync.Mutex
	sheets map[int]*image.RGBA // decoded sheets, a few kept
	order  []int
}

// ytStoryboard picks the storyboard with the biggest cells up to 320 wide (nil if none).
func ytStoryboard(formats []ytFormat) *storyboard {
	var best *ytFormat
	for i := range formats {
		f := &formats[i]
		if f.Rows <= 0 || f.Columns <= 0 || len(f.Fragments) == 0 || f.Width <= 0 || f.Height <= 0 {
			continue
		}
		if f.Protocol != "mhtml" && f.Note != "storyboard" {
			continue
		}
		if f.Width > 320 {
			continue
		}
		if best == nil || f.Width > best.Width {
			best = f
		}
	}
	if best == nil {
		return nil
	}
	return &storyboard{w: best.Width, h: best.Height, rows: best.Rows, cols: best.Columns, frags: best.Fragments}
}

// cellAt: the sheet and the cell on it showing time t.
func (sb *storyboard) cellAt(t float64) (sheet, col, row int, ok bool) {
	start := 0.0
	n := sb.rows * sb.cols
	for i, f := range sb.frags {
		if t < start+f.Duration || i == len(sb.frags)-1 {
			if f.Duration <= 0 {
				return 0, 0, 0, false
			}
			k := int((t - start) / (f.Duration / float64(n)))
			k = min(max(k, 0), n-1)
			return i, k % sb.cols, k / sb.cols, true
		}
		start += f.Duration
	}
	return 0, 0, 0, false
}

// sheet gives sheet i, fetched once (the newest 6 are kept).
func (sb *storyboard) sheet(ctx context.Context, i int) (*image.RGBA, error) {
	sb.mu.Lock()
	if img := sb.sheets[i]; img != nil {
		sb.mu.Unlock()
		return img, nil
	}
	sb.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", sb.frags[i].URL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := relayClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("storyboard sheet: %s", resp.Status)
	}
	pic, _, err := image.Decode(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	img := image.NewRGBA(image.Rect(0, 0, pic.Bounds().Dx(), pic.Bounds().Dy()))
	draw.Draw(img, img.Rect, pic, pic.Bounds().Min, draw.Src)
	sb.mu.Lock()
	if sb.sheets == nil {
		sb.sheets = map[int]*image.RGBA{}
	}
	sb.sheets[i] = img
	sb.order = append(sb.order, i)
	if len(sb.order) > 6 {
		delete(sb.sheets, sb.order[0])
		sb.order = sb.order[1:]
	}
	sb.mu.Unlock()
	return img, nil
}

// grab is the preview picture at t, w x h (nil if it can't).
func (sb *storyboard) grab(ctx context.Context, t float64, w, h int) *image.RGBA {
	i, col, row, ok := sb.cellAt(t)
	if !ok {
		return nil
	}
	sheet, err := sb.sheet(ctx, i)
	if err != nil {
		return nil
	}
	cell := image.Rect(col*sb.w, row*sb.h, (col+1)*sb.w, (row+1)*sb.h).Intersect(sheet.Rect)
	if cell.Empty() {
		return nil
	}
	return scaleBilinear(sheet.SubImage(cell).(*image.RGBA), w, h)
}

// scaleBilinear scales src to w x h (smooth enough for a small preview).
func scaleBilinear(src *image.RGBA, w, h int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	sw, sh := src.Rect.Dx(), src.Rect.Dy()
	for y := 0; y < h; y++ {
		fy := (float64(y)+0.5)*float64(sh)/float64(h) - 0.5
		y0 := min(max(int(fy), 0), sh-1)
		y1 := min(y0+1, sh-1)
		wy := fy - float64(int(fy))
		if fy < 0 {
			wy = 0
		}
		for x := 0; x < w; x++ {
			fx := (float64(x)+0.5)*float64(sw)/float64(w) - 0.5
			x0 := min(max(int(fx), 0), sw-1)
			x1 := min(x0+1, sw-1)
			wx := fx - float64(int(fx))
			if fx < 0 {
				wx = 0
			}
			o := dst.PixOffset(x, y)
			for ch := 0; ch < 3; ch++ {
				p := func(xx, yy int) float64 {
					return float64(src.Pix[src.PixOffset(src.Rect.Min.X+xx, src.Rect.Min.Y+yy)+ch])
				}
				v := (p(x0, y0)*(1-wx)+p(x1, y0)*wx)*(1-wy) + (p(x0, y1)*(1-wx)+p(x1, y1)*wx)*wy
				dst.Pix[o+ch] = uint8(v + 0.5)
			}
			dst.Pix[o+3] = 255
		}
	}
	return dst
}
