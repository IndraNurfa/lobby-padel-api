// Package identity is accounts and the revocable session model (LLD 05).
package identity

import (
	"context"
	"errors"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/crypto"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/ratelimit"
)

// User statuses.
const (
	StatusPending   = "PENDING_VERIFICATION"
	StatusActive    = "ACTIVE"
	StatusSuspended = "SUSPENDED"
)

// Token lifetimes (LLD 05 section 1).
const (
	accessTTL  = 5 * time.Minute
	refreshTTL = 7 * 24 * time.Hour
	sessionTTL = 30 * 24 * time.Hour
	reuseGrace = 10 * time.Second
)

// Rate limits (LLD 04 section 5). All refuse when Redis is down.
var (
	ruleLoginIP   = ratelimit.Rule{Scope: "login_ip", Limit: 30, Window: 15 * time.Minute, OnDown: ratelimit.FailClosed}
	ruleLoginFail = ratelimit.Rule{Scope: "login_fail", Limit: 5, Window: 15 * time.Minute, OnDown: ratelimit.FailClosed}
	ruleSpike     = ratelimit.Rule{Scope: "login_spike", Limit: 9, Window: time.Hour, OnDown: ratelimit.FailOpen}
	ruleRegister  = ratelimit.Rule{Scope: "register", Limit: 5, Window: time.Hour, OnDown: ratelimit.FailClosed}
	ruleForgot    = ratelimit.Rule{Scope: "forgot_email", Limit: 3, Window: time.Hour, OnDown: ratelimit.FailClosed}
	ruleForgotIP  = ratelimit.Rule{Scope: "forgot_ip", Limit: 10, Window: time.Hour, OnDown: ratelimit.FailClosed}
	ruleResend    = ratelimit.Rule{Scope: "resend", Limit: 3, Window: time.Hour, OnDown: ratelimit.FailClosed}
	ruleVerifyIP  = ratelimit.Rule{Scope: "verify_ip", Limit: 20, Window: 15 * time.Minute, OnDown: ratelimit.FailClosed}
	ruleResetIP   = ratelimit.Rule{Scope: "reset_ip", Limit: 10, Window: 15 * time.Minute, OnDown: ratelimit.FailClosed}
)

// Emails is how identity asks for mail; the notification module provides it.
type Emails interface {
	Request(ctx context.Context, userID uuid.UUID, template, dedupeKey string) error
	RequestSecret(ctx context.Context, userID uuid.UUID, template, token string) error
}

// Config wires a Service.
type Config struct {
	Store   *db.Store
	Redis   redis.Cmdable
	Env     string
	Clock   clock.Clock
	Hasher  *crypto.PasswordHasher
	Limiter *ratelimit.Limiter
	Emails  Emails
	Audit   *audit.Repository
	Events  *audit.SystemEvents
	Phones  *crypto.Cipher

	JWTKeys  map[string][]byte
	JWTKeyID string
	TokenKey []byte // HMAC key of tokens at rest
}

// Service implements the account use cases.
type Service struct {
	c      Config
	repo   repository
	tokens emailTokens
	jwt    jwtSigner
}

// New returns a Service.
func New(c Config) *Service {
	return &Service{c: c, repo: repository{c.Store}, tokens: emailTokens{c.Redis, c.Env},
		jwt: jwtSigner{c.JWTKeys, c.JWTKeyID}}
}

var (
	errUnauthenticated = problem.New(problem.Unauthenticated, "A valid access token is required.")
	errCredentials     = problem.New(problem.InvalidCredentials, "The email or password is incorrect.")
	errSuspended       = problem.New(problem.AccountSuspended, "This account is suspended.")
	errRefresh         = problem.New(problem.Unauthenticated, "Please log in again.")
	errLink            = problem.New(problem.TokenInvalidOrExpired, "This link is no longer valid. Request a new one.")
)

func unavailable(err error) error {
	return problem.Wrap(problem.ServiceUnavailable, "The service is temporarily unavailable. Try again shortly.", err)
}

func field(name, code, message string) error {
	return problem.Validation(problem.FieldError{Field: name, Code: code, Message: message})
}

// limit counts one attempt and reports 429 when over, recording the first
// refusal of each window.
func (s *Service) limit(ctx context.Context, r ratelimit.Rule, subject string) error {
	res, err := s.c.Limiter.Check(ctx, r, subject)
	if err != nil || res.Allowed {
		return err
	}
	if res.FirstBlock {
		_ = s.c.Events.Record(ctx, audit.Warn, audit.RateLimitLockout, map[string]any{"scope": r.Scope})
	}
	p := problem.New(problem.RateLimited, "Too many attempts. Try again later.")
	p.RetryAfter = res.RetryAfter
	return p
}

var phonePattern = regexp.MustCompile(`^\+?[0-9]{8,15}$`)

func normalizeEmail(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	a, err := mail.ParseAddress(s)
	return s, err == nil && a.Address == s && len(s) <= 254
}

func passwordError(name, code string) problem.FieldError {
	message := "This password is too easy to guess."
	switch code {
	case "PASSWORD_TOO_SHORT":
		message = "Use at least " + strconv.Itoa(minPassword) + " characters."
	case "PASSWORD_TOO_LONG":
		message = "Use at most " + strconv.Itoa(maxPassword) + " characters."
	}
	return problem.FieldError{Field: name, Code: code, Message: message}
}

func (s *Service) encryptPhone(user uuid.UUID, phone string) ([]byte, error) {
	if phone == "" {
		return nil, nil
	}
	return s.c.Phones.Encrypt([]byte(phone), user[:])
}

// MaskedPhone returns the phone with all but the country prefix and the last
// three digits hidden.
func (s *Service) MaskedPhone(u User) string {
	if len(u.PhoneEnc) == 0 {
		return ""
	}
	plain, err := s.c.Phones.Decrypt(u.PhoneEnc, u.ID[:])
	if err != nil || len(plain) < 8 {
		return ""
	}
	return string(plain[:3]) + "••••••" + string(plain[len(plain)-3:])
}

// Registration is the input of Register.
type Registration struct{ Email, FullName, Password, Phone string }

func validName(n string) bool { l := utf8.RuneCountInString(n); return l >= 1 && l <= 100 }

// Register creates a pending player and sends the verification link. The
// answer is the same whether or not the address already has an account.
func (s *Service) Register(ctx context.Context, in Registration, ip string) error {
	if err := s.limit(ctx, ruleRegister, ip); err != nil {
		return err
	}
	var bad []problem.FieldError
	email, ok := normalizeEmail(in.Email)
	if !ok {
		bad = append(bad, problem.FieldError{Field: "email", Code: "INVALID", Message: "Enter a valid email."})
	}
	name := strings.TrimSpace(in.FullName)
	if !validName(name) {
		bad = append(bad, problem.FieldError{Field: "full_name", Code: "INVALID", Message: "Enter your name (at most 100 characters)."})
	}
	if code := passwordProblem(in.Password, email); code != "" {
		bad = append(bad, passwordError("password", code))
	}
	if in.Phone != "" && !phonePattern.MatchString(in.Phone) {
		bad = append(bad, problem.FieldError{Field: "phone", Code: "INVALID", Message: "Enter 8 to 15 digits, optionally starting with +."})
	}
	if len(bad) > 0 {
		return problem.Validation(bad...)
	}

	// Hashed before looking the address up, so both paths cost the same.
	hash, err := s.c.Hasher.Hash(ctx, in.Password)
	if err != nil {
		return err
	}
	id := uuid.Must(uuid.NewV7())
	phone, err := s.encryptPhone(id, in.Phone)
	if err != nil {
		return err
	}
	now := s.c.Clock.Now()
	err = s.repo.insertUser(ctx, User{ID: id, Email: email, FullName: name, PhoneEnc: phone, PasswordHash: hash,
		Role: "PLAYER", Status: StatusPending}, now)
	if errors.Is(err, errEmailTaken) {
		existing, found, err := s.repo.userByEmail(ctx, email)
		if err != nil || !found {
			return err
		}
		// At most one notice per account and hour.
		return s.c.Emails.Request(ctx, existing.ID, "already_registered",
			"already_registered:"+existing.ID.String()+":"+strconv.FormatInt(now.Unix()/3600, 10))
	}
	if err != nil {
		return err
	}
	return s.sendLink(ctx, id, purposeVerify, "verify_email")
}

func (s *Service) sendLink(ctx context.Context, user uuid.UUID, purpose, template string) error {
	token, err := s.tokens.issue(ctx, user, purpose)
	if err != nil {
		return unavailable(err)
	}
	if err := s.c.Emails.RequestSecret(ctx, user, template, token); err != nil {
		return unavailable(err)
	}
	return nil
}

// VerifyEmail activates the account behind a link.
func (s *Service) VerifyEmail(ctx context.Context, token, ip string) error {
	if err := s.limit(ctx, ruleVerifyIP, ip); err != nil {
		return err
	}
	user, err := s.tokens.redeem(ctx, token, purposeVerify)
	if errors.Is(err, errTokenGone) {
		return errLink
	}
	if err != nil {
		return unavailable(err)
	}
	return s.repo.activate(ctx, user, s.c.Clock.Now())
}

// ResendVerification sends a new link to a pending user.
func (s *Service) ResendVerification(ctx context.Context, userID uuid.UUID) error {
	u, found, err := s.repo.userByID(ctx, userID)
	if err != nil || !found || u.Status != StatusPending {
		return err
	}
	if err := s.limit(ctx, ruleResend, userID.String()); err != nil {
		return err
	}
	return s.sendLink(ctx, userID, purposeVerify, "verify_email")
}

// Tokens is what a login or refresh returns.
type Tokens struct {
	Access           string
	AccessExpiresAt  time.Time
	Refresh          string
	RefreshExpiresAt time.Time
	User             User
}

// Client describes the caller of a login, for the session list.
type Client struct{ IP, UserAgent string }

func earliest(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// newTokens makes a token pair for a session without saving it.
func (s *Service) newTokens(u User, session uuid.UUID, absolute, now time.Time) (Tokens, error) {
	t := Tokens{Refresh: randomToken(), AccessExpiresAt: earliest(now.Add(accessTTL), absolute),
		RefreshExpiresAt: earliest(now.Add(refreshTTL), absolute), User: u}
	var err error
	t.Access, err = s.jwt.sign(u.ID, session, u.Role, now, t.AccessExpiresAt)
	return t, err
}

func (s *Service) mac(token string) []byte { return crypto.HMAC(s.c.TokenKey, token) }

// Login checks the password and opens a session.
func (s *Service) Login(ctx context.Context, email, password string, client Client) (Tokens, error) {
	if err := s.limit(ctx, ruleLoginIP, client.IP); err != nil {
		return Tokens{}, err
	}
	email, _ = normalizeEmail(email)
	subject := email + "|" + client.IP
	// Counted before the check, so parallel guesses cannot pass the limit;
	// a success resets it.
	if err := s.limit(ctx, ruleLoginFail, subject); err != nil {
		return Tokens{}, err
	}
	u, found, err := s.repo.userByEmail(ctx, email)
	if err != nil {
		return Tokens{}, unavailable(err)
	}
	var ok, rehash bool
	if found {
		if ok, rehash, err = s.c.Hasher.Verify(ctx, password, u.PasswordHash); err != nil {
			return Tokens{}, err
		}
	} else if err := s.c.Hasher.VerifyDummy(ctx, password); err != nil {
		return Tokens{}, err
	}
	if !ok {
		if res, err := s.c.Limiter.Check(ctx, ruleSpike, email); err == nil && res.FirstBlock && found {
			_ = s.c.Events.Record(ctx, audit.Warn, audit.LoginFailuresSpike, map[string]any{"user_id": u.ID})
		}
		return Tokens{}, errCredentials
	}
	s.c.Limiter.Reset(ctx, ruleLoginFail, subject)
	if u.Status == StatusSuspended {
		return Tokens{}, errSuspended
	}

	now := s.c.Clock.Now()
	sessionID := uuid.Must(uuid.NewV7())
	absolute := now.Add(sessionTTL)
	t, err := s.newTokens(u, sessionID, absolute, now)
	if err != nil {
		return Tokens{}, err
	}
	var newHash string
	if rehash {
		if newHash, err = s.c.Hasher.Hash(ctx, password); err != nil {
			return Tokens{}, err
		}
	}
	agent := client.UserAgent
	if len(agent) > 300 {
		agent = strings.ToValidUTF8(agent[:300], "")
	}
	err = s.c.Store.WithTx(ctx, func(ctx context.Context) error {
		// Read the account again under the row lock: a suspension or password
		// reset that committed meanwhile has already revoked the sessions it
		// could see.
		if err := s.repo.lockUser(ctx, u.ID); err != nil {
			return err
		}
		current, found, err := s.repo.userByID(ctx, u.ID)
		if err != nil || !found || current.Status == StatusSuspended {
			return errors.Join(err, errSuspended)
		}
		if current.PasswordHash != u.PasswordHash {
			return errCredentials
		}
		if err := s.repo.insertSession(ctx, Session{ID: sessionID, UserID: u.ID, AccessTokenHMAC: s.mac(t.Access),
			AccessExpiresAt: t.AccessExpiresAt, AbsoluteExpiresAt: absolute, UserAgent: agent, IP: client.IP, CreatedAt: now}); err != nil {
			return err
		}
		if err := s.repo.insertRefresh(ctx, uuid.Must(uuid.NewV7()), sessionID, s.mac(t.Refresh), now, t.RefreshExpiresAt); err != nil {
			return err
		}
		if newHash != "" {
			if err := s.repo.setPassword(ctx, u.ID, newHash, now); err != nil {
				return err
			}
		}
		return s.repo.touchLogin(ctx, u.ID, now)
	})
	return t, err
}

// Refresh rotates a session's tokens. A used token presented again after the
// grace window revokes the session.
func (s *Service) Refresh(ctx context.Context, token string) (Tokens, error) {
	var out Tokens
	var refused error // returned after the transaction commits
	err := s.c.Store.WithTx(ctx, func(ctx context.Context) error {
		now := s.c.Clock.Now()
		old, found, err := s.repo.refreshByMAC(ctx, s.mac(token))
		if err != nil || !found {
			refused = errRefresh
			return err
		}
		session, found, err := s.repo.sessionByID(ctx, old.SessionID, true)
		if err != nil || !found {
			refused = errRefresh
			return err
		}
		if old.UsedAt != nil {
			if now.Sub(*old.UsedAt) < reuseGrace {
				refused = problem.New(problem.RefreshInProgress, "This session is being refreshed. Retry shortly.")
				return nil
			}
			refused = errRefresh
			revoked, err := s.repo.revokeSession(ctx, session.UserID, session.ID, "REUSE_DETECTED", now)
			if err != nil || !revoked {
				return err
			}
			return s.c.Events.Record(ctx, audit.Error, audit.RefreshReuseDetected,
				map[string]any{"user_id": session.UserID, "session_id": session.ID})
		}
		if session.RevokedAt != nil || session.Status == StatusSuspended ||
			!now.Before(old.ExpiresAt) || !now.Before(session.AbsoluteExpiresAt) {
			refused = errRefresh
			return nil
		}
		u, _, err := s.repo.userByID(ctx, session.UserID)
		if err != nil {
			return err
		}
		out, err = s.rotate(ctx, u, session.Session, now)
		return err
	})
	if err == nil {
		err = refused
	}
	if err != nil {
		return Tokens{}, err
	}
	return out, nil
}

// rotate replaces the session's access and refresh tokens. Call it in a
// transaction that holds the session.
func (s *Service) rotate(ctx context.Context, u User, session Session, now time.Time) (Tokens, error) {
	t, err := s.newTokens(u, session.ID, session.AbsoluteExpiresAt, now)
	if err != nil {
		return Tokens{}, err
	}
	next := uuid.Must(uuid.NewV7())
	if err := s.repo.insertRefresh(ctx, next, session.ID, s.mac(t.Refresh), now, t.RefreshExpiresAt); err != nil {
		return Tokens{}, err
	}
	if err := s.repo.useRefresh(ctx, session.ID, next, now); err != nil {
		return Tokens{}, err
	}
	return t, s.repo.setAccess(ctx, session.ID, s.mac(t.Access), t.AccessExpiresAt, now)
}

// Authenticate is the per-request check (LLD 05 section 2). It fails closed.
func (s *Service) Authenticate(ctx context.Context, token string) (auth.Identity, error) {
	now := s.c.Clock.Now()
	userID, sessionID, err := s.jwt.parse(token, now)
	if err != nil {
		return auth.Identity{}, errUnauthenticated
	}
	session, found, err := s.repo.sessionByID(ctx, sessionID, false)
	if err != nil {
		return auth.Identity{}, unavailable(err)
	}
	if !found || session.UserID != userID || session.RevokedAt != nil || !now.Before(session.AbsoluteExpiresAt) ||
		!crypto.EqualMAC(session.AccessTokenHMAC, s.mac(token)) {
		return auth.Identity{}, errUnauthenticated
	}
	if session.Status == StatusSuspended {
		return auth.Identity{}, errSuspended
	}
	if now.Sub(session.LastUsedAt) >= time.Minute {
		_ = s.repo.touchSession(ctx, session.ID, now) // only informs the session list
	}
	id := auth.Identity{UserID: userID, SessionID: sessionID, Role: session.Role, Status: session.Status}
	if session.VenueID != nil {
		id.VenueID = *session.VenueID
	}
	return id, nil
}

// Logout revokes the current session.
func (s *Service) Logout(ctx context.Context, id auth.Identity) error {
	_, err := s.repo.revokeSession(ctx, id.UserID, id.SessionID, "LOGOUT", s.c.Clock.Now())
	return err
}

// LogoutAll revokes every session of the user.
func (s *Service) LogoutAll(ctx context.Context, id auth.Identity) error {
	_, err := s.repo.revokeSessions(ctx, id.UserID, uuid.Nil, "LOGOUT_ALL", s.c.Clock.Now())
	return err
}

// Sessions lists the user's live sessions.
func (s *Service) Sessions(ctx context.Context, userID uuid.UUID) ([]Session, error) {
	return s.repo.liveSessions(ctx, userID, s.c.Clock.Now())
}

// RevokeSession revokes one of the user's own sessions.
func (s *Service) RevokeSession(ctx context.Context, userID, sessionID uuid.UUID) error {
	ok, err := s.repo.revokeSession(ctx, userID, sessionID, "USER_REVOKED", s.c.Clock.Now())
	if err == nil && !ok {
		return problem.New(problem.NotFound, "No such session.")
	}
	return err
}

// ForgotPassword sends a reset link when the address has a usable account.
func (s *Service) ForgotPassword(ctx context.Context, email, ip string) error {
	email, ok := normalizeEmail(email)
	if err := s.limit(ctx, ruleForgotIP, ip); err != nil {
		return err
	}
	if err := s.limit(ctx, ruleForgot, email); err != nil {
		return err
	}
	if !ok {
		return field("email", "INVALID", "Enter a valid email.")
	}
	u, found, err := s.repo.userByEmail(ctx, email)
	if err != nil || !found || u.Status == StatusSuspended {
		return err
	}
	return s.sendLink(ctx, u.ID, purposeReset, "reset_password")
}

// ResetPassword sets a new password from a link and ends every session.
func (s *Service) ResetPassword(ctx context.Context, token, password, ip string) error {
	if err := s.limit(ctx, ruleResetIP, ip); err != nil {
		return err
	}
	// Checked before the token is used, so a weak password does not burn it.
	userID, err := s.tokens.peek(ctx, token, purposeReset)
	if errors.Is(err, errTokenGone) {
		return errLink
	}
	if err != nil {
		return unavailable(err)
	}
	u, found, err := s.repo.userByID(ctx, userID)
	if err != nil {
		return err
	}
	if !found || u.Status == StatusSuspended {
		return errLink
	}
	if code := passwordProblem(password, u.Email); code != "" {
		return problem.Validation(passwordError("new_password", code))
	}
	hash, err := s.c.Hasher.Hash(ctx, password)
	if err != nil {
		return err
	}
	if _, err := s.tokens.redeem(ctx, token, purposeReset); errors.Is(err, errTokenGone) {
		return errLink
	} else if err != nil {
		return unavailable(err)
	}
	now := s.c.Clock.Now()
	return s.c.Store.WithTx(ctx, func(ctx context.Context) error {
		if err := s.repo.setPassword(ctx, u.ID, hash, now); err != nil {
			return err
		}
		if _, err := s.repo.revokeSessions(ctx, u.ID, uuid.Nil, "PASSWORD_RESET", now); err != nil {
			return err
		}
		return s.c.Events.Record(ctx, audit.Info, audit.PasswordResetCompleted, map[string]any{"user_id": u.ID})
	})
}

// ChangePassword sets a new password and ends every session, the current one
// included (D-052).
func (s *Service) ChangePassword(ctx context.Context, id auth.Identity, current, next string) error {
	// A stolen access token must not allow unlimited guessing.
	if err := s.limit(ctx, ruleLoginFail, "change|"+id.UserID.String()); err != nil {
		return err
	}
	u, found, err := s.repo.userByID(ctx, id.UserID)
	if err != nil || !found {
		return errors.Join(errUnauthenticated, err)
	}
	ok, _, err := s.c.Hasher.Verify(ctx, current, u.PasswordHash)
	if err != nil {
		return err
	}
	if !ok {
		return field("current_password", "INCORRECT", "The current password is incorrect.")
	}
	s.c.Limiter.Reset(ctx, ruleLoginFail, "change|"+id.UserID.String())
	if code := passwordProblem(next, u.Email); code != "" {
		return problem.Validation(passwordError("new_password", code))
	}
	hash, err := s.c.Hasher.Hash(ctx, next)
	if err != nil {
		return err
	}
	err = s.c.Store.WithTx(ctx, func(ctx context.Context) error {
		// The password verified above must still be the account's: a reset
		// may have committed meanwhile.
		if err := s.repo.lockUser(ctx, u.ID); err != nil {
			return err
		}
		locked, found, err := s.repo.userByID(ctx, u.ID)
		if err != nil || !found {
			return errors.Join(errUnauthenticated, err)
		}
		if locked.PasswordHash != u.PasswordHash {
			return field("current_password", "INCORRECT", "The current password is incorrect.")
		}
		now := s.c.Clock.Now()
		if err := s.repo.setPassword(ctx, u.ID, hash, now); err != nil {
			return err
		}
		_, err = s.repo.revokeSessions(ctx, u.ID, uuid.Nil, "PASSWORD_CHANGE", now)
		return err
	})
	if err != nil {
		return err
	}
	s.tokens.revoke(ctx, u.ID, purposeReset)
	return nil
}

// Profile returns the user's account.
func (s *Service) Profile(ctx context.Context, userID uuid.UUID) (User, error) {
	u, found, err := s.repo.userByID(ctx, userID)
	if err == nil && !found {
		err = problem.New(problem.NotFound, "No such user.")
	}
	return u, err
}

// UpdateProfile changes the name or phone. A nil value is left alone and an
// empty phone removes it.
func (s *Service) UpdateProfile(ctx context.Context, userID uuid.UUID, name, phone *string) (User, error) {
	u, err := s.Profile(ctx, userID)
	if err != nil {
		return u, err
	}
	if name != nil {
		if u.FullName = strings.TrimSpace(*name); !validName(u.FullName) {
			return u, field("full_name", "INVALID", "Enter your name (at most 100 characters).")
		}
	}
	if phone != nil {
		if *phone != "" && !phonePattern.MatchString(*phone) {
			return u, field("phone", "INVALID", "Enter 8 to 15 digits, optionally starting with +.")
		}
		if u.PhoneEnc, err = s.encryptPhone(u.ID, *phone); err != nil {
			return u, err
		}
	}
	return u, s.repo.updateProfile(ctx, u, s.c.Clock.Now())
}
