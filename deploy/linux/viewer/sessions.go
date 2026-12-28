package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

const cookieName = "__Host-forge-session"
const lifetime = 12 * time.Hour

type session struct {
	ctx    context.Context
	cancel context.CancelFunc
}

type sessions struct {
	mu       sync.Mutex
	active   map[string]session
	failures map[netip.Addr]int
	reset    time.Time
	attempts int
	digest   []byte
}

func (s *sessions) lookup(r *http.Request) (string, session) {
	cookies := r.CookiesNamed(cookieName)
	if len(cookies) != 1 {
		return "", session{}
	}
	id := cookies[0].Value
	s.mu.Lock()
	defer s.mu.Unlock()
	if current, ok := s.active[id]; ok && current.ctx.Err() == nil {
		return id, current
	}
	return "", session{}
}

func (s *sessions) remove(id string) {
	if current, ok := s.active[id]; ok {
		current.cancel() // Also terminates upgraded streams.
		delete(s.active, id)
	}
}

func (s *sessions) logout(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.remove(id)
}

// Caddy replaces X-Forwarded-For at the public edge. Also bound total
// failures across all addresses and the size of the per-minute map.
func (s *sessions) login(r *http.Request, previous string) (string, int) {
	ip, _ := netip.ParseAddr(r.Header.Get("X-Forwarded-For"))
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Now().After(s.reset) {
		s.reset = time.Now().Add(time.Minute)
		s.failures = make(map[netip.Addr]int)
		s.attempts = 0
	}
	if s.failures[ip] >= 6 || s.attempts >= 100 {
		return "", http.StatusTooManyRequests
	}
	sum := sha256.Sum256([]byte(r.PostForm.Get("password")))
	if subtle.ConstantTimeCompare(sum[:], s.digest) != 1 || r.PostForm.Get("username") != "operator" {
		s.failures[ip]++
		s.attempts++
		return "", http.StatusUnauthorized
	}
	delete(s.failures, ip)
	s.remove(previous)
	for id, current := range s.active {
		if current.ctx.Err() != nil {
			s.remove(id)
		}
	}
	if len(s.active) >= 32 {
		return "", http.StatusServiceUnavailable
	}
	var token [32]byte
	rand.Read(token[:])
	id := base64.RawURLEncoding.EncodeToString(token[:])
	ctx, cancel := context.WithTimeout(context.Background(), lifetime)
	s.active[id] = session{ctx, cancel}
	return id, http.StatusSeeOther
}

func setCookie(w http.ResponseWriter, id string) {
	age := int(lifetime.Seconds())
	if id == "" {
		age = -1
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: id, MaxAge: age, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
}
