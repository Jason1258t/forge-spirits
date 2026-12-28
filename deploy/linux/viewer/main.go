// The VPS and the operator authenticate independently. Only the private
// Unix socket receives requests forwarded by this process.
package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"flag"
	"log"
	"net"
	"net/http"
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
	auth, err := os.ReadFile(filepath.Join(dir, "operator.sha256"))
	digest, decodeErr := hex.DecodeString(strings.TrimSpace(string(auth)))
	if err != nil || decodeErr != nil || len(digest) != sha256.Size {
		log.Fatal("invalid operator credential")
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
		ResponseHeaderTimeout: 35 * time.Second, DisableKeepAlives: true,
		MaxConnsPerHost: 64,
	}
	srv := &http.Server{
		Addr: *addr, Handler: newPortal(*host, digest, transport),
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, ClientCAs: roots, ClientAuth: tls.RequireAndVerifyClientCert},
	}
	log.Fatal(srv.ListenAndServeTLS(filepath.Join(dir, "home.crt"), filepath.Join(dir, "home.key")))
}
