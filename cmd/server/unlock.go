package main

import (
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gaborgoczan/nacho/internal/auth"
)

const maxUnlockUsernameLen = 80

type unlockData struct {
	Title    string
	User     auth.Session
	Username string
	Error    string
	Notice   string
	Locked   []string
}

func (a *app) unlockPage(w http.ResponseWriter, r *http.Request) {
	sess, ok := userFromContext(r.Context())
	if !ok {
		log.Print("unlockPage: no session in context; route is missing requireAuth")
		http.Error(w, "Belső szerverhiba", http.StatusInternalServerError)
		return
	}

	data := unlockData{
		Title:  "Bejelentkezés feloldása",
		User:   sess,
		Locked: a.throttle.LockedUsernames(),
	}

	if username := strings.TrimSpace(r.URL.Query().Get("username")); username != "" {
		data.Username = username
		if cleared, err := strconv.Atoi(r.URL.Query().Get("cleared")); err == nil && cleared > 0 {
			data.Notice = fmt.Sprintf("A(z) %s zárolása feloldva. Most már újra próbálkozhat.", username)
		} else {
			data.Notice = fmt.Sprintf("A(z) %s nincs zárolva.", username)
		}
	}

	a.render(w, http.StatusOK, "unlock", data)
}

func (a *app) unlockSubmit(w http.ResponseWriter, r *http.Request) {
	sess, ok := userFromContext(r.Context())
	if !ok {
		log.Print("unlockSubmit: no session in context; route is missing requireAuth")
		http.Error(w, "Belső szerverhiba", http.StatusInternalServerError)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := r.ParseForm(); err != nil {
		a.render(w, http.StatusBadRequest, "unlock", unlockData{
			Title:  "Bejelentkezés feloldása",
			User:   sess,
			Error:  "Nem sikerült beolvasni az űrlapot. Próbáld újra.",
			Locked: a.throttle.LockedUsernames(),
		})
		return
	}

	username := strings.ToLower(strings.TrimSpace(r.PostFormValue("username")))
	switch {
	case username == "":
		a.render(w, http.StatusBadRequest, "unlock", unlockData{
			Title:  "Bejelentkezés feloldása",
			User:   sess,
			Error:  "Add meg a feloldandó felhasználónevet.",
			Locked: a.throttle.LockedUsernames(),
		})
		return
	case utf8.RuneCountInString(username) > maxUnlockUsernameLen:
		a.render(w, http.StatusBadRequest, "unlock", unlockData{
			Title:    "Bejelentkezés feloldása",
			User:     sess,
			Username: username,
			Error:    "A felhasználónév túl hosszú.",
			Locked:   a.throttle.LockedUsernames(),
		})
		return
	}

	cleared := a.throttle.Unlock(username)

	query := url.Values{
		"username": {username},
		"cleared":  {strconv.Itoa(cleared)},
	}
	http.Redirect(w, r, "/admin/unlock?"+query.Encode(), http.StatusSeeOther)
}
