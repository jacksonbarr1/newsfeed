package web

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jacksonbarr1/newsfeed/internal/auth"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func jsonErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if s.Auth.Authenticated(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.render(w, r, "login", 200, Page{Title: "newsfeed · sign in", Data: struct{ HasPasskeys bool }{s.Auth.HasCredentials()}})
}

func (s *Server) loginBegin(w http.ResponseWriter, r *http.Request) {
	opts, err := s.Auth.BeginLogin(w)
	if errors.Is(err, auth.ErrThrottled) {
		jsonErr(w, http.StatusTooManyRequests, err.Error())
		return
	}
	if err != nil {
		s.Log.Error("login begin", "err", err)
		jsonErr(w, 500, "could not start sign-in")
		return
	}
	writeJSON(w, 200, opts)
}

func (s *Server) loginFinish(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := s.Auth.FinishLogin(w, r, s.settings().SessionDays); err != nil {
		s.Log.Warn("login failed", "err", err)
		jsonErr(w, http.StatusUnauthorized, "sign-in failed: "+err.Error())
		return
	}
	writeJSON(w, 200, map[string]string{"next": "/"})
}

func (s *Server) loginRecovery(w http.ResponseWriter, r *http.Request) {
	ok, err := s.Auth.UseRecoveryCode(r.FormValue("code"))
	page := Page{Title: "newsfeed · sign in", Data: struct{ HasPasskeys bool }{s.Auth.HasCredentials()}}
	if err != nil {
		page.Err = err.Error()
		s.render(w, r, "login", http.StatusTooManyRequests, page)
		return
	}
	if !ok {
		page.Err = "That recovery code is not valid (or was already used)."
		s.render(w, r, "login", http.StatusUnauthorized, page)
		return
	}
	s.Log.Warn("signed in with a recovery code", "left", s.Auth.RecoveryCodesLeft())
	if err := s.Auth.CreateSession(w, r, "recovery", 1); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin/security?ok=recovered", http.StatusSeeOther)
}

func (s *Server) enrollPage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("started") == "1" && s.Auth.MayRegister(r) {
		s.render(w, r, "enroll", 200, Page{Title: "newsfeed · enroll"})
		return
	}
	tok := r.URL.Query().Get("token")
	if !s.Auth.StartEnroll(w, tok) {
		s.render(w, r, "enroll", http.StatusForbidden, Page{Title: "newsfeed · enroll",
			Err: "This enrollment link is invalid or expired. Run `newsfeed admin enroll` in the container for a new one."})
		return
	}
	// Drop the token from the address bar and history.
	http.Redirect(w, r, "/enroll?started=1", http.StatusSeeOther)
}

func (s *Server) registerBegin(w http.ResponseWriter, r *http.Request) {
	if !s.Auth.MayRegister(r) {
		jsonErr(w, http.StatusForbidden, "not allowed: sign in or use an enrollment link")
		return
	}
	opts, err := s.Auth.BeginRegistration(w)
	if err != nil {
		s.Log.Error("register begin", "err", err)
		jsonErr(w, 500, "could not start registration")
		return
	}
	writeJSON(w, 200, opts)
}

func (s *Server) registerFinish(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	res, err := s.Auth.FinishRegistration(w, r, r.URL.Query().Get("name"), s.settings().SessionDays)
	if err != nil {
		s.Log.Warn("register failed", "err", err)
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.Log.Info("passkey registered")
	writeJSON(w, 200, res)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.Auth.Logout(w, r)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
