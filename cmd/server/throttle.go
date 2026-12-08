package main

import (
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	loginMaxFailures   = 4
	loginFailureWindow = 5 * time.Minute
	loginThrottleLimit = 1000 // start evicting stale entries above this
)

// loginThrottle slows down password guessing. It is in-memory, so it resets on
// restart and would need a shared store if the API ever runs more than once
// instance.
type loginThrottle struct {
	mu       sync.Mutex
	now      func() time.Time
	failures map[string]throttleEntry
}

type throttleEntry struct {
	count   int
	resetAt time.Time
}

func newLoginThrottle(now func() time.Time) *loginThrottle {
	return &loginThrottle{
		now:      now,
		failures: make(map[string]throttleEntry),
	}
}

func (t *loginThrottle) Allow(key string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	entry, ok := t.failures[key]
	if !ok {
		return true
	}
	if t.now().After(entry.resetAt) {
		delete(t.failures, key)
		return true
	}

	return entry.count < loginMaxFailures
}

func (t *loginThrottle) Fail(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	if len(t.failures) > loginThrottleLimit {
		t.evictLocked(now)
	}

	entry, ok := t.failures[key]
	if !ok || now.After(entry.resetAt) {
		t.failures[key] = throttleEntry{count: 1, resetAt: now.Add(loginFailureWindow)}
		return
	}

	entry.count++
	t.failures[key] = entry
}

func (t *loginThrottle) Success(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.failures, key)
}

// Unlock removes every failure record for username, regardless of the client
// address that produced it, so an admin can let someone retry immediately.
// It also resets counts below the limit, which gives the user a fresh window.
func (t *loginThrottle) Unlock(username string) int {
	t.mu.Lock()
	defer t.mu.Unlock()

	suffix := "|" + strings.ToLower(strings.TrimSpace(username))

	removed := 0
	for key := range t.failures {
		if strings.HasSuffix(key, suffix) {
			delete(t.failures, key)
			removed++
		}
	}
	return removed
}

// LockedUsernames lists, once each and in order, the usernames that are
// currently blocked. Expired records are cleaned up while scanning.
func (t *loginThrottle) LockedUsernames() []string {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	seen := make(map[string]struct{})
	for key, entry := range t.failures {
		if now.After(entry.resetAt) {
			delete(t.failures, key)
			continue
		}
		if entry.count < loginMaxFailures {
			continue
		}
		_, username, ok := strings.Cut(key, "|")
		if !ok {
			continue
		}
		seen[username] = struct{}{}
	}

	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (t *loginThrottle) evictLocked(now time.Time) {
	for key, entry := range t.failures {
		if now.After(entry.resetAt) {
			delete(t.failures, key)
		}
	}
}

// loginKey combines the client address with the attempted username so one
// noisy tablet cannot lock an account out for everyone. Behind Caddy,
// RemoteAddr will be the proxy address; revisit this when the deployment
// adds a trusted forwarding header.
func loginKey(r *http.Request, username string) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return host + "|" + username
}
