package identity

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/contact"
)

// Contacts returns how to reach each of the users, for the admin views of
// other modules. The phone is masked.
func (s *Service) Contacts(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]contact.Contact, error) {
	out := map[uuid.UUID]contact.Contact{}
	if len(ids) == 0 {
		return out, nil
	}
	users, err := s.repo.usersByID(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("identity: contacts: %w", err)
	}
	for _, u := range users {
		out[u.ID] = contact.Contact{Name: u.FullName, Email: u.Email, Phone: s.MaskedPhone(u)}
	}
	return out, nil
}

// Matching returns the users whose name or email contains q, whatever the case.
func (s *Service) Matching(ctx context.Context, q string) ([]uuid.UUID, error) {
	ids, err := s.repo.matching(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("identity: matching: %w", err)
	}
	return ids, nil
}
