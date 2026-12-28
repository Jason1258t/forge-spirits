package main

import (
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (fn roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestViewer(t *testing.T) {
	const host = "panel.example.org:28789"
	const origin = "https://" + host
	digest := sha256.Sum256([]byte("fixture"))
	for _, tc := range []struct {
		name, method, path, pass, upgrade string
		origins                           []string
		want                              int
	}{
		{"panel", "GET", "/", "fixture", "", nil, 200},
		{"api", "GET", "/api/v1/workers", "fixture", "", []string{origin}, 200},
		{"absent", "GET", "/", "", "", nil, 401},
		{"wrong", "GET", "/api/v1/workers", "bad", "", nil, 401},
		{"cross-site", "GET", "/", "fixture", "", []string{"https://bad.example"}, 403},
		{"duplicate", "GET", "/", "fixture", "", []string{origin, origin}, 403},
		{"commands", "POST", "/api/v1/workers/home/commands", "fixture", "", []string{origin}, 403},
		{"edit", "PUT", "/api/v1/routes/example", "fixture", "", nil, 403},
		{"delete", "DELETE", "/api/v1/routes/example", "fixture", "", nil, 403},
		{"other-upgrade", "GET", "/", "fixture", "websocket", []string{origin}, 403},
		{"anonymous-stream", "GET", "/api/v1/events", "", "websocket", []string{origin}, 401},
		{"origin-required", "GET", "/api/v1/events", "fixture", "websocket", nil, 403},
		{"stream", "GET", "/api/v1/events", "fixture", "websocket", []string{origin}, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proxy := viewer(host, digest[:], roundTrip(func(r *http.Request) (*http.Response, error) {
				if tc.want != 200 {
					t.Fatal("request reached operator socket")
				}
				if r.Host != panelHost || r.URL.Host != panelHost || r.URL.Path != tc.path || r.URL.RawQuery != "cursor=123" {
					t.Fatal("destination or query changed")
				}
				for _, h := range []string{"Authorization", "Cookie", "Tailscale-User-Login", "X-Forwarded-For", "Forwarded"} {
					if r.Header.Get(h) != "" {
						t.Errorf("%s leaked", h)
					}
				}
				if r.Header.Get("Upgrade") != tc.upgrade {
					t.Error("wrong protocol")
				}
				if len(tc.origins) > 0 && r.Header.Get("Origin") != "http://"+panelHost {
					t.Error("wrong internal origin")
				}
				return httptest.NewRecorder().Result(), nil
			}))
			r := httptest.NewRequest(tc.method, origin+tc.path+"?cursor=123", nil)
			if tc.pass != "" {
				r.SetBasicAuth("viewer", tc.pass)
			}
			for _, o := range tc.origins {
				r.Header.Add("Origin", o)
			}
			if tc.upgrade != "" {
				r.Header.Set("Connection", "Upgrade")
				r.Header.Set("Upgrade", tc.upgrade)
			}
			for _, h := range []string{"Cookie", "X-Forwarded-For", "Tailscale-User-Login", "Forwarded"} {
				r.Header.Set(h, "untrusted")
			}
			w := httptest.NewRecorder()
			proxy.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Errorf("status %d want %d", w.Code, tc.want)
			}
		})
	}
}
