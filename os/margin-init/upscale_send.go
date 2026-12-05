package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	_ "golang.org/x/image/webp"

	"margin-init/upscale"
)

// Photos to 8K: the phone page (sendbooks.go) has a card where a photo is picked; the tablet
// enlarges it to fit 7680x4320 (upscale package), saves it in Pictures/Margin 8K and the phone
// downloads it. Also `margin-init upscale <in> [out]` in the Terminal.

var upscaleDir = "/data/media/0/Pictures/Margin 8K"

const (
	maxUpscaleUpload = 40 << 20 // a photo file
	maxUpscalePixels = 40e6     // source pixels (decoding takes 4 bytes each)
)

// One at a time: an 8K picture takes ~50 MB plus the work planes, on a 32-bit tablet.
var upscaleMu sync.Mutex

type upscaleResult struct {
	Name          string  `json:"name"`
	W, H, DW, DH  int     `json:"-"`
	Secs          float64 `json:"secs"`
	Bytes         int64   `json:"bytes"`
	SrcSize, Size string
}

var errAlready8K = errors.New("this photo is already 8K or bigger")

// upscaleBytes decodes a photo, turns it upright, enlarges it to 8K and writes a JPEG to out.
func upscaleBytes(data []byte, out io.Writer) (r upscaleResult, err error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return r, fmt.Errorf("not a photo the tablet can read (JPEG, PNG, WebP or GIF): %w", err)
	}
	if float64(cfg.Width)*float64(cfg.Height) > maxUpscalePixels {
		return r, fmt.Errorf("the photo is too big (%dx%d)", cfg.Width, cfg.Height)
	}
	upscaleMu.Lock()
	defer upscaleMu.Unlock()
	defer debug.FreeOSMemory() // hand the big planes back at once
	start := time.Now()
	m, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return r, fmt.Errorf("couldn't read the photo: %w", err)
	}
	m = upscale.Orient(m, upscale.Orientation(data))
	b := m.Bounds()
	r.W, r.H = b.Dx(), b.Dy()
	r.DW, r.DH = upscale.TargetSize(r.W, r.H)
	if r.DW <= r.W || r.DH <= r.H {
		return r, errAlready8K
	}
	big := upscale.Upscale(m, r.DW, r.DH)
	m = nil
	if err := jpeg.Encode(out, big, &jpeg.Options{Quality: 92}); err != nil {
		return r, err
	}
	r.Secs = time.Since(start).Seconds()
	r.SrcSize = fmt.Sprintf("%dx%d", r.W, r.H)
	r.Size = fmt.Sprintf("%dx%d", r.DW, r.DH)
	return r, nil
}

// upscaleName is "<photo name>-8K.jpg", safe, and free in dir.
func upscaleName(dir, name string) string {
	base := strings.TrimSuffix(safeBookName(name), ".epub")
	base = strings.TrimSuffix(base, filepath.Ext(base))
	if base == "" || base == "book" {
		base = "photo"
	}
	p := filepath.Join(dir, base+"-8K.jpg")
	for i := 2; ; i++ {
		if _, err := os.Stat(p); os.IsNotExist(err) {
			return p
		}
		p = filepath.Join(dir, fmt.Sprintf("%s-8K (%d).jpg", base, i))
	}
}

// upscalePost takes one photo from the phone page and answers with where its 8K copy is.
func (c *console) upscalePost(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	reply := func(code int, v map[string]any) {
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	if r.Method != http.MethodPost {
		reply(http.StatusMethodNotAllowed, map[string]any{"error": "POST a photo here"})
		return
	}
	if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
		reply(http.StatusForbidden, map[string]any{"error": "only this page can send photos"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUpscaleUpload+(1<<20))
	f, hdr, err := r.FormFile("photo")
	if err != nil {
		reply(http.StatusBadRequest, map[string]any{"error": "send the photo as a form upload (at most 40 MB)"})
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, maxUpscaleUpload+1))
	f.Close()
	if err != nil || len(data) > maxUpscaleUpload {
		reply(http.StatusOK, map[string]any{"error": "the photo didn't arrive whole (at most 40 MB)"})
		return
	}
	if err := os.MkdirAll(upscaleDir, 0o755); err != nil {
		reply(http.StatusOK, map[string]any{"error": "can't make the Pictures folder: " + err.Error()})
		return
	}
	path := upscaleName(upscaleDir, hdr.Filename)
	tmp := path + ".part"
	out, err := os.Create(tmp)
	if err != nil {
		reply(http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	res, err := upscaleBytes(data, out)
	data = nil
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		log.Printf("upscale: %s: %v", hdr.Filename, err)
		reply(http.StatusOK, map[string]any{"error": "The tablet couldn't enlarge it: " + err.Error()})
		return
	}
	if st, err := os.Stat(path); err == nil {
		res.Bytes = st.Size()
	}
	res.Name = filepath.Base(path)
	log.Printf("upscale: %s %s -> %s in %.1f s (%d KB)", hdr.Filename, res.SrcSize, res.Size, res.Secs, res.Bytes>>10)
	go func() {
		drawMu.Lock()
		defer drawMu.Unlock()
		c.toastMsg("8K photo saved: " + res.Name)
	}()
	reply(http.StatusOK, map[string]any{"ok": true, "name": res.Name, "url": "/upscaled/" + url.PathEscape(res.Name),
		"from": res.SrcSize, "size": res.Size, "secs": res.Secs, "bytes": res.Bytes})
}

// upscaledGet sends back a photo made by upscalePost.
func upscaledGet(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(strings.TrimPrefix(r.URL.Path, "/upscaled/"))
	if name == "." || name == "/" || !strings.HasSuffix(name, ".jpg") {
		http.NotFound(w, r)
		return
	}
	if r.URL.Query().Get("save") != "" {
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	}
	http.ServeFile(w, r, filepath.Join(upscaleDir, name))
}

// runUpscale is `margin-init upscale <in> [out]`.
func runUpscale(args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: upscale <photo> [out.jpg]   (enlarges to 8K: 7680x4320)")
		return 2
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	outPath := strings.TrimSuffix(args[0], filepath.Ext(args[0])) + "-8K.jpg"
	if len(args) > 1 {
		outPath = args[1]
	}
	f, err := os.Create(outPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	res, err := upscaleBytes(data, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(outPath)
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("%s: %s -> %s in %.1f s\n", outPath, res.SrcSize, res.Size, res.Secs)
	return 0
}
