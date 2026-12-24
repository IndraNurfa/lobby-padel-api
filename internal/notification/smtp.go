package notification

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/wneessen/go-mail"
)

// SMTPOptions configures the Google SMTP mailer. From is the sender address;
// the display name is the venue's.
type SMTPOptions struct {
	Host               string
	Port               int
	Username, Password string
	From               string
}

// SMTP sends mail over STARTTLS.
type SMTP struct {
	o              SMTPOptions
	allowPlaintext bool // set by tests only
}

// NewSMTP returns an SMTP mailer.
func NewSMTP(o SMTPOptions) *SMTP { return &SMTP{o: o} }

// Send delivers one message. Errors carry a category only: server replies can
// echo the recipient, which must not reach logs or the database.
func (s *SMTP) Send(ctx context.Context, m Message) error {
	msg := mail.NewMsg()
	if err := msg.FromFormat(venueName, s.o.From); err != nil {
		return errors.New("notification: SMTP_FROM is not a valid address")
	}
	if err := msg.To(m.To); err != nil {
		return fmt.Errorf("%w: invalid recipient address", ErrPermanent)
	}
	msg.Subject(m.Subject)
	msg.SetBodyString(mail.TypeTextPlain, m.Text)
	msg.AddAlternativeString(mail.TypeTextHTML, m.HTML)

	opts := []mail.Option{mail.WithPort(s.o.Port), mail.WithTimeout(20 * time.Second), mail.WithTLSPolicy(mail.TLSMandatory)}
	if s.allowPlaintext {
		opts = append(opts, mail.WithTLSPolicy(mail.NoTLS))
	}
	if s.o.Username != "" {
		opts = append(opts, mail.WithSMTPAuth(mail.SMTPAuthPlain), mail.WithUsername(s.o.Username), mail.WithPassword(s.o.Password))
	}
	client, err := mail.NewClient(s.o.Host, opts...)
	if err != nil {
		return errors.New("notification: invalid SMTP settings")
	}
	err = client.DialAndSendWithContext(ctx, msg)
	var se *mail.SendError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &se) && se.Reason == mail.ErrSMTPRcptTo && !se.IsTemp():
		return fmt.Errorf("%w: recipient rejected (SMTP %d)", ErrPermanent, se.ErrorCode())
	case errors.As(err, &se):
		return fmt.Errorf("notification: send failed (%s, SMTP %d)", se.Reason, se.ErrorCode())
	default:
		return errors.New("notification: could not reach or log in to the SMTP server")
	}
}
