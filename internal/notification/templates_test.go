package notification

import (
	"strings"
	"testing"
)

func TestEveryTemplateRendersItsSample(t *testing.T) {
	names := []string{"verify_email", "reset_password", "already_registered", "booking_confirmed",
		"payment_expired", "booking_cancelled", "refund_completed", "booking_reminder", "payment_late"}
	samples := Samples("https://web.example.test")
	if len(samples) != len(names) {
		t.Fatalf("samples = %d, want %d", len(samples), len(names))
	}
	for _, n := range names {
		data, ok := samples[n]
		if !ok || data.Template() != n {
			t.Errorf("%s: no sample", n)
			continue
		}
		m, err := Render(data)
		if err != nil {
			t.Errorf("%s: %v", n, err)
			continue
		}
		for part, body := range map[string]string{"subject": m.Subject, "html": m.HTML, "text": m.Text} {
			if body == "" || strings.Contains(body, "<no value>") || strings.Contains(body, "%!") {
				t.Errorf("%s: bad %s: %q", n, part, body)
			}
		}
		for _, body := range []string{m.HTML, m.Text} {
			if !strings.Contains(body, "Lobby Padel") || !strings.Contains(body, "Dewi") {
				t.Errorf("%s: missing venue or recipient name: %s", n, body)
			}
		}
	}
}

func TestBookingFactsAreShownInVenueTime(t *testing.T) {
	m, err := Render(Samples("https://web.example.test")["booking_confirmed"])
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Court 1", "Friday, 25 December 2026", "09:00-11:00 WIB", "Rp500,000",
		"https://web.example.test/bookings/"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("text lacks %q:\n%s", want, m.Text)
		}
	}
}

func TestUserDataIsEscapedInHTMLOnly(t *testing.T) {
	m, err := Render(VerifyEmail{Name: `<script>x</script>`, Link: "https://w.test/v?token=a", ExpiresIn: "24 hours"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(m.HTML, "<script>") {
		t.Error("HTML is not escaped")
	}
	if !strings.Contains(m.Text, "<script>x</script>") {
		t.Error("text must stay literal")
	}
}

func TestCancellationSaysWhetherMoneyIsOwed(t *testing.T) {
	d := Samples("https://w.test")["booking_cancelled"].(BookingCancelled)
	d.RefundOwed = true
	owed, _ := Render(d)
	d.RefundOwed = false
	none, _ := Render(d)
	if !strings.Contains(owed.Text, "owed in full") || !strings.Contains(none.Text, "not eligible") {
		t.Errorf("refund wording:\n%s\n%s", owed.Text, none.Text)
	}
}

// Until refunds exist (M8) a cancellation has no amount, and must not claim
// that nothing is refunded.
func TestCancellationWithoutRefundOutcome(t *testing.T) {
	m, err := Render(BookingCancelled{Booking: Booking{Name: "Dewi", Court: "Court 1"}, CancelledBy: "you"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(m.Text, "Refund") || strings.Contains(m.HTML, "Refund") {
		t.Errorf("unexpected refund line: %s", m.Text)
	}
}
