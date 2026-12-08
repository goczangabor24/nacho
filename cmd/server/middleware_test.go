package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gaborgoczan/nacho/internal/auth"
)

type stubLookup struct {
	sess      auth.Session
	err       error
	calls     int
	lastToken string
}

func (s *stubLookup) Lookup(_ context.Context, token string) (auth.Session, error) {
	s.calls++
	s.lastToken = token
	return s.sess, s.err
}

func requestWithCookie(method, target string, token string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	if token != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	}
	return req
}

func TestRequireAuthRedirectsAnonymousPageRequest(t *testing.T) {
	lookup := &stubLookup{}
	called := false

	handler := requireAuth(lookup, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called = true
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, requestWithCookie(http.MethodGet, "/history?page=2", ""))

	if called {
		t.Fatal("handler must not run without a session")
	}
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("want 303, got %d", rec.Code)
	}
	if got, want := rec.Header().Get("Location"), "/login?next=%2Fhistory%3Fpage%3D2"; got != want {
		t.Fatalf("Location: want %q, got %q", want, got)
	}
	if lookup.calls != 0 {
		t.Fatalf("Lookup must not run without a cookie, ran %d times", lookup.calls)
	}
}

func TestRequireAuthReturns401ForAPI(t *testing.T) {
	lookup := &stubLookup{}
	called := false

	handler := requireAuth(lookup, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called = true
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, requestWithCookie(http.MethodGet, "/api/entries", ""))

	if called {
		t.Fatal("handler must not run without a session")
	}
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type: want application/json, got %q", got)
	}
	if got, want := rec.Body.String(), `{"error":"unauthorized"}`; got != want {
		t.Fatalf("body: want %q, got %q", want, got)
	}
}

func TestRequireAuthRejectsUnknownSession(t *testing.T) {
	lookup := &stubLookup{err: auth.ErrNoSession}
	called := false

	handler := requireAuth(lookup, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called = true
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, requestWithCookie(http.MethodGet, "/", "stale-token"))

	if called {
		t.Fatal("handler must not run with an invalid session")
	}
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("want 303, got %d", rec.Code)
	}
	if lookup.lastToken != "stale-token" {
		t.Fatalf("token was not passed to Lookup: %q", lookup.lastToken)
	}
}

func TestRequireAuthTreatsStoreFailureAs500(t *testing.T) {
	lookup := &stubLookup{err: errors.New("connection refused")}
	called := false

	handler := requireAuth(lookup, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called = true
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, requestWithCookie(http.MethodGet, "/api/entries", "some-token"))

	if called {
		t.Fatal("handler must not run when the store fails")
	}
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("want 500, got %d", rec.Code)
	}
	if got := rec.Body.String(); got != "internal server error\n" {
		t.Fatalf("body must not leak the store error, got %q", got)
	}
}

func TestRequireAuthPassesSessionToHandler(t *testing.T) {
	want := auth.Session{UserID: 42, DisplayName: "Ana", Role: auth.RoleWaiter}
	lookup := &stubLookup{sess: want}

	var got auth.Session
	handler := requireAuth(lookup, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		sess, ok := userFromContext(r.Context())
		if !ok {
			t.Fatal("session missing from request context")
		}
		got = sess
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, requestWithCookie(http.MethodGet, "/", "valid-token"))

	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	if got != want {
		t.Fatalf("session: want %+v, got %+v", want, got)
	}
}

func TestRequireRoleRejectsWrongRole(t *testing.T) {
	session := auth.Session{UserID: 42, Role: auth.RoleWaiter}
	handler := requireAuth(&stubLookup{sess: session}, requireRole(auth.RoleAdmin,
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			t.Fatal("handler must not run for the wrong role")
		})))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, requestWithCookie(http.MethodGet, "/admin", "valid-token"))

	if rec.Code != http.StatusForbidden {
		t.Fatalf("want 403, got %d", rec.Code)
	}
}

func TestRequireRoleRejectsWrongRoleForAPI(t *testing.T) {
	session := auth.Session{UserID: 42, Role: auth.RoleWaiter}
	handler := requireAuth(&stubLookup{sess: session}, requireRole(auth.RoleAdmin,
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			t.Fatal("handler must not run for the wrong role")
		})))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, requestWithCookie(http.MethodGet, "/api/products", "valid-token"))

	if rec.Code != http.StatusForbidden {
		t.Fatalf("want 403, got %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type: want application/json, got %q", got)
	}
}

func TestRequireRoleAllowsMatchingRole(t *testing.T) {
	session := auth.Session{UserID: 42, Role: auth.RoleWaiter}
	called := false
	handler := requireAuth(&stubLookup{sess: session}, requireRole(auth.RoleWaiter,
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			called = true
		})))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, requestWithCookie(http.MethodGet, "/", "valid-token"))

	if !called {
		t.Fatal("handler must run for the matching role")
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
}

func TestRequireRoleWithoutSessionFailsClosed(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)

	requireRole(auth.RoleAdmin, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("handler must not run without a session in context")
	})).ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("want 500, got %d", rec.Code)
	}
}

func TestRequireAnyRoleAllowsListedRoles(t *testing.T) {
	for _, role := range []string{auth.RoleAdmin, auth.RoleManager} {
		t.Run(role, func(t *testing.T) {
			session := auth.Session{UserID: 42, Role: role}
			called := false
			handler := requireAuth(&stubLookup{sess: session}, requireAnyRole(
				[]string{auth.RoleAdmin, auth.RoleManager},
				http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
					called = true
				}),
			))

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, requestWithCookie(http.MethodGet, "/products", "valid-token"))

			if !called {
				t.Fatalf("handler must run for role %q", role)
			}
			if rec.Code != http.StatusOK {
				t.Fatalf("want 200, got %d", rec.Code)
			}
		})
	}
}

func TestRequireAnyRoleRejectsUnlistedRole(t *testing.T) {
	session := auth.Session{UserID: 42, Role: auth.RoleWaiter}
	handler := requireAuth(&stubLookup{sess: session}, requireAnyRole(
		[]string{auth.RoleAdmin, auth.RoleManager},
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			t.Fatal("handler must not run for an unlisted role")
		}),
	))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, requestWithCookie(http.MethodGet, "/products", "valid-token"))

	if rec.Code != http.StatusForbidden {
		t.Fatalf("want 403, got %d", rec.Code)
	}
}

func TestRequireAnyRoleWithoutSessionFailsClosed(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/products", nil)

	requireAnyRole([]string{auth.RoleAdmin}, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("handler must not run without a session in context")
	})).ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("want 500, got %d", rec.Code)
	}
}

func TestSafeNext(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", "/"},
		{"root", "/", "/"},
		{"path with query", "/history?page=2", "/history?page=2"},
		{"protocol relative", "//evil.example", "/"},
		{"absolute url", "https://evil.example", "/"},
		{"backslash", `/\\evil.example`, "/"},
		{"relative path", "history", "/"},
		{"control character", "/pa\u0000th", "/"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := safeNext(tc.in); got != tc.want {
				t.Fatalf("safeNext(%q): want %q, got %q", tc.in, tc.want, got)
			}
		})
	}
}
