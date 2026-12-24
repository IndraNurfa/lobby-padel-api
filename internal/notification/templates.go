package notification

import (
	"embed"
	"fmt"
	htmltemplate "html/template"
	"strings"
	texttemplate "text/template"
	"time"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
)

//go:embed templates/[a-z]*.html templates/[a-z]*.txt
var files embed.FS

const venueName = "Lobby Padel"

// Data is the content of one template; each type names its own.
type Data interface{ Template() string }

// Booking holds the facts shown about a booking.
type Booking struct {
	Name, Court string
	Start, End  time.Time
}

// The template data types (LLD 06 section 5.1).
type (
	VerifyEmail       struct{ Name, Link, ExpiresIn string }
	ResetPassword     struct{ Name, Link, ExpiresIn string }
	AlreadyRegistered struct{ Name, LoginLink, ResetLink string }
	BookingConfirmed  struct {
		Booking
		Total int64
		Link  string
	}
	PaymentExpired struct {
		Booking
		RebookLink string
	}
	BookingCancelled struct {
		Booking
		CancelledBy string
		RefundOwed  bool
		Amount      int64
	}
	RefundCompleted struct {
		Name      string
		Amount    int64
		Reference string // empty when the admin chose not to share it
	}
	BookingReminder struct{ Booking }
	PaymentLate     struct {
		Booking
		Amount int64
	}
)

// Template implements Data.
func (VerifyEmail) Template() string       { return "verify_email" }
func (ResetPassword) Template() string     { return "reset_password" }
func (AlreadyRegistered) Template() string { return "already_registered" }
func (BookingConfirmed) Template() string  { return "booking_confirmed" }
func (PaymentExpired) Template() string    { return "payment_expired" }
func (BookingCancelled) Template() string  { return "booking_cancelled" }
func (RefundCompleted) Template() string   { return "refund_completed" }
func (BookingReminder) Template() string   { return "booking_reminder" }
func (PaymentLate) Template() string       { return "payment_late" }

var subjects = map[string]string{
	"verify_email":       "Verify your email",
	"reset_password":     "Reset your password",
	"already_registered": "You already have an account",
	"booking_confirmed":  "Your booking is confirmed",
	"payment_expired":    "Your booking hold expired",
	"booking_cancelled":  "Your booking was cancelled",
	"refund_completed":   "Your refund is complete",
	"booking_reminder":   "Your game is coming up",
	"payment_late":       "Payment received, booking not confirmed",
}

var funcs = map[string]any{
	"venue": func() string { return venueName },
	"date":  func(t time.Time) string { return t.In(clock.Jakarta).Format("Monday, 2 January 2006") },
	"hour":  func(t time.Time) string { return t.In(clock.Jakarta).Format("15:04") },
	"money": money,
}

// money formats whole rupiah, for example Rp250,000.
func money(n int64) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return "Rp" + s
}

// Render builds the subject and both bodies. The recipient is set by the caller.
func Render(d Data) (Message, error) {
	name := d.Template()
	subject, ok := subjects[name]
	if !ok {
		return Message{}, fmt.Errorf("notification: unknown template %q", name)
	}
	h, err := htmltemplate.New("layout.html").Funcs(funcs).ParseFS(files, "templates/layout.html", "templates/"+name+".html")
	if err != nil {
		return Message{}, fmt.Errorf("notification: %s html: %w", name, err)
	}
	t, err := texttemplate.New("layout.txt").Funcs(funcs).ParseFS(files, "templates/layout.txt", "templates/"+name+".txt")
	if err != nil {
		return Message{}, fmt.Errorf("notification: %s text: %w", name, err)
	}
	var html, text strings.Builder
	if err := h.Execute(&html, d); err != nil {
		return Message{}, fmt.Errorf("notification: %s html: %w", name, err)
	}
	if err := t.Execute(&text, d); err != nil {
		return Message{}, fmt.Errorf("notification: %s text: %w", name, err)
	}
	return Message{Subject: subject + " - " + venueName, HTML: html.String(), Text: text.String()}, nil
}

// Samples returns example data for every template (tests and previews).
func Samples(webURL string) map[string]Data {
	b := Booking{Name: "Dewi", Court: "Court 1",
		Start: time.Date(2026, 12, 25, 9, 0, 0, 0, clock.Jakarta),
		End:   time.Date(2026, 12, 25, 11, 0, 0, 0, clock.Jakarta)}
	all := []Data{
		VerifyEmail{Name: "Dewi", Link: webURL + "/verify-email?token=sample", ExpiresIn: "24 hours"},
		ResetPassword{Name: "Dewi", Link: webURL + "/reset-password?token=sample", ExpiresIn: "1 hour"},
		AlreadyRegistered{Name: "Dewi", LoginLink: webURL + "/login", ResetLink: webURL + "/forgot-password"},
		BookingConfirmed{Booking: b, Total: 500000, Link: webURL + "/bookings/sample"},
		PaymentExpired{Booking: b, RebookLink: webURL + "/availability"},
		BookingCancelled{Booking: b, CancelledBy: "you", RefundOwed: true, Amount: 500000},
		RefundCompleted{Name: "Dewi", Amount: 500000, Reference: "TRX-123"},
		BookingReminder{Booking: b},
		PaymentLate{Booking: b, Amount: 500000},
	}
	out := map[string]Data{}
	for _, d := range all {
		out[d.Template()] = d
	}
	return out
}
