package refund

import (
	"bytes"
	"encoding/csv"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
)

// safeCell stops a spreadsheet from running a text value as a formula. A quote
// goes before =, +, -, @ (also their full-width forms) wherever a cell could
// start: at the beginning, and after a semicolon, tab or line break, because
// spreadsheets in some locales (Indonesian among them) split cells there.
// Leading spaces and double quotes do not count, as some programs drop them.
func safeCell(s string) string {
	var b strings.Builder
	start, quoted := 0, false // where the current cell starts in s
	for i, r := range s {
		switch {
		case r == ';' || r == '\t' || r == '\r' || r == '\n':
			start, quoted = i+1, false
		case unicode.IsSpace(r) || r == '"':
		default:
			if !quoted && start >= 0 && strings.ContainsRune("=+-@＝＋－＠", r) {
				// Put the quote at the start of the cell.
				head := b.String()
				b.Reset()
				b.WriteString(head[:len(head)-(i-start)])
				b.WriteByte('\'')
				b.WriteString(s[start:i])
				quoted = true
			}
			start = -1
		}
		b.WriteRune(r)
	}
	// A leading tab or line break is itself treated as the start of a formula.
	if s != "" && strings.ContainsRune("\t\r\n", rune(s[0])) {
		return "'" + b.String()
	}
	return b.String()
}

// ledgerCSV renders the entries. Only the text columns go through safeCell: a
// negative amount must stay a number.
func ledgerCSV(rows []ledgerRow) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	// Errors are sticky and reported by w.Error below.
	_ = w.Write([]string{"id", "occurred_at", "entry_type", "method", "cash_delta", "refund_liability_delta",
		"booking_id", "payment_id", "refund_id", "recorded_by", "note"})
	text := func(s *string) string {
		if s == nil {
			return ""
		}
		return safeCell(*s)
	}
	id := func(u *uuid.UUID) string {
		if u == nil {
			return ""
		}
		return u.String()
	}
	for _, r := range rows {
		_ = w.Write([]string{r.ID.String(), r.OccurredAt.Format(time.RFC3339), safeCell(r.EntryType), text(r.Method),
			strconv.FormatInt(r.CashDelta, 10), strconv.FormatInt(r.RefundLiabilityDelta, 10),
			id(r.BookingID), id(r.PaymentID), id(r.RefundID), id(r.RecordedBy), text(r.Note)})
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}
