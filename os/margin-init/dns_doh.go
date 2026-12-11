package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// DNS over HTTPS, asked by address (no name to look up first), when no name server answers on
// port 53 (2026-12-11, the user's photo: `update` failed with "Could not resolve host:
// codeload.github.com (Timeout while contacting DNS servers)" and the proxy's 502, both ways;
// earlier the same day this Wi-Fi had stopped answering 1.1.1.1 and 8.8.8.8 on port 53).
// Networks that drop outside DNS almost always let HTTPS through.
var dohServers = []string{"https://1.1.1.1/dns-query", "https://8.8.8.8/resolve"}

// dohAfter: plain DNS gets this long before DoH is asked too (most lookups never need it).
var dohAfter = 1500 * time.Millisecond

var (
	dohOnce   sync.Once
	dohClient *http.Client
	dohTest   *http.Client // tests' client
)

func dohHTTP() *http.Client {
	if dohTest != nil {
		return dohTest
	}
	dohOnce.Do(func() {
		dohClient = &http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{
			Proxy:               nil, // straight out: the proxy would need DNS itself
			TLSClientConfig:     &tls.Config{RootCAs: alpineRoots()},
			MaxIdleConnsPerHost: 2,
			IdleConnTimeout:     90 * time.Second,
		}}
	})
	return dohClient
}

// dohLookup asks one DoH server (JSON API) for host's A records, then AAAA if none.
func dohLookup(ctx context.Context, server, host string) ([]string, error) {
	var out []string
	for _, typ := range []string{"A", "AAAA"} {
		req, _ := http.NewRequestWithContext(ctx, "GET", server+"?name="+url.QueryEscape(host)+"&type="+typ, nil)
		req.Header.Set("Accept", "application/dns-json")
		resp, err := dohHTTP().Do(req)
		if err != nil {
			return nil, err
		}
		var a struct {
			Status int
			Answer []struct {
				Type int    `json:"type"`
				Data string `json:"data"`
			}
		}
		err = json.NewDecoder(resp.Body).Decode(&a)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("doh %s: %v", server, err)
		}
		for _, r := range a.Answer {
			if (r.Type == 1 || r.Type == 28) && net.ParseIP(r.Data) != nil {
				out = append(out, r.Data)
			}
		}
		if len(out) > 0 {
			return out, nil
		}
	}
	return nil, fmt.Errorf("doh %s: no address for %s", server, host)
}
