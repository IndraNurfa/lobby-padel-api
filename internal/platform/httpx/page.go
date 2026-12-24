package httpx

import "github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"

// Page is a validated page request (LLD 04 section 1).
type Page struct{ Number, Size int }

// Offset is the number of rows to skip.
func (p Page) Offset() int { return (p.Number - 1) * p.Size }

// ParsePage applies the defaults (page 1, 20 per page, at most 100).
func ParsePage(page, size *int) (Page, error) {
	p := Page{Number: 1, Size: 20}
	var bad []problem.FieldError
	if page != nil {
		if p.Number = *page; p.Number < 1 || p.Number > 1_000_000 {
			bad = append(bad, problem.FieldError{Field: "page", Code: "OUT_OF_RANGE", Message: "Must be between 1 and 1000000."})
		}
	}
	if size != nil {
		if p.Size = *size; p.Size < 1 || p.Size > 100 {
			bad = append(bad, problem.FieldError{Field: "page_size", Code: "OUT_OF_RANGE", Message: "Must be between 1 and 100."})
		}
	}
	if bad != nil {
		return Page{}, problem.Validation(bad...)
	}
	return p, nil
}
