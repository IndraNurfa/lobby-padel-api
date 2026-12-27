package payment

import (
	"crypto/sha512"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/clock"
)

// Status is the stored state of a payment.
type Status string

// The statuses.
const (
	Pending   Status = "PENDING"
	Paid      Status = "PAID"
	Failed    Status = "FAILED"
	Cancelled Status = "CANCELLED"
	Expired   Status = "EXPIRED"
)

// Reasons a paid payment needs review (LLD 03 section 2).
const (
	HoldExpired       = "HOLD_EXPIRED"
	BookingNotPending = "BOOKING_NOT_PENDING"
	PaymentNotPending = "PAYMENT_NOT_PENDING"
	AmountMismatch    = "AMOUNT_MISMATCH"
)

// Sources of a status change, as stored in payment_history.
const (
	SourceWebhook        = "WEBHOOK"
	SourceReconciliation = "RECONCILIATION"
	SourceSystem         = "SYSTEM"
)

// providerStatus maps a Midtrans transaction status. Empty means it does not
// change a payment (refunds and anything unknown).
//
// The notification signature covers the status code but not the transaction or
// fraud status, so only the signed code 200 can mean that money arrived.
func providerStatus(status, code, fraud string) Status {
	switch status {
	case "pending":
		return Pending
	case "settlement":
		if code == "200" && (fraud == "" || fraud == "accept") {
			return Paid
		}
	case "capture":
		if code == "200" && fraud == "accept" {
			return Paid
		}
	case "deny", "failure":
		return Failed
	case "cancel":
		return Cancelled
	case "expire":
		return Expired
	}
	return ""
}

// moves reports whether a payment may go from one status to another. A final
// status is left only for PAID, because real money arrived.
func moves(from, to Status) bool {
	switch {
	case to == "" || to == from || from == Paid:
		return false
	case from == Pending:
		return true
	default:
		return to == Paid
	}
}

// Notification is what Midtrans reports about a transaction, by webhook or by
// the status API.
type Notification struct {
	OrderID           string `json:"order_id"`
	StatusCode        string `json:"status_code"`
	GrossAmount       string `json:"gross_amount"`
	SignatureKey      string `json:"signature_key"`
	TransactionStatus string `json:"transaction_status"`
	FraudStatus       string `json:"fraud_status"`
	TransactionID     string `json:"transaction_id"`
	PaymentType       string `json:"payment_type"`
}

// Sign is the signature Midtrans puts on a notification.
func Sign(orderID, statusCode, grossAmount, signatureKey string) string {
	sum := sha512.Sum512([]byte(orderID + statusCode + grossAmount + signatureKey))
	return hex.EncodeToString(sum[:])
}

func (n Notification) signedBy(signatureKey string) bool {
	want := Sign(n.OrderID, n.StatusCode, n.GrossAmount, signatureKey)
	return subtle.ConstantTimeCompare([]byte(want), []byte(n.SignatureKey)) == 1
}

// rupiah reads an amount such as "154600.00". Fractions of a rupiah are
// refused.
func rupiah(s string) (int64, bool) {
	whole, fraction, found := strings.Cut(s, ".")
	if found && (fraction == "" || strings.Trim(fraction, "0") != "") {
		return 0, false
	}
	n, err := strconv.ParseUint(whole, 10, 63)
	return int64(n), err == nil
}

// orderID names an attempt to pay a booking: the first has no suffix.
func orderID(bookingID uuid.UUID, attempt int) string {
	id := "LP-" + strings.ReplaceAll(bookingID.String(), "-", "")
	if attempt > 1 {
		id += fmt.Sprintf("-%d", attempt)
	}
	return id
}

// Expiry is the deadline sent to Midtrans.
type Expiry struct {
	StartTime   string // when the booking was made
	Minutes     int    // from StartTime
	PageMinutes int    // from now
}

// expiry rounds down, so Midtrans never outlives the hold. It reports false
// when less than a minute is left.
func expiry(created, holdEnds, now time.Time) (Expiry, bool) {
	e := Expiry{
		StartTime:   created.In(clock.Jakarta).Format("2006-01-02 15:04:05 -0700"),
		Minutes:     int(holdEnds.Sub(created) / time.Minute),
		PageMinutes: int(holdEnds.Sub(now) / time.Minute),
	}
	return e, e.PageMinutes >= 1
}
