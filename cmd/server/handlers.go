package main

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"strings"

	"github.com/gaborgoczan/nacho/internal/auth"
	"github.com/gaborgoczan/nacho/internal/config"
	"github.com/gaborgoczan/nacho/internal/db"
	"github.com/gaborgoczan/nacho/internal/templates"
)

type app struct {
	cfg      config.Config
	queries  *db.Queries
	sqlDB    *sql.DB
	sessions *auth.SessionStore
	pages    map[string]*template.Template
	throttle *loginThrottle
}

type loginData struct {
	Title    string
	Error    string
	Username string
	Next     string
}

type homeData struct {
	Title     string
	User      auth.Session
	Expires   string
	CanManage bool
	CanAdmin  bool
}

// loadPages parses one template set per page. The pages share layout.html but
// each defines its own "content", so they cannot live in one template set.
func loadPages() (map[string]*template.Template, error) {
	pages := make(map[string]*template.Template, 8)

	for _, name := range []string{"login", "home", "products", "product_form", "product_delete", "counts", "count_new", "count", "count_correct", "unlock"} {
		t, err := template.New(name).
			Funcs(template.FuncMap{
				"qty":       formatQuantity,
				"date":      formatDate,
				"datetime":  formatDateTime,
				"auditDate": formatAuditDate,
				"roleName":  roleName,
			}).
			ParseFS(templates.FS, "layout.html", name+".html")
		if err != nil {
			return nil, fmt.Errorf("parse %s template: %w", name, err)
		}
		pages[name] = t
	}

	return pages, nil
}

func (a *app) render(w http.ResponseWriter, status int, page string, data any) {
	t, ok := a.pages[page]
	if !ok {
		log.Printf("render: unknown page %q", page)
		http.Error(w, "Belső szerverhiba", http.StatusInternalServerError)
		return
	}

	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout", data); err != nil {
		log.Printf("render %q: %v", page, err)
		http.Error(w, "Belső szerverhiba", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	buf.WriteTo(w)
}

func (a *app) loginPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentSession(r); ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	a.render(w, http.StatusOK, "login", loginData{
		Title: "Bejelentkezés",
		Next:  safeNext(r.URL.Query().Get("next")),
	})
}

func (a *app) loginSubmit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		a.render(w, http.StatusBadRequest, "login", loginData{
			Title: "Bejelentkezés",
			Next:  "/",
			Error: "Nem sikerült beolvasni az űrlapot. Próbáld újra.",
		})
		return
	}

	username := strings.ToLower(strings.TrimSpace(r.PostFormValue("username")))
	password := r.PostFormValue("password")
	next := safeNext(r.PostFormValue("next"))

	data := loginData{
		Title:    "Bejelentkezés",
		Username: username,
		Next:     next,
		Error:    "Hibás felhasználónév vagy jelszó.",
	}

	key := loginKey(r, username)
	if !a.throttle.Allow(key) {
		data.Error = "Túl sok próbálkozás. Próbáld újra néhány perc múlva."
		a.render(w, http.StatusTooManyRequests, "login", data)
		return
	}

	if username == "" || password == "" {
		a.throttle.Fail(key)
		a.render(w, http.StatusUnauthorized, "login", data)
		return
	}

	user, err := a.queries.GetUserByUsername(r.Context(), username)
	if errors.Is(err, sql.ErrNoRows) {
		// Spend the same time as a real comparison so response timing does not
		// reveal which usernames exist.
		auth.BurnPasswordComparison(password)
		a.throttle.Fail(key)
		a.render(w, http.StatusUnauthorized, "login", data)
		return
	}
	if err != nil {
		log.Printf("login: look up user: %v", err)
		http.Error(w, "Belső szerverhiba", http.StatusInternalServerError)
		return
	}

	if err := auth.ComparePassword(user.PasswordHash, password); err != nil {
		if !errors.Is(err, auth.ErrInvalidCredentials) {
			log.Printf("login: compare password for user %d: %v", user.ID, err)
			http.Error(w, "Belső szerverhiba", http.StatusInternalServerError)
			return
		}
		a.throttle.Fail(key)
		a.render(w, http.StatusUnauthorized, "login", data)
		return
	}

	if user.DisabledAt.Valid {
		a.throttle.Fail(key)
		a.render(w, http.StatusUnauthorized, "login", data)
		return
	}

	token, expiresAt, err := a.sessions.Create(r.Context(), user.ID)
	if err != nil {
		log.Printf("login: create session: %v", err)
		http.Error(w, "Belső szerverhiba", http.StatusInternalServerError)
		return
	}

	a.throttle.Success(key)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   a.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
		Expires:  expiresAt,
		MaxAge:   int(a.cfg.SessionTTL.Seconds()),
	})
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (a *app) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookie); err == nil {
		if err := a.sessions.Revoke(r.Context(), cookie.Value); err != nil {
			log.Printf("logout: revoke session: %v", err)
		}
	}

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   a.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (a *app) home(w http.ResponseWriter, r *http.Request) {
	sess, ok := userFromContext(r.Context())
	if !ok {
		log.Print("home: no session in context; route is missing requireAuth")
		http.Error(w, "Belső szerverhiba", http.StatusInternalServerError)
		return
	}

	a.render(w, http.StatusOK, "home", homeData{
		Title:     "Készlet",
		User:      sess,
		Expires:   formatDateTime(sess.ExpiresAt),
		CanManage: sess.Role == auth.RoleAdmin || sess.Role == auth.RoleManager,
		CanAdmin:  sess.Role == auth.RoleAdmin,
	})
}

func roleName(role string) string {
	switch role {
	case auth.RoleAdmin:
		return "Admin"
	case auth.RoleManager:
		return "Manager"
	case auth.RoleWaiter:
		return "Pincér"
	default:
		return "Ismeretlen"
	}
}

func pageNotFound(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "Az oldal nem található.", http.StatusNotFound)
}

// currentSession is for pages that must know whether someone is already signed
// in (the login page). It deliberately swallows lookup failures.
func (a *app) currentSession(r *http.Request) (auth.Session, bool) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return auth.Session{}, false
	}

	sess, err := a.sessions.Lookup(r.Context(), cookie.Value)
	if err != nil {
		if !errors.Is(err, auth.ErrNoSession) {
			log.Printf("currentSession: %v", err)
		}
		return auth.Session{}, false
	}

	return sess, true
}
