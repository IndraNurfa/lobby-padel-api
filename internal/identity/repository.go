package identity

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/db"
)

// User is an account.
type User struct {
	ID           uuid.UUID
	VenueID      *uuid.UUID
	Email        string
	FullName     string
	PhoneEnc     []byte
	PasswordHash string
	Role         string
	Status       string
}

// Session is one login.
type Session struct {
	ID                uuid.UUID
	UserID            uuid.UUID
	AccessTokenHMAC   []byte
	AccessExpiresAt   time.Time
	AbsoluteExpiresAt time.Time
	UserAgent         string
	IP                string
	CreatedAt         time.Time
	LastUsedAt        time.Time
	RevokedAt         *time.Time
}

type refreshToken struct {
	ID        uuid.UUID
	SessionID uuid.UUID
	ExpiresAt time.Time
	UsedAt    *time.Time
}

var errEmailTaken = errors.New("identity: email is taken")

type repository struct{ store *db.Store }

const userColumns = `id, venue_id, email, full_name, phone_enc, password_hash, role, status`

func (r repository) findUser(ctx context.Context, where string, arg any) (User, bool, error) {
	var rows []User
	// where is one of the two constants below, never input.
	err := r.store.Conn(ctx).Raw(`SELECT `+userColumns+` FROM users WHERE `+where+` = ?`, arg).Scan(&rows).Error
	if err != nil || len(rows) == 0 {
		return User{}, false, err
	}
	return rows[0], true, nil
}

func (r repository) userByEmail(ctx context.Context, email string) (User, bool, error) {
	return r.findUser(ctx, "email", email)
}

func (r repository) userByID(ctx context.Context, id uuid.UUID) (User, bool, error) {
	return r.findUser(ctx, "id", id)
}

func (r repository) insertUser(ctx context.Context, u User, now time.Time) error {
	verified := any(nil)
	if u.Status == StatusActive {
		verified = now
	}
	err := r.store.Conn(ctx).Exec(`INSERT INTO users
		(id, venue_id, email, full_name, phone_enc, password_hash, role, status, email_verified_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.ID, u.VenueID, u.Email, u.FullName, u.PhoneEnc, u.PasswordHash, u.Role, u.Status, verified, now, now).Error
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return errEmailTaken
	}
	return err
}

func (r repository) exec(ctx context.Context, what, q string, args ...any) (int64, error) {
	res := r.store.Conn(ctx).Exec(q, args...)
	if res.Error != nil {
		return 0, fmt.Errorf("identity: %s: %w", what, res.Error)
	}
	return res.RowsAffected, nil
}

func (r repository) activate(ctx context.Context, id uuid.UUID, now time.Time) error {
	_, err := r.exec(ctx, "activate", `UPDATE users SET status = 'ACTIVE', email_verified_at = ?, updated_at = ?
		WHERE id = ? AND status = 'PENDING_VERIFICATION'`, now, now, id)
	return err
}

func (r repository) setPassword(ctx context.Context, id uuid.UUID, hash string, now time.Time) error {
	_, err := r.exec(ctx, "set password", `UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`, hash, now, id)
	return err
}

func (r repository) touchLogin(ctx context.Context, id uuid.UUID, now time.Time) error {
	_, err := r.exec(ctx, "last login", `UPDATE users SET last_login_at = ? WHERE id = ?`, now, id)
	return err
}

func (r repository) updateProfile(ctx context.Context, u User, now time.Time) error {
	_, err := r.exec(ctx, "profile", `UPDATE users SET full_name = ?, phone_enc = ?, updated_at = ? WHERE id = ?`,
		u.FullName, u.PhoneEnc, now, u.ID)
	return err
}

// setStatus suspends (with a reason) or reactivates. A reactivated account
// that never verified its email goes back to pending.
func (r repository) suspend(ctx context.Context, id uuid.UUID, reason string, now time.Time) (bool, error) {
	n, err := r.exec(ctx, "suspend", `UPDATE users SET status = 'SUSPENDED', suspended_reason = ?, suspended_at = ?,
		updated_at = ? WHERE id = ? AND status <> 'SUSPENDED'`, reason, now, now, id)
	return n == 1, err
}

func (r repository) reactivate(ctx context.Context, id uuid.UUID, now time.Time) (bool, error) {
	n, err := r.exec(ctx, "reactivate", `UPDATE users SET
		status = CASE WHEN email_verified_at IS NULL THEN 'PENDING_VERIFICATION' ELSE 'ACTIVE' END,
		suspended_reason = NULL, suspended_at = NULL, updated_at = ? WHERE id = ? AND status = 'SUSPENDED'`, now, id)
	return n == 1, err
}

func (r repository) insertSession(ctx context.Context, s Session) error {
	_, err := r.exec(ctx, "insert session", `INSERT INTO sessions
		(id, user_id, access_token_hmac, access_expires_at, absolute_expires_at, user_agent, ip, created_at, last_used_at)
		VALUES (?, ?, ?, ?, ?, NULLIF(?, ''), NULLIF(?, '')::inet, ?, ?)`,
		s.ID, s.UserID, s.AccessTokenHMAC, s.AccessExpiresAt, s.AbsoluteExpiresAt, s.UserAgent, s.IP, s.CreatedAt, s.CreatedAt)
	return err
}

type sessionUser struct {
	Session
	Role    string
	Status  string
	VenueID *uuid.UUID
}

const sessionColumns = `s.id, s.user_id, s.access_token_hmac, s.access_expires_at, s.absolute_expires_at,
	s.created_at, s.last_used_at, s.revoked_at, u.role, u.status, u.venue_id`

// sessionByID reads the session with its user. With lock it holds the session
// row until the transaction ends.
func (r repository) sessionByID(ctx context.Context, id uuid.UUID, lock bool) (sessionUser, bool, error) {
	q := `SELECT ` + sessionColumns + ` FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.id = ?`
	if lock {
		q += ` FOR UPDATE OF s`
	}
	var rows []sessionUser
	if err := r.store.Conn(ctx).Raw(q, id).Scan(&rows).Error; err != nil || len(rows) == 0 {
		return sessionUser{}, false, err
	}
	return rows[0], true, nil
}

func (r repository) touchSession(ctx context.Context, id uuid.UUID, now time.Time) error {
	_, err := r.exec(ctx, "touch session", `UPDATE sessions SET last_used_at = ? WHERE id = ?`, now, id)
	return err
}

func (r repository) setAccess(ctx context.Context, id uuid.UUID, mac []byte, expires, now time.Time) error {
	_, err := r.exec(ctx, "set access token", `UPDATE sessions SET access_token_hmac = ?, access_expires_at = ?,
		last_used_at = ? WHERE id = ?`, mac, expires, now, id)
	return err
}

// revokeSessions revokes the user's live sessions, except keep (zero for none).
func (r repository) revokeSessions(ctx context.Context, userID, keep uuid.UUID, reason string, now time.Time) (int64, error) {
	return r.exec(ctx, "revoke sessions", `UPDATE sessions SET revoked_at = ?, revoked_reason = ?
		WHERE user_id = ? AND id <> ? AND revoked_at IS NULL`, now, reason, userID, keep)
}

// revokeSession revokes one live session of the user.
func (r repository) revokeSession(ctx context.Context, userID, id uuid.UUID, reason string, now time.Time) (bool, error) {
	n, err := r.exec(ctx, "revoke session", `UPDATE sessions SET revoked_at = ?, revoked_reason = ?
		WHERE user_id = ? AND id = ? AND revoked_at IS NULL`, now, reason, userID, id)
	return n == 1, err
}

func (r repository) liveSessions(ctx context.Context, userID uuid.UUID, now time.Time) ([]Session, error) {
	var rows []Session
	err := r.store.Conn(ctx).Raw(`SELECT id, coalesce(user_agent, '') AS user_agent, created_at, last_used_at
		FROM sessions WHERE user_id = ? AND revoked_at IS NULL AND absolute_expires_at > ?
		ORDER BY last_used_at DESC, id LIMIT 100`, userID, now).Scan(&rows).Error
	return rows, err
}

func (r repository) insertRefresh(ctx context.Context, id, session uuid.UUID, mac []byte, issued, expires time.Time) error {
	_, err := r.exec(ctx, "insert refresh token", `INSERT INTO refresh_tokens (id, session_id, token_hmac, issued_at, expires_at)
		VALUES (?, ?, ?, ?, ?)`, id, session, mac, issued, expires)
	return err
}

// refreshByMAC locks the token row, so two refreshes of it run one at a time.
func (r repository) refreshByMAC(ctx context.Context, mac []byte) (refreshToken, bool, error) {
	var rows []refreshToken
	err := r.store.Conn(ctx).Raw(`SELECT id, session_id, expires_at, used_at FROM refresh_tokens
		WHERE token_hmac = ? FOR UPDATE`, mac).Scan(&rows).Error
	if err != nil || len(rows) == 0 {
		return refreshToken{}, false, err
	}
	return rows[0], true, nil
}

// useRefresh marks tokens of a session used, pointing at their replacement.
func (r repository) useRefresh(ctx context.Context, session, replacement uuid.UUID, now time.Time) error {
	_, err := r.exec(ctx, "use refresh token", `UPDATE refresh_tokens SET used_at = ?, replaced_by = ?
		WHERE session_id = ? AND used_at IS NULL AND id <> ?`, now, replacement, session, replacement)
	return err
}

// lockUser holds the user row until the transaction ends. NO KEY UPDATE lets
// rows that reference the user still be inserted meanwhile.
func (r repository) lockUser(ctx context.Context, id uuid.UUID) error {
	return r.store.Conn(ctx).Exec(`SELECT 1 FROM users WHERE id = ? FOR NO KEY UPDATE`, id).Error
}

// Account is a user as the admin screens see it.
type Account struct {
	User
	SuspendedReason *string
	SuspendedAt     *time.Time
	EmailVerifiedAt *time.Time
	LastLoginAt     *time.Time
	CreatedAt       time.Time
}

type accountQuery struct {
	venueID         uuid.UUID
	status, role, q string
}

const accountColumns = userColumns + `, suspended_reason, suspended_at, email_verified_at, last_login_at, created_at`

// inVenue keeps the admins of other venues out; players belong to no venue.
const inVenue = `(venue_id IS NULL OR venue_id = ?)`

func (r repository) accounts(ctx context.Context, f accountQuery, limit, offset int) ([]Account, int, error) {
	where, args := inVenue, []any{f.venueID}
	if f.status != "" {
		where, args = where+" AND status = ?", append(args, f.status)
	}
	if f.role != "" {
		where, args = where+" AND role = ?", append(args, f.role)
	}
	if f.q != "" {
		// position, not LIKE, so that % and _ in the input mean themselves.
		where += " AND (position(lower(?) in lower(full_name)) > 0 OR position(lower(?) in lower(email::text)) > 0)"
		args = append(args, f.q, f.q)
	}
	var total int
	if err := r.store.Conn(ctx).Raw("SELECT count(*) FROM users WHERE "+where, args...).Scan(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("identity: count accounts: %w", err)
	}
	var rows []Account
	err := r.store.Conn(ctx).Raw("SELECT "+accountColumns+" FROM users WHERE "+where+
		" ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?", append(args, limit, offset)...).Scan(&rows).Error
	if err != nil {
		return nil, 0, fmt.Errorf("identity: list accounts: %w", err)
	}
	return rows, total, nil
}

func (r repository) account(ctx context.Context, venueID, id uuid.UUID) (Account, bool, error) {
	var rows []Account
	err := r.store.Conn(ctx).Raw("SELECT "+accountColumns+" FROM users WHERE "+inVenue+" AND id = ?", venueID, id).
		Scan(&rows).Error
	if err != nil {
		return Account{}, false, fmt.Errorf("identity: find account: %w", err)
	}
	if len(rows) == 0 {
		return Account{}, false, nil
	}
	return rows[0], true, nil
}

func (r repository) usersByID(ctx context.Context, ids []uuid.UUID) ([]User, error) {
	var users []User
	err := r.store.Conn(ctx).Raw("SELECT id, email, full_name, phone_enc FROM users WHERE id IN ?", ids).Scan(&users).Error
	return users, err
}

func (r repository) matching(ctx context.Context, q string) ([]uuid.UUID, error) {
	var rows []struct{ ID uuid.UUID }
	err := r.store.Conn(ctx).Raw(`SELECT id FROM users
		WHERE position(lower(?) in lower(full_name)) > 0 OR position(lower(?) in lower(email::text)) > 0`, q, q).Scan(&rows).Error
	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	return ids, err
}
