package httpx

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

// BindJSON decodes the request body into dst. It requires Content-Type
// application/json, rejects unknown fields and trailing data, and reports
// every failure as a 400 BAD_REQUEST problem that never echoes body content
// beyond the offending field name. Field-level rules belong to the caller and
// use problem.Validation (422).
func BindJSON(c *gin.Context, dst any) error {
	mt, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || mt != "application/json" {
		return problem.New(problem.BadRequest, "Content-Type must be application/json.")
	}
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return problem.New(problem.BadRequest, "Request body is too large.")
		}
		return problem.New(problem.BadRequest, "Could not read the request body.")
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return problem.New(problem.BadRequest, "Request body is required.")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return problem.New(problem.BadRequest, describeJSONError(err))
	}
	if dec.More() {
		return problem.New(problem.BadRequest, "Request body must contain a single JSON value.")
	}
	return rejectNUL(body)
}

func describeJSONError(err error) string {
	var syn *json.SyntaxError
	var typ *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syn):
		return "Request body is not valid JSON."
	case errors.As(err, &typ):
		if typ.Field != "" {
			return "Field \"" + typ.Field + "\" has the wrong type."
		}
		return "Request body has the wrong type."
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		return "Unknown field " + strings.TrimPrefix(err.Error(), "json: unknown field ") + "."
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "Request body is not valid JSON."
	default:
		return "Request body is invalid."
	}
}

// rejectNUL refuses a NUL character in any text of the body: PostgreSQL cannot
// store it, which would turn bad input into a 500. body is valid JSON.
func rejectNUL(body []byte) error {
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return problem.New(problem.BadRequest, "Request body is not valid JSON.")
	}
	var bad []problem.FieldError
	var walk func(field string, v any)
	walk = func(field string, v any) {
		switch x := v.(type) {
		case string:
			if strings.ContainsRune(x, 0) {
				bad = append(bad, problem.FieldError{Field: field, Code: "INVALID", Message: "Remove the NUL character."})
			}
		case map[string]any:
			for k, item := range x {
				walk(k, item)
			}
		case []any:
			for _, item := range x {
				walk(field, item)
			}
		}
	}
	walk("body", v)
	if bad != nil {
		return problem.Validation(bad...)
	}
	return nil
}
