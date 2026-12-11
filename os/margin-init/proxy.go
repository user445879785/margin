package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// When no PC is connected, margin-init is the proxy itself and reaches the internet over the
// tablet's own network (Wi-Fi). Android keeps no /etc/resolv.conf for us, so DNS goes to the
// servers Alpine has (written by udhcpc when Wi-Fi connects), falling back to 1.1.1.1.

func nameservers() []string {
	var ns []string
	b, _ := os.ReadFile(alpineRoot + "/etc/resolv.conf")
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) == 2 && f[0] == "nameserver" {
			ns = append(ns, net.JoinHostPort(f[1], "53"))
		}
	}
	if gw := defaultGateway(); gw != "" {
		ns = append(ns, net.JoinHostPort(gw, "53")) // the router usually answers DNS too
	}
	return append(ns, "1.1.1.1:53", "8.8.8.8:53")
}

// defaultGateway reads the default route's router from /proc/net/route ("" if none).
func defaultGateway() string {
	b, _ := os.ReadFile("/proc/net/route")
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 3 || f[1] != "00000000" || len(f[2]) != 8 {
			continue
		}
		var v uint32
		if _, err := fmt.Sscanf(f[2], "%08X", &v); err != nil || v == 0 {
			continue
		}
		return net.IPv4(byte(v), byte(v>>8), byte(v>>16), byte(v>>24)).String()
	}
	return ""
}

// nsTurn moves each new DNS connection on to the next server: Go's resolver retries a lookup
// by dialing again, and UDP "dials" never fail, so without turning every retry went to the
// same (silent) server and lookups timed out for good (bridge 0022, 2026-12-05: YouTube
// stopped after a few minutes on "lookup ...googlevideo.com: i/o timeout").
var nsTurn atomic.Uint32

var resolver = &net.Resolver{
	PreferGo: true,
	Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		var last error
		ns := nameservers()
		first := int(nsTurn.Add(1))
		for i := range ns {
			c, err := d.DialContext(ctx, network, ns[(first+i)%len(ns)])
			if err == nil {
				return c, nil
			}
			last = err
		}
		return nil, last
	},
}

// dnsCache keeps each name's addresses: a long film asks googlevideo for a new piece every
// 10 MB, and one slow DNS answer used to end it. Kept 10 minutes, and kept past that when a
// new lookup fails.
var dnsCache = struct {
	sync.Mutex
	m map[string]dnsEntry
}{m: map[string]dnsEntry{}}

type dnsEntry struct {
	ips []string
	at  time.Time
}

// lookupHost resolves host through the cache.
func lookupHost(ctx context.Context, host string) ([]string, error) {
	if net.ParseIP(host) != nil {
		return []string{host}, nil
	}
	dnsCache.Lock()
	e, ok := dnsCache.m[host]
	dnsCache.Unlock()
	if ok && time.Since(e.at) < 10*time.Minute {
		return e.ips, nil
	}
	var ips []string
	var err error
	for try := 0; try < 3; try++ {
		lctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		ips, err = resolver.LookupHost(lctx, host)
		cancel()
		if err == nil && len(ips) > 0 || ctx.Err() != nil {
			break
		}
	}
	if err != nil || len(ips) == 0 {
		if ok {
			return e.ips, nil // an old answer beats none
		}
		if err == nil {
			err = fmt.Errorf("no address for %s", host)
		}
		return nil, err
	}
	dnsCache.Lock()
	if len(dnsCache.m) > 500 {
		dnsCache.m = map[string]dnsEntry{}
	}
	dnsCache.m[host] = dnsEntry{ips, time.Now()}
	dnsCache.Unlock()
	return ips, nil
}

var dialer = &net.Dialer{Timeout: 15 * time.Second, Resolver: resolver}

// dialContext dials through the DNS cache, trying each address in turn.
func dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return dialer.DialContext(ctx, network, addr)
	}
	ips, err := lookupHost(ctx, host)
	if err != nil {
		return nil, err
	}
	var last error
	for _, ip := range ips {
		if network == "tcp4" && strings.Contains(ip, ":") {
			continue
		}
		c, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip, port))
		if err == nil {
			return c, nil
		}
		last = err
		if ctx.Err() != nil {
			break
		}
	}
	if last == nil {
		last = fmt.Errorf("no address for %s", host)
	}
	return nil, last
}

func directDial(addr string) (net.Conn, error) { return dialContext(context.Background(), "tcp", addr) }

// proxyRoots are the certificates the proxy trusts when it fetches an https:// URL itself
// (busybox wget asks for those with a plain GET, not CONNECT). margin-init runs in
// Android's root, where Go finds no certificates, so it takes Alpine's. Tests replace it.
var proxyRoots = alpineRoots

var directTransport = sync.OnceValue(func() *http.Transport {
	return &http.Transport{
		Proxy:                 nil,
		DisableCompression:    true,
		ResponseHeaderTimeout: 60 * time.Second,
		DialContext:           dialContext,
		TLSClientConfig:       &tls.Config{RootCAs: proxyRoots()},
		TLSHandshakeTimeout:   20 * time.Second,
	}
})

// serveProxyConn speaks HTTP proxy on one connection: CONNECT tunnels (https) and
// absolute-URL requests (http), with keep-alive. dial opens CONNECT targets.
func serveProxyConn(c net.Conn, dial func(string) (net.Conn, error)) {
	br := bufio.NewReader(c)
	for {
		req, err := http.ReadRequest(br)
		if err != nil {
			return
		}
		if req.Method == http.MethodConnect {
			target, err := dial(req.Host)
			if err != nil {
				time.Sleep(3 * time.Second)
				target, err = dial(req.Host)
			}
			if err != nil {
				fmt.Fprintf(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
				return
			}
			io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
			if n := br.Buffered(); n > 0 {
				b, _ := br.Peek(n)
				target.Write(b)
			}
			go func() { io.Copy(target, c); target.Close() }()
			io.Copy(c, target)
			target.Close()
			return
		}
		if !req.URL.IsAbs() {
			fmt.Fprintf(c, "HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n")
			return
		}
		req.RequestURI = ""
		req.Header.Del("Proxy-Connection")
		resp, err := directTransport().RoundTrip(req)
		if err != nil && (req.Method == http.MethodGet || req.Method == http.MethodHead) {
			// Right after boot the network can still be settling (DNS, DHCP): retry once.
			time.Sleep(3 * time.Second)
			resp, err = directTransport().RoundTrip(req)
		}
		if err != nil {
			log.Printf("proxy: %s: %v", req.URL, err)
			msg := "no internet: connect Wi-Fi (wifi connect SSID password) or run 'margin net' on the PC"
			var ce *tls.CertificateVerificationError
			if errors.As(err, &ce) {
				msg = "secure connection refused: " + strings.ReplaceAll(ce.Err.Error(), "\n", " ")
			}
			fmt.Fprintf(c, "HTTP/1.1 502 %s\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", msg)
			return
		}
		err = resp.Write(c)
		resp.Body.Close()
		if err != nil || req.Close || resp.Close {
			return
		}
	}
}
