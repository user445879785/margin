package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestDoHWhenPort53Fails: a name no server on port 53 knows comes from DNS over HTTPS.
func TestDoHWhenPort53Fails(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") != "doh-only.invalid" {
			w.Write([]byte(`{"Status":3}`))
			return
		}
		if r.URL.Query().Get("type") == "A" {
			w.Write([]byte(`{"Status":0,"Answer":[{"type":5,"data":"x."},{"type":1,"data":"203.0.113.7"}]}`))
			return
		}
		w.Write([]byte(`{"Status":0}`))
	}))
	defer srv.Close()
	oldS, oldA := dohServers, dohAfter
	dohServers, dohAfter, dohTest = []string{srv.URL + "/dns-query"}, 50*time.Millisecond, srv.Client()
	defer func() { dohServers, dohAfter, dohTest = oldS, oldA, nil }()

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	ips, err := lookupAll(ctx, "doh-only.invalid")
	if err != nil || len(ips) != 1 || ips[0] != "203.0.113.7" {
		t.Fatalf("got %v, %v", ips, err)
	}
}
