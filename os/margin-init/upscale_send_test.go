package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A 1080p photo sent from the phone page comes back as a 7680x4320 JPEG.
func TestUpscaleFromPhone(t *testing.T) {
	upscaleDir = t.TempDir()
	src := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	for y := 0; y < 1080; y++ {
		for x := 0; x < 1920; x++ {
			src.Set(x, y, color.RGBA{uint8(x), uint8(y), uint8(x ^ y), 255})
		}
	}
	var photo bytes.Buffer
	jpeg.Encode(&photo, src, &jpeg.Options{Quality: 90})
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("photo", "Beach day.jpg")
	fw.Write(photo.Bytes())
	mw.Close()

	c := testConsole(t)
	req := httptest.NewRequest("POST", "/upscale", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	c.upscalePost(rec, req)
	var r map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil || r["ok"] != true {
		t.Fatalf("reply %s", rec.Body.String())
	}
	if r["size"] != "7680x4320" || r["name"] != "Beach day-8K.jpg" {
		t.Fatalf("reply %v", r)
	}
	get := httptest.NewRecorder()
	upscaledGet(get, httptest.NewRequest("GET", r["url"].(string), nil))
	if get.Code != http.StatusOK {
		t.Fatalf("get %d", get.Code)
	}
	cfg, err := jpeg.DecodeConfig(get.Body)
	if err != nil || cfg.Width != 7680 || cfg.Height != 4320 {
		t.Fatalf("served %v %v", cfg, err)
	}
	// Nothing outside the folder is served.
	bad := httptest.NewRecorder()
	upscaledGet(bad, httptest.NewRequest("GET", "/upscaled/..%2f..%2fetc%2fpasswd", nil))
	if bad.Code == http.StatusOK {
		t.Fatal("served a file outside the folder")
	}
}
