package notification

import (
	"context"
	"errors"
	"testing"
)

type sent struct{ to []string }

func (s *sent) Send(_ context.Context, m Message) error {
	s.to = append(s.to, m.To)
	return nil
}

func TestGuardOnlySendsToListedAddressesOutsideProduction(t *testing.T) {
	for _, c := range []struct {
		production bool
		list       []string
		to         string
		delivered  bool
	}{
		{false, []string{"me@example.test"}, "me@example.test", true},
		{false, []string{"me@example.test"}, "ME@Example.test", true},
		{false, []string{"me@example.test"}, "other@example.test", false},
		{false, nil, "me@example.test", false},
		{true, nil, "anyone@example.test", true},
	} {
		inner := &sent{}
		err := Guard(inner, c.production, c.list).Send(context.Background(), Message{To: c.to})
		if (len(inner.to) == 1) != c.delivered {
			t.Errorf("%+v: delivered = %v", c, !c.delivered)
		}
		if !c.delivered && (!errors.Is(err, ErrPermanent) || !errors.Is(err, ErrNotAllowed)) {
			t.Errorf("%+v: err = %v", c, err)
		}
	}
}
