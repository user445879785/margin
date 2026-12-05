// Package upscale enlarges photos, e.g. 1080p (1920x1080) to 8K (7680x4320).
//
// It is classic resampling, not AI: Lanczos-3 in both directions, a light sharpening of the
// brightness before enlarging, and anti-ringing (each new pixel is kept within the range of the
// four original pixels around it, so edges stay crisp without bright or dark halos). It can't
// invent detail the photo doesn't have; it gives the cleanest, sharpest enlargement the tablet's
// processor can make. The result is 4:2:0 YCbCr (what a JPEG stores), so an 8K picture takes
// about 50 MB of memory instead of 133 MB as RGBA.
package upscale

import (
	"image"
	"image/color"
	"math"
	"runtime"
	"sync"
)

// 8K UHD.
const (
	Long  = 7680
	Short = 4320
)

// TargetSize is the size of w x h enlarged to fit 8K, keeping its shape: landscape pictures fit
// 7680x4320, portrait ones 4320x7680. 1920x1080 gives exactly 7680x4320.
func TargetSize(w, h int) (int, int) {
	if w <= 0 || h <= 0 {
		return 0, 0
	}
	bw, bh := Long, Short
	if h > w {
		bw, bh = Short, Long
	}
	s := math.Min(float64(bw)/float64(w), float64(bh)/float64(h))
	dw := int(math.Round(float64(w) * s))
	dh := int(math.Round(float64(h) * s))
	if dw > bw {
		dw = bw
	}
	if dh > bh {
		dh = bh
	}
	return max(dw, 1), max(dh, 1)
}

// plane is one channel as floats, 0..255.
type plane struct {
	w, h int
	p    []float32
}

// planes splits a picture into brightness (Y) and colour (Cb, Cr) planes at its own size.
func planes(src image.Image) (y, cb, cr plane) {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	y = plane{w, h, make([]float32, w*h)}
	cb = plane{w, h, make([]float32, w*h)}
	cr = plane{w, h, make([]float32, w*h)}
	parallel(h, func(r0, r1 int) {
		for j := r0; j < r1; j++ {
			sy := b.Min.Y + j
			o := j * w
			switch m := src.(type) {
			case *image.YCbCr:
				for i := 0; i < w; i++ {
					sx := b.Min.X + i
					y.p[o+i] = float32(m.Y[m.YOffset(sx, sy)])
					ci := m.COffset(sx, sy)
					cb.p[o+i] = float32(m.Cb[ci])
					cr.p[o+i] = float32(m.Cr[ci])
				}
			case *image.Gray:
				for i := 0; i < w; i++ {
					y.p[o+i] = float32(m.Pix[m.PixOffset(b.Min.X+i, sy)])
					cb.p[o+i], cr.p[o+i] = 128, 128
				}
			case *image.RGBA:
				for i := 0; i < w; i++ {
					k := m.PixOffset(b.Min.X+i, sy)
					setYCC(&y, &cb, &cr, o+i, m.Pix[k], m.Pix[k+1], m.Pix[k+2])
				}
			case *image.NRGBA:
				for i := 0; i < w; i++ {
					k := m.PixOffset(b.Min.X+i, sy)
					a := uint32(m.Pix[k+3])
					// Transparent parts go on white, as a photo viewer shows them.
					r := uint8((uint32(m.Pix[k])*a + 255*(255-a)) / 255)
					g := uint8((uint32(m.Pix[k+1])*a + 255*(255-a)) / 255)
					bl := uint8((uint32(m.Pix[k+2])*a + 255*(255-a)) / 255)
					setYCC(&y, &cb, &cr, o+i, r, g, bl)
				}
			default:
				for i := 0; i < w; i++ {
					r, g, bl, a := src.At(b.Min.X+i, sy).RGBA()
					// Premultiplied: put transparency on white.
					r += 0xffff - a
					g += 0xffff - a
					bl += 0xffff - a
					setYCC(&y, &cb, &cr, o+i, uint8(min(r, 0xffff)>>8), uint8(min(g, 0xffff)>>8), uint8(min(bl, 0xffff)>>8))
				}
			}
		}
	})
	return
}

func setYCC(y, cb, cr *plane, k int, r, g, b uint8) {
	yy, u, v := color.RGBToYCbCr(r, g, b)
	y.p[k], cb.p[k], cr.p[k] = float32(yy), float32(u), float32(v)
}

// sharpen is an unsharp mask with a 3x3 blur, done at the photo's own size (cheap), so the
// enlargement starts from crisper edges.
func sharpen(src plane, amount float32) plane {
	w, h := src.w, src.h
	out := plane{w, h, make([]float32, w*h)}
	at := func(i, j int) float32 {
		i = min(max(i, 0), w-1)
		j = min(max(j, 0), h-1)
		return src.p[j*w+i]
	}
	parallel(h, func(r0, r1 int) {
		for j := r0; j < r1; j++ {
			for i := 0; i < w; i++ {
				c := src.p[j*w+i]
				blur := (4*c + 2*(at(i-1, j)+at(i+1, j)+at(i, j-1)+at(i, j+1)) +
					at(i-1, j-1) + at(i+1, j-1) + at(i-1, j+1) + at(i+1, j+1)) / 16
				out.p[j*w+i] = clamp255(c + amount*(c-blur))
			}
		}
	})
	return out
}

func clamp255(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

const taps = 6 // Lanczos-3 when enlarging

// kernel holds, for each new coordinate, the six source positions and their weights.
type kernel struct {
	idx []int32
	wt  []float32
	lo  []int32 // the source pixel just before the new one (for anti-ringing)
}

func lanczos3(x float64) float64 {
	if x == 0 {
		return 1
	}
	if x <= -3 || x >= 3 {
		return 0
	}
	px := math.Pi * x
	return 3 * math.Sin(px) * math.Sin(px/3) / (px * px)
}

func makeKernel(sn, dn int) kernel {
	k := kernel{idx: make([]int32, dn*taps), wt: make([]float32, dn*taps), lo: make([]int32, dn)}
	scale := float64(sn) / float64(dn)
	for i := 0; i < dn; i++ {
		c := (float64(i)+0.5)*scale - 0.5
		f := math.Floor(c)
		k.lo[i] = int32(min(max(int(f), 0), sn-1))
		var sum float64
		ws := make([]float64, taps)
		for t := 0; t < taps; t++ {
			j := int(f) - 2 + t
			ws[t] = lanczos3(c - float64(j))
			sum += ws[t]
			k.idx[i*taps+t] = int32(min(max(j, 0), sn-1))
		}
		for t := 0; t < taps; t++ {
			k.wt[i*taps+t] = float32(ws[t] / sum)
		}
	}
	return k
}

// resample enlarges a plane to dw x dh into out (stride dw). Each new pixel is kept within the
// range of the 2x2 pixels around it in ref (the plane before sharpening), which removes the halos
// that both Lanczos and sharpening would otherwise leave beside edges.
func resample(src, ref plane, dw, dh int, out []uint8) {
	kx := makeKernel(src.w, dw)
	ky := makeKernel(src.h, dh)
	// Across first: every source row becomes dw wide.
	tmp := make([]float32, src.h*dw)
	parallel(src.h, func(r0, r1 int) {
		for j := r0; j < r1; j++ {
			row := src.p[j*src.w : (j+1)*src.w]
			dst := tmp[j*dw : (j+1)*dw]
			for i := 0; i < dw; i++ {
				ix := kx.idx[i*taps : i*taps+taps]
				wt := kx.wt[i*taps : i*taps+taps]
				dst[i] = row[ix[0]]*wt[0] + row[ix[1]]*wt[1] + row[ix[2]]*wt[2] +
					row[ix[3]]*wt[3] + row[ix[4]]*wt[4] + row[ix[5]]*wt[5]
			}
		}
	})
	// Then down: each new row from six widened rows.
	parallel(dh, func(r0, r1 int) {
		for j := r0; j < r1; j++ {
			iy := ky.idx[j*taps : j*taps+taps]
			wt := ky.wt[j*taps : j*taps+taps]
			r := [taps][]float32{}
			for t := 0; t < taps; t++ {
				r[t] = tmp[int(iy[t])*dw : (int(iy[t])+1)*dw]
			}
			y0 := int(ky.lo[j])
			y1 := min(y0+1, src.h-1)
			s0 := ref.p[y0*src.w : (y0+1)*src.w]
			s1 := ref.p[y1*src.w : (y1+1)*src.w]
			dst := out[j*dw : (j+1)*dw]
			for i := 0; i < dw; i++ {
				v := r[0][i]*wt[0] + r[1][i]*wt[1] + r[2][i]*wt[2] +
					r[3][i]*wt[3] + r[4][i]*wt[4] + r[5][i]*wt[5]
				x0 := int(kx.lo[i])
				x1 := min(x0+1, src.w-1)
				a, b, c, d := s0[x0], s0[x1], s1[x0], s1[x1]
				lo := min(a, b, c, d)
				hi := max(a, b, c, d)
				if v < lo {
					v = lo
				} else if v > hi {
					v = hi
				}
				dst[i] = uint8(v + 0.5)
			}
		}
	})
}

// Sharpen is how much the brightness is sharpened before enlarging (0 = none).
var Sharpen float32 = 0.6

// Upscale enlarges src to dw x dh. The result is a 4:2:0 YCbCr picture, ready for jpeg.Encode.
func Upscale(src image.Image, dw, dh int) *image.YCbCr {
	y, cb, cr := planes(src)
	ys := y
	if Sharpen > 0 {
		ys = sharpen(y, Sharpen)
	}
	out := image.NewYCbCr(image.Rect(0, 0, dw, dh), image.YCbCrSubsampleRatio420)
	resample(ys, y, dw, dh, out.Y)
	y, ys = plane{}, plane{} // let the collector have them before the colour planes are done
	cw, ch := (dw+1)/2, (dh+1)/2
	resample(cb, cb, cw, ch, out.Cb)
	resample(cr, cr, cw, ch, out.Cr)
	return out
}

// parallel splits n rows across the processor's threads.
func parallel(n int, f func(r0, r1 int)) {
	workers := runtime.NumCPU()
	if workers > n {
		workers = n
	}
	if workers <= 1 {
		f(0, n)
		return
	}
	var wg sync.WaitGroup
	step := (n + workers - 1) / workers
	for r0 := 0; r0 < n; r0 += step {
		r1 := min(r0+step, n)
		wg.Add(1)
		go func(r0, r1 int) {
			defer wg.Done()
			f(r0, r1)
		}(r0, r1)
	}
	wg.Wait()
}
