package notification

import (
	"context"
	"errors"
	"fmt"
	"net/textproto"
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
		auth := mail.SMTPAuthPlain
		if s.allowPlaintext {
			auth = mail.SMTPAuthPlainNoEnc
		}
		opts = append(opts, mail.WithSMTPAuth(auth), mail.WithUsername(s.o.Username), mail.WithPassword(s.o.Password))
	}
	client, err := mail.NewClient(s.o.Host, opts...)
	if err != nil {
		return errors.New("notification: invalid SMTP settings")
	}
	if err := client.DialWithContext(ctx); err != nil {
		return dialError(err)
	}
	// The message is accepted or not by Send; a failing QUIT changes nothing.
	defer func() { _ = client.Close() }()
	err = client.Send(msg)
	var se *mail.SendError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &se) && se.Reason == mail.ErrSMTPRcptTo && !se.IsTemp():
		return fmt.Errorf("%w: recipient rejected (SMTP %d)", ErrPermanent, se.ErrorCode())
	case errors.As(err, &se):
		return fmt.Errorf("notification: send failed (%s, SMTP %d)", se.Reason, se.ErrorCode())
	default:
		return errors.New("notification: send failed")
	}
}

// dialError names the failing step: a reply code means the server answered
// and refused (535 is a wrong username or password).
func dialError(err error) error {
	var reply *textproto.Error
	if errors.As(err, &reply) {
		return fmt.Errorf("notification: the SMTP server refused the connection or login (SMTP %d)", reply.Code)
	}
	return errors.New("notification: could not connect to the SMTP server (check SMTP_HOST, SMTP_PORT and the network)")
}
