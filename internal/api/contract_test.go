package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

func swagger(t *testing.T) (*openapi3.T, routers.Router) {
	t.Helper()
	spec, err := GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	if err := spec.Validate(context.Background()); err != nil {
		t.Fatalf("openapi.yaml is not a valid OpenAPI document: %v", err)
	}
	rt, err := gorillamux.NewRouter(spec)
	if err != nil {
		t.Fatal(err)
	}
	return spec, rt
}

// validate checks a recorded response against the contract for its request.
func validate(t *testing.T, rt routers.Router, req *http.Request, rec *httptest.ResponseRecorder) {
	t.Helper()
	route, params, err := rt.FindRoute(req)
	if err != nil {
		t.Fatalf("%s %s is not in the contract: %v", req.Method, req.URL.Path, err)
	}
	in := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{
			Request: req, PathParams: params, Route: route,
			Options: &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc},
		},
		Status:  rec.Code,
		Header:  rec.Header(),
		Options: &openapi3filter.Options{IncludeResponseStatus: true},
	}
	in.SetBodyBytes(rec.Body.Bytes())
	if err := openapi3filter.ValidateResponse(context.Background(), in); err != nil {
		t.Errorf("%s %s -> %d violates the contract: %v\nbody: %s", req.Method, req.URL.Path, rec.Code, err, rec.Body.String())
	}
}

// opsOnly serves the operations endpoints; the module operations are not
// registered handlers here (they are tested end to end in internal/app). The
// extra level of embedding lets Ops win the method names.
type opsOnly struct {
	Ops
	moduleStubs
}

type moduleStubs struct{ ServerInterface }

func serve(ready ...httpx.Check) (http.Handler, *bytes.Buffer) {
	var buf bytes.Buffer
	r := httpx.NewRouter(httpx.RouterOptions{Logger: slog.New(slog.NewTextHandler(&buf, nil))})
	RegisterHandlers(r, opsOnly{Ops: Ops{Ready: httpx.Readyz(ready...)}})
	return r, &buf
}

func TestSpecIsValid(t *testing.T) { swagger(t) }

func TestOperationsMatchContract(t *testing.T) {
	_, rt := swagger(t)
	ok := httpx.Check{Name: "postgres", Fn: func(context.Context) error { return nil }}
	bad := httpx.Check{Name: "redis", Fn: func(context.Context) error { return errors.New("down") }}

	cases := []struct {
		name   string
		path   string
		checks []httpx.Check
		want   int
	}{
		{"healthz", "/healthz", nil, 200},
		{"readyz ready", "/readyz", []httpx.Check{ok}, 200},
		{"readyz unavailable", "/readyz", []httpx.Check{ok, bad}, 503},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := serve(tc.checks...)
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "http://localhost:8080"+tc.path, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status %d, want %d", rec.Code, tc.want)
			}
			validate(t, rt, req, rec)
		})
	}
}

// Every operation in the contract must be served; a route that exists in the
// spec but returns the generic 404 would mean the handler was never wired.
func TestEveryContractPathIsServed(t *testing.T) {
	spec, _ := swagger(t)
	h, _ := serve()
	for path, item := range spec.Paths.Map() {
		for method := range item.Operations() {
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(context.Background(), method, path, nil)
			h.ServeHTTP(rec, req)
			if rec.Code == http.StatusNotFound {
				t.Errorf("%s %s is in openapi.yaml but not served", method, path)
			}
			_, _ = io.Copy(io.Discard, rec.Body)
		}
	}
}

// Real problem+json bodies produced by the platform must satisfy the Problem
// schema in the contract, including the validation-error shape.
func TestProblemBodiesMatchSchema(t *testing.T) {
	spec, _ := swagger(t)
	ref := spec.Components.Schemas["Problem"]
	if ref == nil {
		t.Fatal("Problem schema missing from the contract")
	}
	check := func(name string, err error) {
		t.Helper()
		rec := httptest.NewRecorder()
		_ = problem.Write(rec, err, "1d6c0a4e-3b7f-4c1a-9a55-0f2d9a1b2c3d")
		var body any
		if e := json.Unmarshal(rec.Body.Bytes(), &body); e != nil {
			t.Fatalf("%s: %v", name, e)
		}
		if e := ref.Value.VisitJSON(body); e != nil {
			t.Errorf("%s does not satisfy the Problem schema: %v\n%s", name, e, rec.Body.String())
		}
	}
	for _, c := range problem.Codes() {
		check(string(c), problem.New(c, "detail"))
	}
	check("validation", problem.Validation(problem.FieldError{Field: "email", Code: "INVALID", Message: "Enter a valid email."}))
	check("internal", errors.New("boom"))

	// and the router's unknown-route 404 is problem+json
	h, _ := serve()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/does-not-exist", nil))
	if rec.Code != 404 || rec.Header().Get("Content-Type") != "application/problem+json" {
		t.Errorf("%d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
}
