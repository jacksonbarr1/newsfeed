package auth

import (
	"database/sql"
	"net/http"
	"strings"
	"time"
)

// WidgetToken describes the dashboard widget token, if one exists.
type WidgetToken struct {
	Exists     bool
	CreatedAt  int64
	LastUsedAt sql.NullInt64
}

// NewWidgetToken replaces the widget token and returns the new plaintext.
// It is read-only: it unlocks GET /api/widget and nothing else.
func (s *Service) NewWidgetToken() (string, error) {
	tok := "nfw_" + randomToken(32)
	_, err := s.DB.Exec(`INSERT INTO widget_token(id, token_hash, created_at, last_used_at) VALUES (1, ?, ?, NULL)
		ON CONFLICT(id) DO UPDATE SET token_hash=excluded.token_hash, created_at=excluded.created_at, last_used_at=NULL`,
		hash(tok), time.Now().Unix())
	return tok, err
}

// RevokeWidgetToken deletes the widget token.
func (s *Service) RevokeWidgetToken() error {
	_, err := s.DB.Exec(`DELETE FROM widget_token`)
	return err
}

// WidgetTokenInfo reports whether a widget token exists and when it was used.
func (s *Service) WidgetTokenInfo() WidgetToken {
	var t WidgetToken
	if err := s.DB.QueryRow(`SELECT created_at, last_used_at FROM widget_token WHERE id = 1`).Scan(&t.CreatedAt, &t.LastUsedAt); err == nil {
		t.Exists = true
	}
	return t
}

// ValidWidgetToken checks "Authorization: Bearer <token>" and records the use.
// Tokens are 256 random bits and only their hash is stored, so no throttling is needed.
func (s *Service) ValidWidgetToken(r *http.Request) bool {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	tok = strings.TrimSpace(tok)
	if !ok || tok == "" {
		return false
	}
	res, err := s.DB.Exec(`UPDATE widget_token SET last_used_at = ? WHERE id = 1 AND token_hash = ?`, time.Now().Unix(), hash(tok))
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}
