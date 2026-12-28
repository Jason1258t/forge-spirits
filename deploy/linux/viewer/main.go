// A separate read-only endpoint for one authenticated VPS. This service is
// independent of both systemd sockets owned by the shared panel.
package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"flag"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const panelHost = "127.0.0.1:19090"
const panelSocket = "/run/forge-spirits-panel.sock"

func main() {
	addr := flag.String("listen", "", "home Tailscale IPv4:port")
	host := flag.String("public", "", "browser host:port")
	flag.Parse()
	ap, err := netip.ParseAddrPort(*addr)
	if err != nil || !netip.MustParsePrefix("100.64.0.0/10").Contains(ap.Addr()) || ap.Port() == 0 || *host == "" {
		log.Fatal("expected Tailscale address and public host")
	}
	dir := os.Getenv("CREDENTIALS_DIRECTORY")
	if !filepath.IsAbs(dir) {
		log.Fatal("missing systemd credentials")
	}
	auth, err := os.ReadFile(filepath.Join(dir, "auth.sha256"))
	digest, decodeErr := hex.DecodeString(strings.TrimSpace(string(auth)))
	if err != nil || decodeErr != nil || len(digest) != sha256.Size {
		log.Fatal("invalid viewer credential")
	}
	peer, err := os.ReadFile(filepath.Join(dir, "vps.crt"))
	roots := x509.NewCertPool()
	if err != nil || !roots.AppendCertsFromPEM(peer) {
		log.Fatal("missing VPS certificate")
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", panelSocket)
		},
		ResponseHeaderTimeout: 35 * time.Second, IdleConnTimeout: 30 * time.Second,
		MaxConnsPerHost: 64,
	}
	srv := &http.Server{
		Addr: *addr, Handler: viewer(*host, digest, transport),
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, ClientCAs: roots, ClientAuth: tls.RequireAndVerifyClientCert},
	}
	log.Fatal(srv.ListenAndServeTLS(filepath.Join(dir, "home.crt"), filepath.Join(dir, "home.key")))
}

func viewer(host string, digest []byte, transport http.RoundTripper) http.Handler {
	proxy := &httputil.ReverseProxy{Transport: transport, Rewrite: func(p *httputil.ProxyRequest) {
		p.Out.URL.Scheme, p.Out.URL.Host, p.Out.Host = "http", panelHost, panelHost
		// Only the event handshake and the validated browser origin cross
		// the operator socket. Drop cookies, credentials and proxy metadata.
		h := make(http.Header)
		if p.In.Header.Get("Origin") != "" {
			h.Set("Origin", "http://"+panelHost)
		}
		if p.In.URL.Path == "/api/v1/events" {
			h.Set("Connection", "Upgrade")
			h.Set("Upgrade", "websocket")
			h.Set("Sec-WebSocket-Key", p.In.Header.Get("Sec-WebSocket-Key"))
			h.Set("Sec-WebSocket-Version", p.In.Header.Get("Sec-WebSocket-Version"))
		}
		p.Out.Header = h
	}, ModifyResponse: func(r *http.Response) error {
		r.Header.Set("Cache-Control", "private, no-store")
		r.Header.Set("Referrer-Policy", "no-referrer")
		return nil
	}}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host {
			http.Error(w, "Forbidden", 403)
			return
		}
		user, pass, ok := r.BasicAuth()
		sum := sha256.Sum256([]byte(pass))
		if !ok || len(r.Header.Values("Authorization")) != 1 || user != "viewer" || subtle.ConstantTimeCompare(sum[:], digest) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="Forge Spirits viewer"`)
			http.Error(w, "Authentication required", 401)
			return
		}
		events := r.URL.Path == "/api/v1/events"
		origins := r.Header.Values("Origin")
		if (events || len(origins) > 0) && (len(origins) != 1 || origins[0] != "https://"+host) {
			http.Error(w, "Forbidden", 403)
			return
		}
		if (r.Method != "GET" && r.Method != "HEAD") || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":"forbidden","message":"Через VPS доступен только просмотр","retryable":false}`))
			return
		}
		if events {
			if r.Method != "GET" || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
				http.Error(w, "Expected WebSocket", 400)
				return
			}
		} else if len(r.Header.Values("Upgrade")) != 0 {
			http.Error(w, "Forbidden", 403)
			return
		}
		proxy.ServeHTTP(w, r)
	})
}
