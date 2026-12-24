package identity

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/audit"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// Suspend blocks an account and ends its sessions at once. The admin
// endpoints that call it arrive with the admin features.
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
		if err != nil || !ok {
			return errors.Join(err, notFoundUnless(ok))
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
		if err != nil || !ok {
			return errors.Join(err, notFoundUnless(ok))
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
