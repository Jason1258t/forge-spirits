package main

import (
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (fn roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

const host = "panel.example.org:28789"
const origin = "https://" + host

func fixture(rt roundTrip) *portal {
	digest := sha256.Sum256([]byte("fixture"))
	return newPortal(host, digest[:], rt)
}
func request(method, path, body string, cookie *http.Cookie) *http.Request {
	r := httptest.NewRequest(method, origin+path, strings.NewReader(body))
	if cookie != nil {
		r.AddCookie(cookie)
	}
	if method != "GET" || path == "/api/v1/events" {
		r.Header.Set("Origin", origin)
	}
	if path == "/api/v1/events" {
		r.Header.Set("Connection", "Upgrade")
		r.Header.Set("Upgrade", "websocket")
	}
	if path == "/auth/login" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return r
}
func run(p *portal, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	return w
}
func signIn(t *testing.T, p *portal) *http.Cookie {
	t.Helper()
	w := run(p, request("POST", "/auth/login", "username=operator&password=fixture", nil))
	if w.Code != 303 {
		t.Fatal(w.Code)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("missing session")
	}
	c := cookies[0]
	if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" || c.MaxAge != 43200 || c.Name != cookieName {
		t.Fatal("bad cookie scope")
	}
	t.Cleanup(func() { p.sessions.logout(c.Value) })
	return c
}

func TestSessionBoundary(t *testing.T) {
	p := fixture(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected access to operator socket")
		return nil, nil
	})
	w := run(p, request("GET", "/", "", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "current-password") || w.Header().Get("WWW-Authenticate") != "" {
		t.Fatal("missing login form")
	}
	cookie := signIn(t, p)
	other := signIn(t, p)
	for _, tc := range []struct {
		name, method, path, change string
		want                       int
	}{
		{"legacy basic", "GET", "/api/v1/workers", "legacy", 401},
		{"anonymous stream", "GET", "/api/v1/events", "anonymous", 401},
		{"missing login origin", "POST", "/auth/login", "missing", 403},
		{"foreign logout", "POST", "/auth/logout", "foreign", 403},
		{"foreign read", "GET", "/api/v1/workers", "foreign", 403},
		{"duplicate origin", "POST", "/api/v1/workers/home/commands", "duplicate", 403},
		{"missing write origin", "PUT", "/api/v1/routes/example", "missing", 403},
		{"missing ws origin", "GET", "/api/v1/events", "missing", 403},
		{"other upgrade", "GET", "/", "upgrade", 403},
		{"bad host", "GET", "/", "host", 403},
		{"anonymous delete", "DELETE", "/api/v1/routes/example", "anonymous", 401},
		{"wrong path", "POST", "/internal", "", 403},
		{"valid", "GET", "/auth/session", "", 204},
		{"logout", "POST", "/auth/logout", "", 303},
		{"revoked", "GET", "/api/v1/workers", "", 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := request(tc.method, tc.path, "", cookie)
			switch tc.change {
			case "anonymous":
				r.Header.Del("Cookie")
			case "legacy":
				r.Header.Del("Cookie")
				r.SetBasicAuth("viewer", "fixture")
			case "foreign":
				r.Header.Set("Origin", "https://bad.example")
			case "duplicate":
				r.Header.Add("Origin", origin)
			case "missing":
				r.Header.Del("Origin")
			case "host":
				r.Host = "bad.example"
			case "upgrade":
				r.Header.Set("Upgrade", "websocket")
			}
			if got := run(p, r).Code; got != tc.want {
				t.Fatalf("status %d want %d", got, tc.want)
			}
		})
	}
	if run(p, request("GET", "/auth/session", "", other)).Code != 204 {
		t.Fatal("unrelated device revoked")
	}
	if run(fixture(nil), request("GET", "/auth/session", "", other)).Code != 401 {
		t.Fatal("session survived restart")
	}
}

func TestLimit(t *testing.T) {
	p := fixture(nil)
	for i := 0; i <= 6; i++ {
		w := run(p, request("POST", "/auth/login", "username=viewer&password=fixture", nil))
		if (i < 6 && w.Code != 401) || (i == 6 && w.Code != 429) || len(w.Result().Cookies()) != 0 {
			t.Fatal(i, w.Code)
		}
	}
}

func TestForwarding(t *testing.T) {
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/", ""}, {"GET", "/api/v1/workers?cursor=abc", ""},
		{"POST", "/api/v1/workers/home/commands", `{"action":"pause"}`},
		{"POST", "/api/v1/projects/p/task-uploads", "\x00\xff"},
		{"PUT", "/api/v1/routes/r", "{}"}, {"DELETE", "/api/v1/routes/r", ""},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			headers := []string{"Content-Type", "X-File-Name", "X-File-Purpose", "X-File-SHA256", "Idempotency-Key", "If-Match"}
			p := fixture(func(r *http.Request) (*http.Response, error) {
				if r.Host != panelHost || r.URL.Host != panelHost || r.URL.RequestURI() != tc.path || r.Method != tc.method {
					t.Fatal("destination changed")
				}
				if r.Body == nil {
					r.Body = http.NoBody
				}
				body, err := io.ReadAll(r.Body)
				if err != nil || string(body) != tc.body {
					t.Fatal("body changed")
				}
				if tc.method != "GET" && r.Header.Get("Origin") != "http://"+panelHost {
					t.Fatal("wrong origin")
				}
				for _, k := range headers {
					if r.Header.Get(k) != "value" {
						t.Error("missing", k)
					}
				}
				for _, k := range []string{"Authorization", "Cookie", "Tailscale-User-Login", "X-Forwarded-For", "Forwarded"} {
					if r.Header.Get(k) != "" {
						t.Error("leaked", k)
					}
				}
				w := httptest.NewRecorder()
				w.WriteString("<head></head>")
				resp := w.Result()
				resp.Request = r
				return resp, nil
			})
			r := request(tc.method, tc.path, tc.body, signIn(t, p))
			for _, k := range append(headers, "Authorization", "Tailscale-User-Login", "X-Forwarded-For", "Forwarded") {
				r.Header.Set(k, "value")
			}
			w := run(p, r)
			if w.Code != 200 || strings.Contains(w.Body.String(), "session.js") != (tc.path == "/") {
				t.Fatal("unexpected proxy response")
			}
		})
	}
}

func TestLogoutStopsStream(t *testing.T) {
	opened := make(chan struct{})
	closed := make(chan struct{})
	p := fixture(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Upgrade") != "websocket" || r.Header.Get("Origin") != "http://"+panelHost {
			t.Error("bad handshake")
		}
		close(opened)
		<-r.Context().Done()
		close(closed)
		return nil, errors.New("closed")
	})
	c := signIn(t, p)
	go run(p, request("GET", "/api/v1/events", "", c))
	select {
	case <-opened:
	case <-time.After(time.Second):
		t.Fatal("no stream")
	}
	run(p, request("POST", "/auth/logout", "", c))
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("stream still connected")
	}
}

func TestLostWriteResponse(t *testing.T) {
	calls := 0
	p := fixture(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Idempotency-Key") != "intent-42" {
			t.Error("missing original intent")
		}
		return nil, io.ErrUnexpectedEOF
	})
	req := request("POST", "/api/v1/workers/home/commands", "{}", signIn(t, p))
	req.Header.Set("Idempotency-Key", "intent-42")
	if w := run(p, req); w.Code != 502 || calls != 1 {
		t.Fatal("ambiguous request must not be replayed")
	}
}
