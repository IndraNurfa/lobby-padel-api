// Package problem defines the application error type with stable codes and
// renders errors as RFC 9457 application/problem+json (LLD 04, section 4).
// Unexpected errors become a generic 500: details go to logs and traces only.
package problem

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// TypeBase is the prefix of the problem "type" URI. The slug is the lower-case
// code with hyphens. These URIs are identifiers, not links that must resolve.
const TypeBase = "https://lobbypadel.example/problems/"

// Code is a stable, machine-readable error code.
type Code string

// The catalogue. Keep in step with docs/planning/04-lld/04-api.md section 4.
const (
	BadRequest            Code = "BAD_REQUEST"
	Unauthenticated       Code = "UNAUTHENTICATED"
	InvalidCredentials    Code = "INVALID_CREDENTIALS" //nolint:gosec // an error code name, not a credential
	Forbidden             Code = "FORBIDDEN"
	EmailNotVerified      Code = "EMAIL_NOT_VERIFIED"
	AccountSuspended      Code = "ACCOUNT_SUSPENDED"
	NotFound              Code = "NOT_FOUND"
	SlotUnavailable       Code = "SLOT_UNAVAILABLE"
	RequestInProgress     Code = "REQUEST_IN_PROGRESS"
	RefreshInProgress     Code = "REFRESH_IN_PROGRESS"
	BookingNotCancellable Code = "BOOKING_NOT_CANCELLABLE"
	BookingStarted        Code = "BOOKING_STARTED"
	BookingNotPayable     Code = "BOOKING_NOT_PAYABLE"
	HoldLimitReached      Code = "HOLD_LIMIT_REACHED"
	RefundAlreadyResolved Code = "REFUND_ALREADY_RESOLVED"
	RefundNotResolved     Code = "REFUND_NOT_RESOLVED"
	PaymentAlreadyReview  Code = "PAYMENT_ALREADY_REVIEWED"
	TokenInvalidOrExpired Code = "TOKEN_INVALID_OR_EXPIRED"
	ValidationFailed      Code = "VALIDATION_FAILED"
	IdempotencyKeyReused  Code = "IDEMPOTENCY_KEY_REUSED"
	OutsideOpeningHours   Code = "OUTSIDE_OPENING_HOURS"
	TooSoon               Code = "TOO_SOON"
	TooFar                Code = "TOO_FAR"
	InThePast             Code = "IN_THE_PAST"
	RateLimited           Code = "RATE_LIMITED"
	PaymentProviderError  Code = "PAYMENT_PROVIDER_ERROR"
	ServiceUnavailable    Code = "SERVICE_UNAVAILABLE"
	Internal              Code = "INTERNAL"
)

type entry struct {
	status int
	title  string
}

var catalogue = map[Code]entry{
	BadRequest:            {http.StatusBadRequest, "Bad request"},
	Unauthenticated:       {http.StatusUnauthorized, "Authentication required"},
	InvalidCredentials:    {http.StatusUnauthorized, "Invalid credentials"},
	Forbidden:             {http.StatusForbidden, "Forbidden"},
	EmailNotVerified:      {http.StatusForbidden, "Email not verified"},
	AccountSuspended:      {http.StatusForbidden, "Account suspended"},
	NotFound:              {http.StatusNotFound, "Not found"},
	SlotUnavailable:       {http.StatusConflict, "Slot unavailable"},
	RequestInProgress:     {http.StatusConflict, "Request in progress"},
	RefreshInProgress:     {http.StatusConflict, "Refresh in progress"},
	BookingNotCancellable: {http.StatusConflict, "Booking cannot be cancelled"},
	BookingStarted:        {http.StatusConflict, "Booking already started"},
	BookingNotPayable:     {http.StatusConflict, "Booking cannot be paid"},
	HoldLimitReached:      {http.StatusConflict, "Hold limit reached"},
	RefundAlreadyResolved: {http.StatusConflict, "Refund already resolved"},
	RefundNotResolved:     {http.StatusConflict, "Refund not resolved"},
	PaymentAlreadyReview:  {http.StatusConflict, "Payment already reviewed"},
	TokenInvalidOrExpired: {http.StatusGone, "Link invalid or expired"},
	ValidationFailed:      {http.StatusUnprocessableEntity, "Validation failed"},
	IdempotencyKeyReused:  {http.StatusUnprocessableEntity, "Idempotency key reused"},
	OutsideOpeningHours:   {http.StatusUnprocessableEntity, "Outside opening hours"},
	TooSoon:               {http.StatusUnprocessableEntity, "Too soon"},
	TooFar:                {http.StatusUnprocessableEntity, "Too far ahead"},
	InThePast:             {http.StatusUnprocessableEntity, "Time is in the past"},
	RateLimited:           {http.StatusTooManyRequests, "Too many requests"},
	PaymentProviderError:  {http.StatusBadGateway, "Payment provider error"},
	ServiceUnavailable:    {http.StatusServiceUnavailable, "Service unavailable"},
	Internal:              {http.StatusInternalServerError, "Internal error"},
}

// Codes returns every code in the catalogue (used by tests and the OpenAPI check).
func Codes() []Code {
	out := make([]Code, 0, len(catalogue))
	for c := range catalogue {
		out = append(out, c)
	}
	return out
}

// Status returns the HTTP status of a code (500 for an unknown code).
func (c Code) Status() int {
	if e, ok := catalogue[c]; ok {
		return e.status
	}
	return http.StatusInternalServerError
}

// FieldError describes one failing field in a 422 VALIDATION_FAILED response.
type FieldError struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Error is the application error. Detail is safe to show to the client;
// Cause is for logs only and is never serialized.
type Error struct {
	Code       Code
	Detail     string
	Fields     []FieldError
	RetryAfter time.Duration
	Cause      error
}

// New creates an error with a client-safe detail.
func New(code Code, detail string) *Error { return &Error{Code: code, Detail: detail} }

// Wrap creates an error that keeps an internal cause for logging.
func Wrap(code Code, detail string, cause error) *Error {
	return &Error{Code: code, Detail: detail, Cause: cause}
}

// Validation creates a 422 VALIDATION_FAILED error listing every failing field.
func Validation(fields ...FieldError) *Error {
	return &Error{Code: ValidationFailed, Detail: "One or more fields are invalid.", Fields: fields}
}

// RateLimit creates a 429 error with a Retry-After hint.
func RateLimit(retryAfter time.Duration) *Error {
	return &Error{Code: RateLimited, Detail: "Too many requests. Try again later.", RetryAfter: retryAfter}
}

func (e *Error) Error() string {
	s := string(e.Code)
	if e.Detail != "" {
		s += ": " + e.Detail
	}
	if e.Cause != nil {
		s += ": " + e.Cause.Error()
	}
	return s
}

// Unwrap exposes the cause to errors.Is and errors.As.
func (e *Error) Unwrap() error { return e.Cause }

// Is makes two *Error values match when their codes are equal, so callers can
// write errors.Is(err, problem.New(problem.SlotUnavailable, "")).
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code == e.Code
}

// Problem is the RFC 9457 body.
type Problem struct {
	Type      string       `json:"type"`
	Title     string       `json:"title"`
	Status    int          `json:"status"`
	Code      Code         `json:"code"`
	Detail    string       `json:"detail,omitempty"`
	RequestID string       `json:"request_id,omitempty"`
	Errors    []FieldError `json:"errors,omitempty"`
}

// From converts any error into a Problem and the matching Error. Errors that
// are not *Error (including wrapped non-application errors) become INTERNAL
// with no detail, so internals never reach the client.
func From(err error, requestID string) (Problem, *Error) {
	var ae *Error
	if !errors.As(err, &ae) {
		ae = &Error{Code: Internal, Cause: err}
	}
	e, ok := catalogue[ae.Code]
	if !ok {
		ae = &Error{Code: Internal, Cause: ae}
		e = catalogue[Internal]
	}
	p := Problem{
		Type:      TypeBase + strings.ToLower(strings.ReplaceAll(string(ae.Code), "_", "-")),
		Title:     e.title,
		Status:    e.status,
		Code:      ae.Code,
		Detail:    ae.Detail,
		RequestID: requestID,
		Errors:    ae.Fields,
	}
	if ae.Code == Internal {
		p.Detail = "An unexpected error occurred. Quote the request id when contacting support."
	}
	return p, ae
}

// Write renders err as application/problem+json and returns the *Error that
// was rendered, so the caller can log the cause.
func Write(w http.ResponseWriter, err error, requestID string) *Error {
	p, ae := From(err, requestID)
	h := w.Header()
	h.Set("Content-Type", "application/problem+json")
	h.Set("Cache-Control", "no-store")
	if ae.Code == RateLimited && ae.RetryAfter > 0 {
		secs := int((ae.RetryAfter + time.Second - 1) / time.Second)
		h.Set("Retry-After", strconv.Itoa(secs))
	}
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(p)
	return ae
}
