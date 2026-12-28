package main

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"html/template"
	"io"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"
)

//go:embed web
var web embed.FS
var loginPage = template.Must(template.ParseFS(web, "web/login.html"))

type portal struct {
	host     string
	sessions sessions
	proxy    *httputil.ReverseProxy
}

func newPortal(host string, digest []byte, transport http.RoundTripper) *portal {
	return &portal{
		host:     host,
		sessions: sessions{active: map[string]session{}, digest: digest},
		proxy:    &httputil.ReverseProxy{Transport: transport, Rewrite: rewrite, ModifyResponse: addSessionControls},
	}
}

func rewrite(p *httputil.ProxyRequest) {
	p.Out.URL.Scheme, p.Out.URL.Host, p.Out.Host = "http", panelHost, panelHost
	h := make(http.Header)
	if p.In.Header.Get("Origin") != "" {
		h.Set("Origin", "http://"+panelHost)
	}
	for _, key := range []string{"Content-Type", "Content-Encoding", "Idempotency-Key", "If-Match", "X-File-Name", "X-File-Purpose", "X-File-SHA256"} {
		for _, value := range p.In.Header.Values(key) {
			h.Add(key, value)
		}
	}
	if p.In.URL.Path == "/api/v1/events" {
		h.Set("Connection", "Upgrade")
		h.Set("Upgrade", "websocket")
		h.Set("Sec-WebSocket-Key", p.In.Header.Get("Sec-WebSocket-Key"))
		h.Set("Sec-WebSocket-Version", p.In.Header.Get("Sec-WebSocket-Version"))
	}
	p.Out.Header = h
}

// Leave the installed SPA and the original private route untouched.
func addSessionControls(r *http.Response) error {
	r.Header.Del("Set-Cookie")
	if r.StatusCode != 200 || r.Request.Method != "GET" || !index(r.Request.URL.Path) {
		return nil
	}
	defer r.Body.Close()
	page, err := io.ReadAll(io.LimitReader(r.Body, 65537))
	if err != nil || len(page) > 65536 || !bytes.Contains(page, []byte("</head>")) {
		return errors.New("invalid panel index")
	}
	page = bytes.Replace(page, []byte("</head>"), []byte(`<script defer src="/auth/session.js"></script></head>`), 1)
	r.Body = io.NopCloser(bytes.NewReader(page))
	r.ContentLength = int64(len(page))
	r.Header.Set("Content-Length", strconv.Itoa(len(page)))
	r.Header.Del("ETag")
	r.Header.Del("Last-Modified")
	return nil
}

func index(path string) bool { return path == "/" || path == "/index.html" }

func showLogin(w http.ResponseWriter, status int) {
	message := map[int]string{401: "Проверьте логин и пароль.", 429: "Слишком много попыток. Попробуйте через минуту.", 503: "Достигнут лимит сеансов. Выйдите на другом устройстве."}[status]
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; frame-ancestors 'none'; form-action 'self'; base-uri 'none'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = loginPage.Execute(w, message)
}

func (p *portal) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	path := r.URL.Path
	events := path == "/api/v1/events"
	read := r.Method == "GET" || r.Method == "HEAD"
	origins := r.Header.Values("Origin")
	if r.Host != p.host || ((!read || events || len(origins) > 0) && (len(origins) != 1 || origins[0] != "https://"+p.host)) {
		http.Error(w, "Forbidden", 403)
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
	if read && (r.ContentLength != 0 || len(r.TransferEncoding) != 0) {
		http.Error(w, "Unexpected body", 400)
		return
	}
	id, current := p.sessions.lookup(r)
	switch path {
	case "/auth/login":
		if r.Method != "POST" {
			http.Redirect(w, r, "/", 303)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if r.ParseForm() != nil {
			http.Error(w, "Invalid form", 400)
			return
		}
		token, status := p.sessions.login(r, id)
		if token == "" {
			if status == 429 {
				w.Header().Set("Retry-After", "60")
			}
			showLogin(w, status)
			return
		}
		setCookie(w, token)
		http.Redirect(w, r, "/", 303)
		return
	case "/auth/logout":
		if r.Method != "POST" {
			http.Error(w, "POST required", 405)
			return
		}
		p.sessions.logout(id)
		setCookie(w, "")
		http.Redirect(w, r, "/", 303)
		return
	case "/auth/login.css", "/auth/login.js", "/auth/sky.svg", "/auth/spirit.svg", "/auth/session.js", "/auth/manrope.woff2", "/auth/cyrillic.woff2", "/auth/manrope.txt":
		if !read {
			http.Error(w, "Forbidden", 403)
			return
		}
		http.ServeFileFS(w, r, web, "web/"+strings.TrimPrefix(path, "/auth/"))
		return
	}
	if id == "" {
		if read && index(path) {
			showLogin(w, 200)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(401)
		_, _ = io.WriteString(w, `{"code":"unauthenticated","message":"Войдите в Forge Spirits","retryable":false}`)
		return
	}
	if path == "/auth/session" && read {
		w.WriteHeader(204)
		return
	}
	if !read && (!strings.HasPrefix(path, "/api/v1/") || (r.Method != "POST" && r.Method != "PUT" && r.Method != "DELETE")) {
		http.Error(w, "Forbidden", 403)
		return
	}
	if events {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		stop := context.AfterFunc(current.ctx, cancel)
		defer stop()
		r = r.WithContext(ctx)
	}
	p.proxy.ServeHTTP(w, r)
}
