package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gaborgoczan/nacho/internal/auth"
)

func TestHomeShowsHungarianSessionDetails(t *testing.T) {
	a := newTestApp(t)
	for role, label := range map[string]string{
		auth.RoleAdmin: "Admin", auth.RoleManager: "Manager", auth.RoleWaiter: "Pincér",
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		session := auth.Session{Role: role, ExpiresAt: time.Date(2026, 12, 7, 22, 1, 0, 0, time.UTC)}
		rec := httptest.NewRecorder()
		a.home(rec, r.WithContext(withSession(r.Context(), session)))
		for _, want := range []string{`lang="hu"`, "Szerepkör: " + label, "2026.12.07. 22:01", ">Standok</a>"} {
			if !strings.Contains(rec.Body.String(), want) {
				t.Errorf("home for %s: missing %q", role, want)
			}
		}
	}
}
