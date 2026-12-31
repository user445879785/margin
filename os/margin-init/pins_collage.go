package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"log"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/math/f64"

	"margin-init/fonts"
	"margin-init/ui"
)

// A list's collage (a vision board): its pictures laid out on one, drawn here and saved as a
// JPEG. Where each picture goes is worked out once and kept with the list, so changing two
// pictures' places moves only those two.

type pinCollage struct {
	Shape   string             `json:"shape"` // portrait, landscape, square
	Style   string             `json:"style"` // mosaic, grid, scrapbook
	Gap     int                `json:"gap"`   // between pictures, in the picture's pixels
	Round   bool               `json:"round,omitempty"`
	Back    int                `json:"back"` // pinBacks
	Title   string             `json:"title,omitempty"`
	Seed    int64              `json:"seed"`
	Pins    []string           `json:"pins"`              // the pictures (pin.key), in their places' order
	Weights map[string]float64 `json:"weights,omitempty"` // how much bigger than the others
	Slots   []pinSlot          `json:"slots,omitempty"`
}

// pinSlot is a picture's place, in the picture's pixels. Rot: turned, in degrees.
type pinSlot struct {
	X, Y, W, H int
	Rot        float64 `json:",omitempty"`
}

func (s pinSlot) rect() image.Rectangle { return image.Rect(s.X, s.Y, s.X+s.W, s.Y+s.H) }

const (
	collageMost  = 30 // pictures in one collage
	collageFirst = 16 // ...and how many it begins with
)

var collageDir = "/data/media/0/Pictures/Margin Collages"

type pinBack struct {
	name string
	col  color.RGBA
}

var pinBacks = []pinBack{
	{"White", rgb(0xffffff)}, {"Cream", rgb(0xf3ebdf)}, {"Blush", rgb(0xf2d5d3)}, {"Sage", rgb(0xb9c4ae)},
	{"Sky", rgb(0xc3d5e3)}, {"Navy", rgb(0x1d2b45)}, {"Black", rgb(0x0c0c0e)},
}

var collageShapes = []struct {
	id, label string
	w, h      int
}{{"portrait", "Portrait", 1200, 1920}, {"landscape", "Landscape", 1920, 1200}, {"square", "Square", 1600, 1600}}

func (cg *pinCollage) size() (w, h int) {
	for _, s := range collageShapes {
		if s.id == cg.Shape {
			return s.w, s.h
		}
	}
	return collageShapes[0].w, collageShapes[0].h
}

func (cg *pinCollage) back() color.RGBA {
	return pinBacks[min(max(cg.Back, 0), len(pinBacks)-1)].col
}

func (cg *pinCollage) clone() *pinCollage {
	n := *cg
	n.Pins = append([]string(nil), cg.Pins...)
	n.Slots = append([]pinSlot(nil), cg.Slots...)
	n.Weights = map[string]float64{}
	for k, v := range cg.Weights {
		n.Weights[k] = v
	}
	return &n
}

func newPinCollage(l *pinList) *pinCollage {
	cg := &pinCollage{Shape: "portrait", Style: "mosaic", Gap: 14, Title: l.Name, Seed: 1, Weights: map[string]float64{}}
	for _, p := range l.Pins[:min(len(l.Pins), collageFirst)] {
		cg.Pins = append(cg.Pins, p.key())
	}
	return cg
}

// fit drops the pictures the list no longer has, and lays out again if any went.
func (cg *pinCollage) fit(l *pinList) {
	var kept []string
	for _, k := range cg.Pins {
		if l.find(k) >= 0 {
			kept = append(kept, k)
		}
	}
	if len(kept) != len(cg.Pins) || len(cg.Slots) != len(kept) {
		cg.Pins = kept
		cg.arrange(l)
	}
}

func (cg *pinCollage) shuffle(l *pinList) {
	cg.Seed++
	r := rand.New(rand.NewSource(cg.Seed))
	r.Shuffle(len(cg.Pins), func(i, j int) { cg.Pins[i], cg.Pins[j] = cg.Pins[j], cg.Pins[i] })
	cg.arrange(l)
}

const collageTitleH = 150

// arrange works out every picture's place.
func (cg *pinCollage) arrange(l *pinList) {
	w, h := cg.size()
	area := image.Rect(cg.Gap, cg.Gap, w-cg.Gap, h-cg.Gap)
	if cg.Title != "" {
		area.Min.Y = collageTitleH
	}
	n := len(cg.Pins)
	cg.Slots = nil
	if n == 0 {
		return
	}
	asp, weight := make([]float64, n), make([]float64, n)
	for i, k := range cg.Pins {
		asp[i], weight[i] = 0.75, 1
		if at := l.find(k); at >= 0 && l.Pins[at].H > 0 {
			asp[i] = min(max(float64(l.Pins[at].W)/float64(l.Pins[at].H), 0.4), 2.5)
		}
		if v := cg.Weights[k]; v > 0 {
			weight[i] = v
		}
	}
	r := rand.New(rand.NewSource(cg.Seed))
	switch cg.Style {
	case "grid":
		cg.Slots = gridSlots(area, cg.Gap, n)
	case "scrapbook":
		cg.Slots = scrapSlots(area, asp, weight, r)
	default:
		cg.Slots = mosaicSlots(area, cg.Gap, asp, weight, r)
	}
}

// gridSlots are cells of one size; a last row with fewer has wider ones.
func gridSlots(area image.Rectangle, gap, n int) []pinSlot {
	bestCols, best := 1, math.Inf(1)
	for cols := 1; cols <= n; cols++ {
		rows := (n + cols - 1) / cols
		cell := (float64(area.Dx()) / float64(cols)) / (float64(area.Dy()) / float64(rows))
		score := math.Abs(math.Log(cell/0.85)) + 0.6*float64(rows*cols-n)/float64(cols)
		if score < best {
			best, bestCols = score, cols
		}
	}
	rows := (n + bestCols - 1) / bestCols
	var out []pinSlot
	for i := range n {
		row, in := i/bestCols, bestCols
		if row == rows-1 {
			in = n - row*bestCols
		}
		col := i - row*bestCols
		x0, x1 := area.Min.X+col*(area.Dx()+gap)/in, area.Min.X+(col+1)*(area.Dx()+gap)/in-gap
		y0, y1 := area.Min.Y+row*(area.Dy()+gap)/rows, area.Min.Y+(row+1)*(area.Dy()+gap)/rows-gap
		out = append(out, pinSlot{X: x0, Y: y0, W: x1 - x0, H: y1 - y0})
	}
	return out
}

// mosaicSlots cuts area into one rectangle a picture, each close to its picture's own shape so
// that hardly any of it is cut off. The area is cut in two again and again, at random; a cut
// tree's shape follows from its pictures' shapes, and of a few thousand trees the one kept is
// closest to the area's, with every picture about its share of it.
func mosaicSlots(area image.Rectangle, gap int, asp, weight []float64, r *rand.Rand) []pinSlot {
	type node struct {
		a, b int // its two parts, or -1 and the picture
		side bool
		asp  float64
	}
	n := len(asp)
	// Each place holds half the gap around its picture, so the pictures line up at the edges.
	ax, ay := float64(area.Min.X)-float64(gap)/2, float64(area.Min.Y)-float64(gap)/2
	aw, ah := float64(area.Dx()+gap), float64(area.Dy()+gap)
	total := 0.0
	for _, v := range weight {
		total += v
	}
	nodes := make([]node, 0, 2*n)
	var build func(lo, hi int, w, h float64) int
	build = func(lo, hi int, w, h float64) int {
		if hi-lo == 1 {
			nodes = append(nodes, node{a: -1, b: lo, asp: asp[lo]})
			return len(nodes) - 1
		}
		k := lo + 1 + r.Intn(hi-lo-1)
		if hi-lo > 3 && r.Intn(3) > 0 { // mostly near the middle: no long thin strips
			k = lo + (hi-lo)/3 + r.Intn((hi-lo)/3+1)
			k = min(max(k, lo+1), hi-1)
		}
		side := w > h
		if r.Intn(4) == 0 {
			side = !side
		}
		var wa, wb float64
		for i := lo; i < hi; i++ {
			if i < k {
				wa += weight[i]
			} else {
				wb += weight[i]
			}
		}
		t := wa / (wa + wb)
		var a, b int
		var s float64
		if side {
			a, b = build(lo, k, w*t, h), build(k, hi, w*(1-t), h)
			s = nodes[a].asp + nodes[b].asp
		} else {
			a, b = build(lo, k, w, h*t), build(k, hi, w, h*(1-t))
			s = 1 / (1/nodes[a].asp + 1/nodes[b].asp)
		}
		nodes = append(nodes, node{a, b, side, s})
		return len(nodes) - 1
	}
	type box struct{ x, y, w, h float64 }
	at, best := make([]box, n), make([]box, n)
	var place func(i int, b box)
	place = func(i int, b box) {
		nd := nodes[i]
		if nd.a < 0 {
			at[nd.b] = b
			return
		}
		if nd.side {
			t := nodes[nd.a].asp / (nodes[nd.a].asp + nodes[nd.b].asp)
			place(nd.a, box{b.x, b.y, b.w * t, b.h})
			place(nd.b, box{b.x + b.w*t, b.y, b.w * (1 - t), b.h})
			return
		}
		ha, hb := 1/nodes[nd.a].asp, 1/nodes[nd.b].asp
		t := ha / (ha + hb)
		place(nd.a, box{b.x, b.y, b.w, b.h * t})
		place(nd.b, box{b.x, b.y + b.h*t, b.w, b.h * (1 - t)})
	}
	score := math.Inf(1)
	for range 2500 {
		nodes = nodes[:0]
		root := build(0, n, aw, ah)
		place(root, box{ax, ay, aw, ah})
		sum := 0.0
		for i, b := range at {
			cut := math.Log(b.w / b.h / asp[i])
			share := math.Log(b.w * b.h / (aw * ah) * total / weight[i])
			sum += 3*cut*cut + 0.5*share*share
			if m := min(b.w, b.h) / min(aw, ah) * math.Sqrt(float64(n)); m < 0.5 { // too thin to see
				sum += (0.5 - m) * 8
			}
		}
		if sum < score {
			score = sum
			copy(best, at)
		}
	}
	out := make([]pinSlot, n)
	for i, b := range best {
		g := float64(gap) / 2
		x0, y0 := int(math.Round(b.x+g)), int(math.Round(b.y+g))
		x1, y1 := int(math.Round(b.x+b.w-g)), int(math.Round(b.y+b.h-g))
		out[i] = pinSlot{X: x0, Y: y0, W: max(x1-x0, 4), H: max(y1-y0, 4)}
	}
	return out
}

// scrapSlots are prints with a white edge, a little turned, over one another.
func scrapSlots(area image.Rectangle, asp, weight []float64, r *rand.Rand) []pinSlot {
	cells := gridSlots(area, 0, len(asp))
	for i := range cells {
		c := &cells[i]
		cx, cy := float64(c.X)+float64(c.W)/2, float64(c.Y)+float64(c.H)/2
		cx += (r.Float64() - 0.5) * float64(c.W) * 0.16
		cy += (r.Float64() - 0.5) * float64(c.H) * 0.16
		// As big an area as its cell has and a bit more, in the picture's own shape.
		a := float64(c.W*c.H) * 1.08 * weight[i]
		w := math.Sqrt(a * asp[i])
		h := w / asp[i]
		if k := max(w/(float64(c.W)*1.5*math.Sqrt(weight[i])), h/(float64(c.H)*1.5*math.Sqrt(weight[i])), w/float64(area.Dx()), h/float64(area.Dy())); k > 1 {
			w, h = w/k, h/k
		}
		pad := 0.05 * min(w, h) // turned corners stay on the board
		cx = min(max(cx, float64(area.Min.X)+w/2+pad), max(float64(area.Max.X)-w/2-pad, float64(area.Min.X)+w/2))
		cy = min(max(cy, float64(area.Min.Y)+h/2+pad), max(float64(area.Max.Y)-h/2-pad, float64(area.Min.Y)+h/2))
		*c = pinSlot{X: int(cx - w/2), Y: int(cy - h/2), W: int(w), H: int(h), Rot: math.Round((r.Float64()-0.5)*130) / 10}
	}
	return cells
}

// hit is the picture at (x, y) of the collage, the one on top first; -1 for none.
func (cg *pinCollage) hit(x, y int) int {
	for i := len(cg.Slots) - 1; i >= 0; i-- {
		s := cg.Slots[i]
		cx, cy := float64(s.X)+float64(s.W)/2, float64(s.Y)+float64(s.H)/2
		sin, cos := math.Sincos(-s.Rot * math.Pi / 180)
		dx, dy := float64(x)-cx, float64(y)-cy
		if math.Abs(dx*cos-dy*sin) <= float64(s.W)/2 && math.Abs(dx*sin+dy*cos) <= float64(s.H)/2 {
			return i
		}
	}
	return -1
}

// --- drawing it ----------------------------------------------------------------------------------------

// draw paints the collage k times its size. pic gives a picture, nil when it can't be had (its
// place stays grey). fine: for the saved picture, slower and sharper.
func (cg *pinCollage) draw(k float64, fine bool, pic func(key string) image.Image) *image.RGBA {
	w, h := cg.size()
	px := func(v int) int { return int(float64(v)*k + 0.5) }
	img := image.NewRGBA(image.Rect(0, 0, px(w), px(h)))
	bg := cg.back()
	ui.Fill(img, img.Rect, bg)
	var scaler xdraw.Scaler = xdraw.ApproxBiLinear
	if fine {
		scaler = xdraw.BiLinear
	}
	for i, key := range cg.Pins {
		if i >= len(cg.Slots) {
			break
		}
		s := cg.Slots[i]
		r := image.Rect(px(s.X), px(s.Y), px(s.X+s.W), px(s.Y+s.H))
		if r.Empty() {
			continue
		}
		src := pic(key)
		if cg.Style != "scrapbook" {
			if src == nil {
				ui.Fill(img, r, rgb(0x9a9a9e))
			} else {
				scaler.Scale(img, r, src, cropTo(src.Bounds(), r.Dx(), r.Dy()), xdraw.Src, nil)
			}
			if cg.Round {
				pxCut(img, r, px(26), bg)
			}
			continue
		}
		edge := max(px(max(min(s.W, s.H)/22, 8)), 2)
		// The print, with a clear dot around it so its turned edges come out smooth.
		print := image.NewRGBA(image.Rect(0, 0, r.Dx()+2, r.Dy()+2))
		body := print.Rect.Inset(1)
		ui.Fill(print, body, rgb(0xfdfdfb))
		if in := body.Inset(edge); !in.Empty() {
			if src == nil {
				ui.Fill(print, in, rgb(0x9a9a9e))
			} else {
				scaler.Scale(print, in, src, cropTo(src.Bounds(), in.Dx(), in.Dy()), xdraw.Src, nil)
			}
		}
		shade := image.NewRGBA(print.Rect)
		for _, sh := range []struct {
			in int
			a  uint8
		}{{0, 26}, {px(5), 40}} {
			ui.Fill(shade, body.Inset(sh.in), color.RGBA{0, 0, 0, sh.a})
		}
		sin, cos := math.Sincos(s.Rot * math.Pi / 180)
		turn := func(p *image.RGBA, dx, dy float64) {
			hw, hh := float64(p.Rect.Dx())/2, float64(p.Rect.Dy())/2
			cx, cy := float64(r.Min.X+r.Max.X)/2+dx, float64(r.Min.Y+r.Max.Y)/2+dy
			m := f64.Aff3{cos, -sin, cx - cos*hw + sin*hh, sin, cos, cy - sin*hw - cos*hh}
			xdraw.BiLinear.Transform(img, m, p, p.Rect, xdraw.Over, nil)
		}
		turn(shade, 5*k, 9*k)
		turn(print, 0, 0)
	}
	if cg.Title != "" {
		ink := rgb(0x1c1c1e)
		if int(bg.R)*3+int(bg.G)*6+int(bg.B) < 1200 {
			ink = rgb(0xffffff)
		}
		size := 78.0
		face := textFace("inter-bold", fonts.InterBold, true, math.Round(size*k))
		for size > 34 && ui.TextWidth(face, visual(cg.Title)) > px(w-100) {
			size -= 6
			face = textFace("inter-bold", fonts.InterBold, true, math.Round(size*k))
		}
		apTextCenter(img, face, img.Rect.Dx()/2, px(collageTitleH/2+4), ink, clip(face, cg.Title, px(w-80)))
	}
	return img
}

// cropTo is the middle of b in the shape of w x h (a little above the middle when it's cut
// from the top and bottom: faces are there).
func cropTo(b image.Rectangle, w, h int) image.Rectangle {
	if b.Dx()*h > b.Dy()*w {
		cw := max(b.Dy()*w/h, 1)
		b.Min.X += (b.Dx() - cw) / 2
		b.Max.X = b.Min.X + cw
	} else {
		ch := max(b.Dx()*h/w, 1)
		b.Min.Y += (b.Dy() - ch) * 2 / 5
		b.Max.Y = b.Min.Y + ch
	}
	return b
}

func pinDecode(ctx context.Context, u string) (image.Image, error) {
	b, err := pinPicture(ctx, u)
	if err != nil {
		return nil, err
	}
	m, _, err := image.Decode(bytes.NewReader(b))
	if err != nil { // a broken file is fetched again next time
		os.Remove(filepath.Join(pinPicsDir(), hash(u)))
		return nil, err
	}
	return m, nil
}

// pinSmall is a picture for the editor: at most side pixels.
func pinSmall(m image.Image, side int) image.Image {
	b := m.Bounds()
	if d := max(b.Dx(), b.Dy()); d > side {
		out := image.NewRGBA(image.Rect(0, 0, max(b.Dx()*side/d, 1), max(b.Dy()*side/d, 1)))
		xdraw.ApproxBiLinear.Scale(out, out.Rect, m, b, xdraw.Src, nil)
		return out
	}
	return m
}

// saveCollage draws the collage whole and saves it as a JPEG named after the list. It isn't
// saved with a picture missing.
func saveCollage(ctx context.Context, cg *pinCollage, name string) (string, error) {
	defer debug.FreeOSMemory()
	start := time.Now()
	for _, k := range cg.Pins { // all of them on the tablet first
		if _, err := pinPicture(ctx, k); err != nil {
			return "", fmt.Errorf("a picture couldn't be fetched: %s", shortErr(err))
		}
	}
	var bad error
	img := cg.draw(1, true, func(key string) image.Image {
		m, err := pinDecode(ctx, key)
		if err != nil {
			bad = errors.Join(bad, err)
			return nil
		}
		return m
	})
	if bad != nil {
		return "", fmt.Errorf("a picture can't be read: %s", shortErr(bad))
	}
	if err := os.MkdirAll(collageDir, 0o755); err != nil {
		return "", err
	}
	base := safeFileName(name)
	path := filepath.Join(collageDir, base+".jpg")
	for n := 2; ; n++ {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			break
		}
		path = filepath.Join(collageDir, fmt.Sprintf("%s %d.jpg", base, n))
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 92}); err != nil {
		return "", err
	}
	if err := os.WriteFile(path+".part", b.Bytes(), 0o644); err != nil {
		os.Remove(path + ".part")
		return "", err
	}
	if err := os.Rename(path+".part", path); err != nil {
		return "", err
	}
	log.Printf("pins: collage of %d pictures saved in %.1f s (%d KB)", len(cg.Pins), time.Since(start).Seconds(), b.Len()>>10)
	return path, nil
}
