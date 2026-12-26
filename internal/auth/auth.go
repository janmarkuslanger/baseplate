// Package auth handles admin users: login with rate limiting, sessions,
// CSRF and API keys.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/janmarkuslanger/baseplate/i18n"
	"github.com/janmarkuslanger/baseplate/password"
	"github.com/janmarkuslanger/baseplate/ratelimit"
	"github.com/janmarkuslanger/baseplate/storage"
)

// MaxBodySize limits request bodies of authenticated state-changing requests.
const MaxBodySize = 64 << 20

const (
	CookieName = "bp_session"
	// LoginCSRFCookie carries the login form's CSRF token (double submit:
	// the form field must match the cookie).
	LoginCSRFCookie = "bp_login_csrf"
	sessionTTL      = 14 * 24 * time.Hour
	// maxHashing bounds concurrent password checks at login. Each needs
	// 64 MiB (package password), so a login flood cannot exhaust memory.
	maxHashing = 4
)

var (
	ErrInvalidLogin = i18n.Key("login.invalid")
	ErrRateLimited  = i18n.Key("login.rateLimited")
)

// HashPassword is password.Hash.
func HashPassword(pw string) string { return password.Hash(pw) }

// CheckPassword is password.Check.
func CheckPassword(encoded, pw string) bool { return password.Check(encoded, pw) }

func token() string { return rand.Text() }

// tokenHash is what the store keeps of a session token, so a leaked
// database or backup holds no usable session cookies. The token is random
// (rand.Text: 128 bits or more), so plain SHA-256 suffices.
func tokenHash(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

// Manager issues and checks sessions.
type Manager struct {
	Store interface {
		storage.Users
		storage.Sessions
		storage.APIKeys
	}
	// SecureCookies forces the Secure flag (set when served behind HTTPS).
	SecureCookies bool
	// Logger records storage errors while checking a session
	// (slog.Default() if nil).
	Logger *slog.Logger

	// ipLimiter counts logins per client, accountLimiter per account.
	ipLimiter, accountLimiter ratelimit.Limiter
	// dummyHash is checked for unknown users so timing does not reveal
	// which e-mails exist.
	dummyOnce sync.Once
	dummyHash string

	slotsOnce sync.Once
	slots     chan struct{}
}

// Login checks credentials and creates a session. key identifies the client
// for rate limiting (typically the remote IP). The returned session carries
// the token for the cookie; the store keeps only its hash.
func (m *Manager) Login(ctx context.Context, key, email, pw string) (*storage.Session, error) {
	if !m.ipLimiter.Allow(key, limitMax, limitWindow) {
		return nil, ErrRateLimited
	}
	u, err := m.Store.GetUserByEmail(ctx, email)
	if errors.Is(err, storage.ErrNotFound) {
		u = nil // checked against a dummy hash, so timing does not reveal it
	} else if err != nil {
		return nil, err
	}
	account := accountKey(u, email)
	if !m.accountLimiter.Allow(account, accountLimitMax, limitWindow) {
		return nil, ErrRateLimited
	}
	release, err := m.acquire(ctx)
	if err != nil {
		return nil, err
	}
	var ok bool
	if u == nil {
		m.dummyOnce.Do(func() { m.dummyHash = HashPassword("dummy") })
		CheckPassword(m.dummyHash, pw)
	} else {
		ok = CheckPassword(u.PasswordHash, pw)
	}
	release()
	if !ok {
		return nil, ErrInvalidLogin
	}
	tok := token()
	s := storage.Session{Token: tokenHash(tok), UserID: u.ID, CSRF: token(), ExpiresAt: time.Now().Add(sessionTTL)}
	if err := m.Store.CreateSession(ctx, &s); err != nil {
		return nil, err
	}
	// A password change or removal of the user during the check above has
	// already deleted the user's sessions, but not this one. Its token is
	// not handed out then; the row is purged when it expires.
	cur, err := m.Store.GetUser(ctx, u.ID)
	if errors.Is(err, storage.ErrNotFound) || err == nil && cur.PasswordHash != u.PasswordHash {
		return nil, ErrInvalidLogin
	}
	if err != nil {
		return nil, fmt.Errorf("get user %d: %w", u.ID, err)
	}
	// Only this attempt is taken back: resetting the counts would let the
	// owner of one account clear them between guesses at another.
	m.ipLimiter.Release(key)
	m.accountLimiter.Release(account)
	s.Token = tok
	return &s, nil
}

// acquire waits for one of maxHashing slots, or until ctx ends.
func (m *Manager) acquire(ctx context.Context) (release func(), err error) {
	m.slotsOnce.Do(func() { m.slots = make(chan struct{}, maxHashing) })
	select {
	case m.slots <- struct{}{}:
		return func() { <-m.slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// LoginCSRF returns the CSRF token for the login form and sets it as a
// cookie. An existing token is kept, so several open login tabs work.
func (m *Manager) LoginCSRF(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie(LoginCSRFCookie); err == nil && c.Value != "" {
		return c.Value
	}
	tok := token()
	http.SetCookie(w, &http.Cookie{
		Name: LoginCSRFCookie, Value: tok, Path: "/admin/login",
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: m.SecureCookies || r.TLS != nil,
	})
	return tok
}

// CheckLoginCSRF reports whether the login form's csrf field matches the
// cookie set by LoginCSRF. It stops other sites from logging a visitor
// into an attacker's account.
func (m *Manager) CheckLoginCSRF(r *http.Request) bool {
	c, err := r.Cookie(LoginCSRFCookie)
	if err != nil || c.Value == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(r.FormValue("csrf")), []byte(c.Value)) == 1
}

// SetCookie sends the session cookie.
func (m *Manager) SetCookie(w http.ResponseWriter, r *http.Request, s *storage.Session) {
	c := m.sessionCookie(r, s.Token)
	c.Expires = s.ExpiresAt
	http.SetCookie(w, c)
}

// Logout deletes the current session and its cookie. If the session cannot
// be deleted, the cookie is kept and the error returned: the token would
// stay valid, so the user must not be told they are logged out.
func (m *Manager) Logout(w http.ResponseWriter, r *http.Request) error {
	if c, err := r.Cookie(CookieName); err == nil {
		if err := m.Store.DeleteSession(r.Context(), tokenHash(c.Value)); err != nil {
			return fmt.Errorf("delete session: %w", err)
		}
	}
	c := m.sessionCookie(r, "")
	c.MaxAge = -1
	http.SetCookie(w, c)
	return nil
}

// sessionCookie returns the session cookie with its security attributes;
// setting and deleting it must use the same ones.
func (m *Manager) sessionCookie(r *http.Request, value string) *http.Cookie {
	return &http.Cookie{
		Name: CookieName, Value: value, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: m.SecureCookies || r.TLS != nil,
	}
}

type ctxKey struct{}

// Current holds the authenticated user and session of a request. The
// session's Token is the stored hash, not the cookie value.
type Current struct {
	User    *storage.User
	Session *storage.Session
}

// FromContext returns the current user set by Require, or nil.
func FromContext(ctx context.Context) *Current {
	c, _ := ctx.Value(ctxKey{}).(*Current)
	return c
}

// Require redirects unauthenticated requests to loginPath and rejects
// state-changing requests without a valid CSRF token (form field or
// X-CSRF-Token header). Their bodies are limited to MaxBodySize.
func (m *Manager) Require(loginPath string, next http.Handler) http.Handler {
	return m.RequireLimit(loginPath, MaxBodySize, next)
}

// RequireLimit is Require with maxBody in place of MaxBodySize, for routes
// such as uploads that accept larger bodies.
func (m *Manager) RequireLimit(loginPath string, maxBody int64, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur, err := m.current(r)
		if err != nil {
			// Fail closed: the session could not be checked, which is
			// neither a login nor a reason to send the editor to it.
			m.logger().Error("auth: check session", "err", err)
			http.Error(w, i18n.Key("error.internal").Error(), http.StatusInternalServerError)
			return
		}
		if cur == nil {
			if r.Header.Get("HX-Request") != "" {
				w.Header().Set("HX-Redirect", loginPath)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			http.Redirect(w, r, loginPath, http.StatusSeeOther)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
			tok := r.Header.Get("X-CSRF-Token")
			if tok == "" {
				tok = r.FormValue("csrf")
			}
			if subtle.ConstantTimeCompare([]byte(tok), []byte(cur.Session.CSRF)) != 1 {
				http.Error(w, i18n.Key("auth.csrf").Error(), http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, cur)))
	})
}

// current returns the session's user, nil without a valid session, and an
// error if the store fails to answer.
func (m *Manager) current(r *http.Request) (*Current, error) {
	c, err := r.Cookie(CookieName)
	if err != nil {
		return nil, nil
	}
	s, err := m.Store.GetSession(r.Context(), tokenHash(c.Value))
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get session: %w", err)
	}
	u, err := m.Store.GetUser(r.Context(), s.UserID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get user %d: %w", s.UserID, err)
	}
	return &Current{User: u, Session: s}, nil
}

func (m *Manager) logger() *slog.Logger {
	if m.Logger != nil {
		return m.Logger
	}
	return slog.Default()
}

// Login allows limitMax failed attempts per key and accountLimitMax per
// account and limitWindow. The account limit slows down guessing from many
// addresses. It is far higher, since reaching it locks out the owner too:
// a single address cannot do that.
const (
	limitWindow     = 15 * time.Minute
	limitMax        = 10
	accountLimitMax = 100
)

// accountKey is the key the attempts at an account count under. Unknown
// e-mails are limited as well, so the limit does not reveal which exist, but
// share 4096 keys: made-up addresses cannot fill the limiter's table, which
// would refuse every login.
func accountKey(u *storage.User, email string) string {
	if u != nil {
		return "user:" + strconv.FormatInt(u.ID, 10)
	}
	return "unknown:" + tokenHash(strings.ToLower(email))[:3]
}
