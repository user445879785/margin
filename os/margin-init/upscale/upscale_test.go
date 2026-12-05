package upscale

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

func TestTargetSize(t *testing.T) {
	for _, c := range []struct{ w, h, dw, dh int }{
		{1920, 1080, 7680, 4320},
		{1080, 1920, 4320, 7680},
		{1280, 720, 7680, 4320},
		{4000, 3000, 5760, 4320},
		{1000, 1000, 4320, 4320},
	} {
		dw, dh := TargetSize(c.w, c.h)
		if dw != c.dw || dh != c.dh {
			t.Errorf("%dx%d: got %dx%d, want %dx%d", c.w, c.h, dw, dh, c.dw, c.dh)
		}
	}
}

// A flat colour stays that colour, and a sharp edge stays sharp with no halo past either side.
func TestUpscaleEdgeNoHalo(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 64, 36))
	for y := 0; y < 36; y++ {
		for x := 0; x < 64; x++ {
			c := color.RGBA{30, 60, 200, 255}
			if x >= 32 {
				c = color.RGBA{240, 230, 20, 255}
			}
			src.Set(x, y, c)
		}
	}
	out := Upscale(src, 256, 144)
	if out.Bounds().Dx() != 256 || out.Bounds().Dy() != 144 {
		t.Fatalf("size %v", out.Bounds())
	}
	ly, _, _ := color.RGBToYCbCr(30, 60, 200)
	hy, _, _ := color.RGBToYCbCr(240, 230, 20)
	row := out.Y[70*out.YStride : 70*out.YStride+256]
	for x, v := range row {
		if v < ly || v > hy {
			t.Fatalf("x %d: brightness %d outside %d..%d (halo)", x, v, ly, hy)
		}
	}
	if row[10] != ly || row[245] != hy {
		t.Errorf("flat areas changed: %d %d", row[10], row[245])
	}
	// The edge is at x 128; it must go from one side to the other within a few pixels.
	if row[124] != ly || row[132] != hy {
		t.Errorf("edge too soft: %v", row[120:136])
	}
}

func TestOrientation(t *testing.T) {
	var buf bytes.Buffer
	jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 4, 2)), nil)
	plain := buf.Bytes()
	if o := Orientation(plain); o != 1 {
		t.Fatalf("no exif: %d", o)
	}
	// SOI + APP1 Exif (little-endian TIFF, one entry: orientation 6) + the rest.
	tiff := []byte{'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 0x12, 0x01, 3, 0, 1, 0, 0, 0, 6, 0, 0, 0, 0, 0, 0, 0}
	seg := append([]byte("Exif\x00\x00"), tiff...)
	app1 := append([]byte{0xFF, 0xE1, byte((len(seg) + 2) >> 8), byte(len(seg) + 2)}, seg...)
	withExif := append(append([]byte{0xFF, 0xD8}, app1...), plain[2:]...)
	if o := Orientation(withExif); o != 6 {
		t.Fatalf("got %d, want 6", o)
	}
	m, _ := jpeg.Decode(bytes.NewReader(withExif))
	if b := Orient(m, 6).Bounds(); b.Dx() != 2 || b.Dy() != 4 {
		t.Fatalf("turned size %v", b)
	}
}

func BenchmarkUpscale1080To8K(b *testing.B) {
	src := image.NewYCbCr(image.Rect(0, 0, 1920, 1080), image.YCbCrSubsampleRatio420)
	for i := range src.Y {
		src.Y[i] = uint8(i * 7)
	}
	for i := 0; i < b.N; i++ {
		Upscale(src, 7680, 4320)
	}
}
