package web

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/jacksonbarr1/newsfeed/internal/edition"
	"github.com/jacksonbarr1/newsfeed/internal/settings"
)

type editionData struct {
	View     edition.View
	Next     time.Time
	HasNext  bool
	IsLatest bool
	Unread   []edition.Summary // other editions with unread items
}

func (s *Server) nextEdition(st settings.Settings) (time.Time, bool) {
	slots, err := settings.ParseSlots(st.Slots)
	if err != nil {
		return time.Time{}, false
	}
	return settings.Next(slots, time.Now(), st.Location())
}

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	id, ok := edition.LatestID(s.DB)
	if !ok {
		st := s.settings()
		next, has := s.nextEdition(st)
		s.render(w, r, "empty", 200, Page{Title: "newsfeed", Nav: "edition", Data: editionData{Next: next, HasNext: has}})
		return
	}
	s.showEdition(w, r, id, true)
}

func (s *Server) editionPage(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	latest, _ := edition.LatestID(s.DB)
	s.showEdition(w, r, id, id == latest)
}

func (s *Server) showEdition(w http.ResponseWriter, r *http.Request, id int64, isLatest bool) {
	st := s.settings()
	v, err := edition.Load(s.DB, id, st.Layout, st.Location())
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	next, has := s.nextEdition(st)
	data := editionData{View: v, Next: next, HasNext: has, IsLatest: isLatest}
	if isLatest {
		all, err := edition.List(s.DB, st.Location())
		if err == nil {
			for _, e := range all {
				if e.ID != id && e.Unread > 0 {
					data.Unread = append(data.Unread, e)
				}
			}
		}
	}
	nav := "edition"
	if !isLatest {
		nav = "editions"
	}
	s.render(w, r, "edition", 200, Page{Title: "newsfeed · " + v.ScheduledAt.Format("Mon 15:04"), Nav: nav, Data: data})
}

func (s *Server) editionsPage(w http.ResponseWriter, r *http.Request) {
	st := s.settings()
	list, err := edition.List(s.DB, st.Location())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	next, has := s.nextEdition(st)
	s.render(w, r, "editions", 200, Page{Title: "newsfeed · editions", Nav: "editions",
		Data: struct {
			List          []edition.Summary
			Next          time.Time
			HasNext       bool
			RetentionDays int
		}{list, next, has, st.RetentionDays}})
}

func (s *Server) open(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	u, err := edition.Open(s.DB, id, r.URL.Query().Get("d") == "1")
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, u, http.StatusFound)
}

func (s *Server) setDismissed(w http.ResponseWriter, r *http.Request, v bool) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := edition.SetDismissed(s.DB, id, v); err != nil {
		s.fail(w, r, err)
		return
	}
	if r.Header.Get("X-Requested-With") == "fetch" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	back(w, r, "/")
}

func (s *Server) dismiss(w http.ResponseWriter, r *http.Request) { s.setDismissed(w, r, true) }
func (s *Server) restore(w http.ResponseWriter, r *http.Request) { s.setDismissed(w, r, false) }

func (s *Server) markEditionRead(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := edition.MarkAllRead(s.DB, id); err != nil {
		s.fail(w, r, err)
		return
	}
	back(w, r, "/")
}
