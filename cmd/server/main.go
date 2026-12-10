package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gaborgoczan/nacho/internal/auth"
	"github.com/gaborgoczan/nacho/internal/config"
	"github.com/gaborgoczan/nacho/internal/database"
	"github.com/gaborgoczan/nacho/internal/db"
	"github.com/gaborgoczan/nacho/internal/static"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	sqlDB, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer sqlDB.Close()

	pages, err := loadPages()
	if err != nil {
		return err
	}

	queries := db.New(sqlDB)
	sessions := auth.NewSessionStore(queries, cfg.IdleTTL, cfg.SessionTTL)

	app := &app{
		cfg:      cfg,
		queries:  queries,
		sqlDB:    sqlDB,
		sessions: sessions,
		pages:    pages,
		throttle: newLoginThrottle(time.Now),
	}

	mux := http.NewServeMux()

	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static.FS)))

	mux.HandleFunc("GET /login", app.loginPage)
	mux.HandleFunc("POST /login", app.loginSubmit)
	mux.HandleFunc("POST /logout", app.logout)

	mux.Handle("GET /{$}", requireAuth(sessions, http.HandlerFunc(app.home)))

	masterData := func(h http.HandlerFunc) http.Handler {
		return requireAuth(sessions, requireAnyRole([]string{auth.RoleAdmin, auth.RoleManager}, h))
	}
	adminOnly := func(h http.HandlerFunc) http.Handler {
		return requireAuth(sessions, requireAnyRole([]string{auth.RoleAdmin}, h))
	}
	mux.Handle("GET /products", masterData(app.productsPage))
	mux.Handle("GET /products/new", masterData(app.productNewPage))
	mux.Handle("POST /products", masterData(app.productCreate))
	mux.Handle("GET /products/{id}/edit", masterData(app.productEditPage))
	mux.Handle("POST /products/{id}", masterData(app.productUpdate))
	mux.Handle("POST /products/{id}/active", masterData(app.productToggleActive))
	mux.Handle("GET /products/{id}/delete", adminOnly(app.productDeletePage))
	mux.Handle("POST /products/{id}/delete", adminOnly(app.productDelete))
	mux.Handle("GET /admin/unlock", adminOnly(app.unlockPage))
	mux.Handle("POST /admin/unlock", adminOnly(app.unlockSubmit))

	authed := func(h http.HandlerFunc) http.Handler {
		return requireAuth(sessions, h)
	}
	mux.Handle("GET /counts", authed(app.countsPage))
	mux.Handle("GET /counts/new", authed(app.countNewPage))
	mux.Handle("POST /counts", authed(app.countCreate))
	mux.Handle("GET /counts/{id}", authed(app.countPage))
	mux.Handle("POST /counts/{id}", authed(app.countSave))
	mux.Handle("GET /counts/{id}/correct", authed(app.countCorrectPage))
	mux.Handle("POST /counts/{id}/correct", authed(app.countCorrectSubmit))
	mux.Handle("POST /counts/{id}/discard", authed(app.countDiscard))
	mux.Handle("GET /counts/export.csv", masterData(app.countsExportCSV))
	mux.Handle("GET /counts/export.json", masterData(app.countsExportJSON))
	mux.Handle("GET /counts/{id}/export.csv", masterData(app.countExportCSV))
	mux.Handle("GET /counts/{id}/export.json", masterData(app.countExportJSON))

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		pingCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := sqlDB.PingContext(pingCtx); err != nil {
			log.Printf("healthz: %v", err)
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("ok\n"))
	})

	go deleteExpiredSessions(ctx, sessions)

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() {
		log.Printf("listening on http://localhost:%s", cfg.Port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
	}()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	log.Print("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	return srv.Shutdown(shutdownCtx)
}

// deleteExpiredSessions clears dead rows once an hour. Lookup already rejects
// expired tokens; this only stops the table from growing without bound.
func deleteExpiredSessions(ctx context.Context, sessions *auth.SessionStore) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			deleted, err := sessions.DeleteExpired(ctx)
			if err != nil {
				log.Printf("sessions: delete expired: %v", err)
				continue
			}
			if deleted > 0 {
				log.Printf("sessions: deleted %d expired", deleted)
			}
		}
	}
}
