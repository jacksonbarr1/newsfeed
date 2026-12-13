// Package auth implements single-owner login with passkeys (WebAuthn),
// one-time recovery codes, enrollment tokens and cookie sessions. No passwords.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

const (
	SessionCookie   = "nf_session"
	ceremonyCookie  = "nf_ceremony"
	enrollCookie    = "nf_enroll"
	ceremonyTTL     = 5 * time.Minute
	EnrollTTL       = 24 * time.Hour
	recoveryCodeNum = 10
)

var ownerID = []byte("newsfeed-owner")

// Service holds auth state.
type Service struct {
	DB     *sql.DB
	WA     *webauthn.WebAuthn
	Origin string

	mu         sync.Mutex
	ceremonies map[string]ceremony
	failures   []time.Time
}

type ceremony struct {
	data    webauthn.SessionData
	expires time.Time
	kind    string // register | login
}

// New configures WebAuthn for origin (e.g. https://newsfeed.darkestnode.net).
func New(d *sql.DB, origin string) (*Service, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("NEWSFEED_ORIGIN must be an absolute URL, got %q", origin)
	}
	wa, err := webauthn.New(&webauthn.Config{
		RPID:          u.Hostname(),
		RPDisplayName: "newsfeed",
		RPOrigins:     []string{strings.TrimRight(origin, "/")},
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:      protocol.ResidentKeyRequirementRequired,
			UserVerification: protocol.VerificationRequired,
		},
	})
	if err != nil {
		return nil, err
	}
	return &Service{DB: d, WA: wa, Origin: strings.TrimRight(origin, "/"), ceremonies: map[string]ceremony{}}, nil
}

// ---------- helpers ----------

// Cookies are SameSite=Lax so links opened from other apps still find the
// session; cross-site POSTs are refused by the web layer's Origin check.

func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return strings.ToLower(strings.TrimRight(base32.StdEncoding.EncodeToString(b), "="))
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func (s *Service) secureCookies() bool { return strings.HasPrefix(s.Origin, "https://") }

func (s *Service) setCookie(w http.ResponseWriter, name, value string, maxAge time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", HttpOnly: true, Secure: s.secureCookies(),
		SameSite: http.SameSiteLaxMode, MaxAge: int(maxAge.Seconds()),
	})
}

func (s *Service) clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", HttpOnly: true, Secure: s.secureCookies(),
		SameSite: http.SameSiteLaxMode, MaxAge: -1})
}

// ---------- owner / credentials ----------

type owner struct{ creds []webauthn.Credential }

func (o owner) WebAuthnID() []byte                         { return ownerID }
func (o owner) WebAuthnName() string                       { return "owner" }
func (o owner) WebAuthnDisplayName() string                { return "newsfeed owner" }
func (o owner) WebAuthnCredentials() []webauthn.Credential { return o.creds }

// Credential is a stored passkey as shown in admin.
type Credential struct {
	ID         int64
	Name       string
	CreatedAt  int64
	LastUsedAt sql.NullInt64
}

func (s *Service) loadOwner() (owner, error) {
	rows, err := s.DB.Query(`SELECT data FROM credentials`)
	if err != nil {
		return owner{}, err
	}
	defer rows.Close()
	var o owner
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return o, err
		}
		var c webauthn.Credential
		if err := json.Unmarshal([]byte(data), &c); err != nil {
			return o, err
		}
		o.creds = append(o.creds, c)
	}
	return o, rows.Err()
}

// HasCredentials reports whether any passkey is registered.
func (s *Service) HasCredentials() bool {
	var n int
	s.DB.QueryRow(`SELECT COUNT(*) FROM credentials`).Scan(&n)
	return n > 0
}

// ListCredentials returns registered passkeys.
func (s *Service) ListCredentials() ([]Credential, error) {
	rows, err := s.DB.Query(`SELECT id, name, created_at, last_used_at FROM credentials ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Credential
	for rows.Next() {
		var c Credential
		if err := rows.Scan(&c.ID, &c.Name, &c.CreatedAt, &c.LastUsedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// DeleteCredential removes a passkey, refusing to remove the last one.
func (s *Service) DeleteCredential(id int64) error {
	var n int
	s.DB.QueryRow(`SELECT COUNT(*) FROM credentials`).Scan(&n)
	if n <= 1 {
		return errors.New("refusing to delete the last passkey: add another one first")
	}
	_, err := s.DB.Exec(`DELETE FROM credentials WHERE id = ?`, id)
	return err
}

// ---------- enrollment tokens ----------

// CreateEnrollToken stores a one-time token that allows registering a passkey
// without being logged in, and returns it.
func (s *Service) CreateEnrollToken() (string, error) {
	tok := randomToken(20)
	_, err := s.DB.Exec(`INSERT INTO enroll_tokens(token_hash, expires_at) VALUES (?, ?)`,
		hash(tok), time.Now().Add(EnrollTTL).Unix())
	return tok, err
}

// ValidEnrollToken reports whether tok is a live enrollment token.
func (s *Service) ValidEnrollToken(tok string) bool {
	if tok == "" {
		return false
	}
	var n int
	s.DB.QueryRow(`SELECT COUNT(*) FROM enroll_tokens WHERE token_hash = ? AND expires_at > ?`,
		hash(tok), time.Now().Unix()).Scan(&n)
	return n > 0
}

// StartEnroll validates tok and remembers it in a short-lived cookie for the ceremony.
func (s *Service) StartEnroll(w http.ResponseWriter, tok string) bool {
	if !s.ValidEnrollToken(tok) {
		return false
	}
	s.setCookie(w, enrollCookie, tok, 30*time.Minute)
	return true
}

// ---------- sessions ----------

// Session is a login session as shown in admin.
type Session struct {
	Hash       string
	CreatedAt  int64
	ExpiresAt  int64
	LastSeenAt int64
	UserAgent  string
	Method     string
	Current    bool
}

// CreateSession logs the browser in.
func (s *Service) CreateSession(w http.ResponseWriter, r *http.Request, method string, days int) error {
	tok := randomToken(32)
	now := time.Now()
	ua := r.UserAgent()
	if len(ua) > 200 {
		ua = ua[:200]
	}
	if _, err := s.DB.Exec(`INSERT INTO sessions(token_hash, created_at, expires_at, last_seen_at, user_agent, method)
		VALUES (?, ?, ?, ?, ?, ?)`, hash(tok), now.Unix(), now.AddDate(0, 0, days).Unix(), now.Unix(), ua, method); err != nil {
		return err
	}
	s.setCookie(w, SessionCookie, tok, time.Duration(days)*24*time.Hour)
	return nil
}

// Authenticated reports whether r carries a live session, refreshing last-seen.
func (s *Service) Authenticated(r *http.Request) bool {
	c, err := r.Cookie(SessionCookie)
	if err != nil || c.Value == "" {
		return false
	}
	h := hash(c.Value)
	now := time.Now().Unix()
	res, err := s.DB.Exec(`UPDATE sessions SET last_seen_at = ? WHERE token_hash = ? AND expires_at > ?`, now, h, now)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

// CurrentHash returns the session hash of r, or "".
func CurrentHash(r *http.Request) string {
	c, err := r.Cookie(SessionCookie)
	if err != nil || c.Value == "" {
		return ""
	}
	return hash(c.Value)
}

// Logout ends the current session.
func (s *Service) Logout(w http.ResponseWriter, r *http.Request) {
	if h := CurrentHash(r); h != "" {
		s.DB.Exec(`DELETE FROM sessions WHERE token_hash = ?`, h)
	}
	s.clearCookie(w, SessionCookie)
}

// ListSessions returns live sessions.
func (s *Service) ListSessions(r *http.Request) ([]Session, error) {
	cur := CurrentHash(r)
	rows, err := s.DB.Query(`SELECT token_hash, created_at, expires_at, last_seen_at, user_agent, method
		FROM sessions WHERE expires_at > ? ORDER BY last_seen_at DESC`, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var ss Session
		if err := rows.Scan(&ss.Hash, &ss.CreatedAt, &ss.ExpiresAt, &ss.LastSeenAt, &ss.UserAgent, &ss.Method); err != nil {
			return nil, err
		}
		ss.Current = ss.Hash == cur
		out = append(out, ss)
	}
	return out, rows.Err()
}

// RevokeSession deletes a session by hash.
func (s *Service) RevokeSession(h string) error {
	_, err := s.DB.Exec(`DELETE FROM sessions WHERE token_hash = ?`, h)
	return err
}

// ---------- recovery codes ----------

// NewRecoveryCodes replaces all recovery codes and returns the new plaintext codes.
func (s *Service) NewRecoveryCodes() ([]string, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM recovery_codes`); err != nil {
		return nil, err
	}
	var codes []string
	for i := 0; i < recoveryCodeNum; i++ {
		raw := randomToken(10)[:12] // 60 bits
		code := raw[:4] + "-" + raw[4:8] + "-" + raw[8:12]
		if _, err := tx.Exec(`INSERT INTO recovery_codes(code_hash) VALUES (?)`, hash(code)); err != nil {
			return nil, err
		}
		codes = append(codes, code)
	}
	return codes, tx.Commit()
}

// RecoveryCodesLeft counts unused recovery codes.
func (s *Service) RecoveryCodesLeft() int {
	var n int
	s.DB.QueryRow(`SELECT COUNT(*) FROM recovery_codes WHERE used_at IS NULL`).Scan(&n)
	return n
}

// ErrThrottled means too many failed attempts recently.
var ErrThrottled = errors.New("too many failed attempts; wait 15 minutes")

func (s *Service) throttled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := time.Now().Add(-15 * time.Minute)
	keep := s.failures[:0]
	for _, t := range s.failures {
		if t.After(cutoff) {
			keep = append(keep, t)
		}
	}
	s.failures = keep
	return len(s.failures) >= 10
}

func (s *Service) fail() {
	s.mu.Lock()
	s.failures = append(s.failures, time.Now())
	s.mu.Unlock()
}

// UseRecoveryCode consumes a code. True on success.
func (s *Service) UseRecoveryCode(code string) (bool, error) {
	if s.throttled() {
		return false, ErrThrottled
	}
	code = strings.ToLower(strings.TrimSpace(code))
	res, err := s.DB.Exec(`UPDATE recovery_codes SET used_at = ? WHERE code_hash = ? AND used_at IS NULL`,
		time.Now().Unix(), hash(code))
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		s.fail()
		return false, nil
	}
	return true, nil
}

// ---------- WebAuthn ceremonies ----------

func (s *Service) putCeremony(w http.ResponseWriter, kind string, data *webauthn.SessionData) {
	id := randomToken(16)
	s.mu.Lock()
	now := time.Now()
	for k, c := range s.ceremonies {
		if now.After(c.expires) {
			delete(s.ceremonies, k)
		}
	}
	s.ceremonies[id] = ceremony{data: *data, expires: now.Add(ceremonyTTL), kind: kind}
	s.mu.Unlock()
	s.setCookie(w, ceremonyCookie, id, ceremonyTTL)
}

func (s *Service) takeCeremony(w http.ResponseWriter, r *http.Request, kind string) (webauthn.SessionData, error) {
	c, err := r.Cookie(ceremonyCookie)
	if err != nil {
		return webauthn.SessionData{}, errors.New("no ceremony in progress")
	}
	s.clearCookie(w, ceremonyCookie)
	s.mu.Lock()
	defer s.mu.Unlock()
	cer, ok := s.ceremonies[c.Value]
	delete(s.ceremonies, c.Value)
	if !ok || cer.kind != kind || time.Now().After(cer.expires) {
		return webauthn.SessionData{}, errors.New("ceremony expired; try again")
	}
	return cer.data, nil
}

// enrollToken returns the enrollment token from the cookie if still valid.
func (s *Service) enrollToken(r *http.Request) string {
	c, err := r.Cookie(enrollCookie)
	if err != nil || !s.ValidEnrollToken(c.Value) {
		return ""
	}
	return c.Value
}

// MayRegister reports whether r may add a passkey: logged in, or holding an enrollment token.
func (s *Service) MayRegister(r *http.Request) bool {
	return s.Authenticated(r) || s.enrollToken(r) != ""
}

// BeginRegistration starts adding a passkey.
func (s *Service) BeginRegistration(w http.ResponseWriter) (*protocol.CredentialCreation, error) {
	o, err := s.loadOwner()
	if err != nil {
		return nil, err
	}
	var excl []protocol.CredentialDescriptor
	for _, c := range o.creds {
		excl = append(excl, c.Descriptor())
	}
	opts, data, err := s.WA.BeginRegistration(o,
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
		webauthn.WithExclusions(excl))
	if err != nil {
		return nil, err
	}
	s.putCeremony(w, "register", data)
	return opts, nil
}

// RegistrationResult tells the page what to show after adding a passkey.
type RegistrationResult struct {
	RecoveryCodes []string `json:"recoveryCodes,omitempty"`
}

// FinishRegistration verifies and stores the new passkey. Via an enrollment
// token it also consumes the token, logs in, and issues first recovery codes.
func (s *Service) FinishRegistration(w http.ResponseWriter, r *http.Request, name string, sessionDays int) (RegistrationResult, error) {
	var res RegistrationResult
	loggedIn := s.Authenticated(r)
	tok := s.enrollToken(r)
	if !loggedIn && tok == "" {
		return res, errors.New("not allowed")
	}
	data, err := s.takeCeremony(w, r, "register")
	if err != nil {
		return res, err
	}
	o, err := s.loadOwner()
	if err != nil {
		return res, err
	}
	cred, err := s.WA.FinishRegistration(o, data, r)
	if err != nil {
		return res, fmt.Errorf("passkey not accepted: %w", err)
	}
	blob, _ := json.Marshal(cred)
	name = strings.TrimSpace(name)
	if name == "" {
		name = "passkey " + time.Now().Format("2006-01-02")
	}
	if len(name) > 60 {
		name = name[:60]
	}
	if _, err := s.DB.Exec(`INSERT INTO credentials(cred_id, data, name, created_at) VALUES (?, ?, ?, ?)`,
		cred.ID, string(blob), name, time.Now().Unix()); err != nil {
		return res, err
	}
	if tok != "" {
		s.DB.Exec(`DELETE FROM enroll_tokens WHERE token_hash = ?`, hash(tok))
		s.clearCookie(w, enrollCookie)
	}
	if !loggedIn {
		if err := s.CreateSession(w, r, "passkey", sessionDays); err != nil {
			return res, err
		}
	}
	if s.RecoveryCodesLeft() == 0 {
		codes, err := s.NewRecoveryCodes()
		if err != nil {
			return res, err
		}
		res.RecoveryCodes = codes
	}
	return res, nil
}

// BeginLogin starts a discoverable (username-less) passkey login.
func (s *Service) BeginLogin(w http.ResponseWriter) (*protocol.CredentialAssertion, error) {
	if s.throttled() {
		return nil, ErrThrottled
	}
	opts, data, err := s.WA.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, err
	}
	s.putCeremony(w, "login", data)
	return opts, nil
}

// FinishLogin verifies the assertion and creates a session.
func (s *Service) FinishLogin(w http.ResponseWriter, r *http.Request, sessionDays int) error {
	if s.throttled() {
		return ErrThrottled
	}
	data, err := s.takeCeremony(w, r, "login")
	if err != nil {
		return err
	}
	o, err := s.loadOwner()
	if err != nil {
		return err
	}
	handler := func(rawID, userHandle []byte) (webauthn.User, error) {
		if string(userHandle) != string(ownerID) {
			return nil, errors.New("unknown user")
		}
		return o, nil
	}
	cred, err := s.WA.FinishDiscoverableLogin(handler, data, r)
	if err != nil {
		s.fail()
		return fmt.Errorf("passkey not accepted: %w", err)
	}
	blob, _ := json.Marshal(cred)
	s.DB.Exec(`UPDATE credentials SET data = ?, last_used_at = ? WHERE cred_id = ?`, string(blob), time.Now().Unix(), cred.ID)
	return s.CreateSession(w, r, "passkey", sessionDays)
}
