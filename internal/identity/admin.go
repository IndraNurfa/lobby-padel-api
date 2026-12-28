package identity

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/auth"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// Suspend blocks an account and ends its sessions at once.
func (s *Service) Suspend(ctx context.Context, adminID, venueID, userID uuid.UUID, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > 500 {
		return field("reason", "INVALID", "Give a reason of at most 500 characters.")
	}
	if adminID == userID {
		return problem.New(problem.Forbidden, "You cannot suspend your own account.")
	}
	return s.c.Store.WithTx(ctx, func(ctx context.Context) error {
		now := s.c.Clock.Now()
		ok, err := s.repo.suspend(ctx, userID, reason, now)
		if err != nil {
			return err
		}
		if !ok {
			return notFoundUnless(ok)
		}
		if _, err := s.repo.revokeSessions(ctx, userID, uuid.Nil, "SUSPENDED", now); err != nil {
			return err
		}
		return s.c.Audit.Record(ctx, audit.Entry{VenueID: venueID, ActorID: adminID, Action: "user.suspend",
			TargetType: "user", TargetID: userID, Details: map[string]any{"reason": reason}})
	})
}

// Reactivate lifts a suspension.
func (s *Service) Reactivate(ctx context.Context, adminID, venueID, userID uuid.UUID) error {
	return s.c.Store.WithTx(ctx, func(ctx context.Context) error {
		ok, err := s.repo.reactivate(ctx, userID, s.c.Clock.Now())
		if err != nil {
			return err
		}
		if !ok {
			return notFoundUnless(ok)
		}
		return s.c.Audit.Record(ctx, audit.Entry{VenueID: venueID, ActorID: adminID, Action: "user.reactivate",
			TargetType: "user", TargetID: userID})
	})
}

func notFoundUnless(ok bool) error {
	if ok {
		return nil
	}
	return problem.New(problem.NotFound, "No user in that state.")
}

// AccountFilter narrows the account list. Q matches part of a name or email.
type AccountFilter struct{ Status, Role, Q string }

func (f AccountFilter) query() (accountQuery, []problem.FieldError) {
	q := accountQuery{status: f.Status, role: f.Role, q: strings.TrimSpace(f.Q)}
	var bad []problem.FieldError
	oneOf := func(name, v string, allowed ...string) {
		if v != "" && !slices.Contains(allowed, v) {
			bad = append(bad, problem.FieldError{Field: name, Code: "INVALID", Message: "Use " + strings.Join(allowed, ", ") + "."})
		}
	}
	oneOf("status", q.status, StatusPending, StatusActive, StatusSuspended)
	oneOf("role", q.role, auth.RolePlayer, auth.RoleAdmin)
	if utf8.RuneCountInString(q.q) > 254 || !utf8.ValidString(q.q) || strings.ContainsFunc(q.q, unicode.IsControl) {
		bad = append(bad, problem.FieldError{Field: "q", Code: "INVALID", Message: "Use at most 254 printable characters."})
	}
	return q, bad
}

// AdminList returns the accounts the caller's venue manages, newest first:
// every player and the venue's own admins.
func (s *Service) AdminList(ctx context.Context, f AccountFilter, page httpx.Page) ([]Account, int, error) {
	q, bad := f.query()
	if bad != nil {
		return nil, 0, problem.Validation(bad...)
	}
	q.venueID = auth.FromContext(ctx).VenueID
	return s.repo.accounts(ctx, q, page.Size, page.Offset())
}

// AdminAccount returns one account the caller's venue manages.
func (s *Service) AdminAccount(ctx context.Context, userID uuid.UUID) (Account, error) {
	a, found, err := s.repo.account(ctx, auth.FromContext(ctx).VenueID, userID)
	if err == nil && !found {
		err = problem.New(problem.NotFound, "No such user.")
	}
	return a, err
}

// AdminSuspend is Suspend for an account the caller's venue manages.
func (s *Service) AdminSuspend(ctx context.Context, userID uuid.UUID, reason string) (Account, error) {
	if _, err := s.AdminAccount(ctx, userID); err != nil {
		return Account{}, err
	}
	id := auth.FromContext(ctx)
	if err := s.Suspend(ctx, id.UserID, id.VenueID, userID, reason); err != nil {
		return Account{}, err
	}
	return s.AdminAccount(ctx, userID)
}

// AdminReactivate is Reactivate for an account the caller's venue manages.
func (s *Service) AdminReactivate(ctx context.Context, userID uuid.UUID) (Account, error) {
	if _, err := s.AdminAccount(ctx, userID); err != nil {
		return Account{}, err
	}
	id := auth.FromContext(ctx)
	if err := s.Reactivate(ctx, id.UserID, id.VenueID, userID); err != nil {
		return Account{}, err
	}
	return s.AdminAccount(ctx, userID)
}

// AdminRevokeSessions ends every session of an account. The account can log in
// again.
func (s *Service) AdminRevokeSessions(ctx context.Context, userID uuid.UUID) error {
	if _, err := s.AdminAccount(ctx, userID); err != nil {
		return err
	}
	id := auth.FromContext(ctx)
	return s.c.Store.WithTx(ctx, func(ctx context.Context) error {
		n, err := s.repo.revokeSessions(ctx, userID, uuid.Nil, "ADMIN", s.c.Clock.Now())
		if err != nil {
			return err
		}
		return s.c.Audit.Record(ctx, audit.Entry{VenueID: id.VenueID, ActorID: id.UserID, Action: "user.revoke_sessions",
			TargetType: "user", TargetID: userID, Details: map[string]any{"sessions": n}})
	})
}

// phone returns the whole number, for the one screen that may show it.
func (s *Service) phone(u User) (string, error) {
	if len(u.PhoneEnc) == 0 {
		return "", nil
	}
	plain, err := s.c.Phones.Decrypt(u.PhoneEnc, u.ID[:])
	if err != nil {
		return "", fmt.Errorf("identity: decrypt phone: %w", err)
	}
	return string(plain), nil
}

// ErrEmailTaken is returned when the address already has an account.
var ErrEmailTaken = errors.New("an account with this email already exists")

// CreateAdmin adds a verified administrator from the command line.
func (s *Service) CreateAdmin(ctx context.Context, venueID uuid.UUID, email, name, password string) (uuid.UUID, error) {
	return s.createVerified(ctx, &venueID, "ADMIN", email, name, password)
}

// CreatePlayer adds a verified player, for development data.
func (s *Service) CreatePlayer(ctx context.Context, email, name, password string) (uuid.UUID, error) {
	return s.createVerified(ctx, nil, "PLAYER", email, name, password)
}

func (s *Service) createVerified(ctx context.Context, venueID *uuid.UUID, role, email, name, password string) (uuid.UUID, error) {
	email, ok := normalizeEmail(email)
	if !ok {
		return uuid.Nil, errors.New("the email address is not valid")
	}
	name = strings.TrimSpace(name)
	if !validName(name) {
		return uuid.Nil, errors.New("the name must have 1 to 100 characters")
	}
	if code := passwordProblem(password, email); code != "" {
		return uuid.Nil, errors.New("the password was refused: " + code)
	}
	hash, err := s.c.Hasher.Hash(ctx, password)
	if err != nil {
		return uuid.Nil, err
	}
	id := uuid.Must(uuid.NewV7())
	err = s.c.Store.WithTx(ctx, func(ctx context.Context) error {
		if err := s.repo.insertUser(ctx, User{ID: id, VenueID: venueID, Email: email, FullName: name,
			PasswordHash: hash, Role: role, Status: StatusActive}, s.c.Clock.Now()); err != nil {
			return err
		}
		if venueID == nil {
			return nil
		}
		return s.c.Audit.Record(ctx, audit.Entry{VenueID: *venueID, ActorLabel: "CLI", Action: "user.create_admin",
			TargetType: "user", TargetID: id})
	})
	if errors.Is(err, errEmailTaken) {
		return uuid.Nil, ErrEmailTaken
	}
	return id, err
}

// Recipient is who receives an account's email.
func (s *Service) Recipient(ctx context.Context, userID uuid.UUID) (email, name string, err error) {
	u, err := s.Profile(ctx, userID)
	return u.Email, u.FullName, err
}

// LockUser serialises work done for one user inside the caller's transaction.
func (s *Service) LockUser(ctx context.Context, userID uuid.UUID) error {
	return s.repo.lockUser(ctx, userID)
}
