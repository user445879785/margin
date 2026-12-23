package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A connection cut again and again inside one piece, some bytes further each time, never ends
// the stream. (YouTube's sound takes ten minutes to use up one 10 MB piece, and its server cuts
// a connection that slow: the sixth cut ended the sound and the film stopped, 2026-12-23.)
func TestRelaySlowPieceCutOften(t *testing.T) {
	data := make([]byte, 1000)
	for i := range data {
		data[i] = byte(i * 7)
	}
	cuts := 0
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a, b int
		fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &a, &b)
		b = min(b, len(data)-1)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, len(data)))
		w.Header().Set("Content-Length", fmt.Sprint(b-a+1))
		w.WriteHeader(http.StatusPartialContent)
		if b-a+1 <= 100 {
			w.Write(data[a : b+1])
			return
		}
		cuts++
		w.Write(data[a : a+100])
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}))
	defer src.Close()
	oldClient, oldWait := relayClient, relayBreakWait
	relayClient, relayBreakWait = func() *http.Client { return src.Client() }, time.Millisecond
	defer func() { relayClient, relayBreakWait = oldClient, oldWait }()
	relay := httptest.NewServer(http.HandlerFunc(serveRelay))
	defer relay.Close()
	resp, err := http.Get(relay.URL + "/r?chunk=1&u=" + strings.ReplaceAll(src.URL, ":", "%3A") + "%2Fa.m4a")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Equal(got, data) {
		t.Fatalf("%d of %d bytes came through after %d cuts", len(got), len(data), cuts)
	}
}
