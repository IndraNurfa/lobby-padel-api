// Package notification renders and sends email. No admin-facing mail, no
// tracking, and no payment details beyond amounts and booking facts.
package notification

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Message is one rendered email.
type Message struct {
	To, Subject, HTML, Text string
}

// Mailer delivers a message.
type Mailer interface {
	Send(ctx context.Context, m Message) error
}

var (
	// ErrPermanent marks a failure that retrying cannot fix.
	ErrPermanent = errors.New("permanent email failure")
	// ErrNotAllowed is a recipient outside the development allow-list.
	ErrNotAllowed = errors.New("recipient is not in EMAIL_DEV_ALLOWLIST")
)

type guard struct {
	next    Mailer
	allowed map[string]bool
}

// Guard stops test data from emailing strangers: outside production only the
// listed addresses receive mail, and an empty list means none (D-043).
func Guard(next Mailer, production bool, allow []string) Mailer {
	if production {
		return next
	}
	g := guard{next, map[string]bool{}}
	for _, a := range allow {
		g.allowed[strings.ToLower(a)] = true
	}
	return g
}

func (g guard) Send(ctx context.Context, m Message) error {
	if !g.allowed[strings.ToLower(m.To)] {
		return fmt.Errorf("%w: %w", ErrPermanent, ErrNotAllowed)
	}
	return g.next.Send(ctx, m)
}
