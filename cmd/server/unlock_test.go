package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gaborgoczan/nacho/internal/auth"
)

func TestUnlockSubmitClearsLockout(t *testing.T) {
	a := newTestApp(t)
	a.throttle = newLoginThrottle(time.Now)

	const key = "192.0.2.10|ana"
	for i := 0; i < loginMaxFailures; i++ {
		a.throttle.Fail(key)
	}

	form := url.Values{"username": {" ANA "}}
	req := httptest.NewRequest(http.MethodPost, "/admin/unlock", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(withSession(req.Context(), auth.Session{UserID: 1, Role: auth.RoleAdmin}))

	rec := httptest.NewRecorder()
	a.unlockSubmit(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("want 303, got %d: %s", rec.Code, rec.Body.String())
	}
	location := rec.Header().Get("Location")
	if !strings.Contains(location, "username=ana") || !strings.Contains(location, "cleared=1") {
		t.Fatalf("unexpected redirect: %s", location)
	}
	if !a.throttle.Allow(key) {
		t.Fatal("the unlock request must clear the lockout")
	}
}

func TestUnlockSubmitRequiresUsername(t *testing.T) {
	a := newTestApp(t)
	a.throttle = newLoginThrottle(time.Now)

	req := httptest.NewRequest(http.MethodPost, "/admin/unlock", strings.NewReader("username="))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(withSession(req.Context(), auth.Session{UserID: 1, Role: auth.RoleAdmin}))

	rec := httptest.NewRecorder()
	a.unlockSubmit(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Add meg a feloldandó felhasználónevet.") {
		t.Fatalf("missing explanation: %s", rec.Body.String())
	}
}

func TestUnlockPageListsLockedUsernames(t *testing.T) {
	a := newTestApp(t)
	a.throttle = newLoginThrottle(time.Now)

	for i := 0; i < loginMaxFailures; i++ {
		a.throttle.Fail("192.0.2.10|nacho")
	}

	req := httptest.NewRequest(http.MethodGet, "/admin/unlock", nil)
	req = req.WithContext(withSession(req.Context(), auth.Session{UserID: 1, Role: auth.RoleAdmin}))

	rec := httptest.NewRecorder()
	a.unlockPage(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "nacho") {
		t.Fatal("locked username must appear on the page")
	}
}
