package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func docsAPI(t *testing.T, h *harness, change map[string]string) *API {
	t.Helper()
	e := map[string]string{}
	for k, v := range h.env {
		e[k] = v
	}
	for k, v := range change {
		e[k] = v
	}
	a, err := NewAPI(context.Background(), load(t, e), testLogger(&bytes.Buffer{}), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.ln.Close(); _ = a.metLn.Close(); a.closeOne() })
	return a
}

func fetch(a *API, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	a.Router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

func TestDocsServeSwaggerUIWhenEnabled(t *testing.T) {
	h := newHarness(t)
	a := docsAPI(t, h, map[string]string{"SWAGGER_ENABLED": "true"})

	if w := fetch(a, "/docs"); w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/docs/" {
		t.Fatalf("/docs: %d %q", w.Code, w.Header().Get("Location"))
	}
	for path, want := range map[string][2]string{
		"/docs/":                       {"text/html", "swagger-ui"},
		"/docs/swagger-ui.css":         {"text/css", ".swagger-ui"},
		"/docs/swagger-ui-bundle.js":   {"javascript", "SwaggerUIBundle"},
		"/docs/swagger-initializer.js": {"javascript", `url: "openapi.json"`},
	} {
		w := fetch(a, path)
		if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Type"), want[0]) ||
			!strings.Contains(w.Body.String(), want[1]) {
			t.Errorf("%s: %d %q", path, w.Code, w.Header().Get("Content-Type"))
		}
	}

	w := fetch(a, "/docs/openapi.json")
	var spec struct {
		Servers []struct{ URL string }
		Paths   map[string]any
	}
	if err := json.Unmarshal(w.Body.Bytes(), &spec); err != nil {
		t.Fatalf("spec: %d %v", w.Code, err)
	}
	if _, ok := spec.Paths["/v1/bookings"]; !ok {
		t.Error("spec has no /v1/bookings")
	}
	// "Try it out" must call whatever host served the page.
	if len(spec.Servers) != 1 || spec.Servers[0].URL != "/" {
		t.Errorf("servers: %+v", spec.Servers)
	}
	if w := fetch(a, "/docs/no-such-file"); w.Code != http.StatusNotFound {
		t.Errorf("unknown file: %d", w.Code)
	}
}

func TestDocsAreAbsentUnlessEnabled(t *testing.T) {
	h := newHarness(t)
	for name, change := range map[string]map[string]string{
		"default":  {},
		"disabled": {"SWAGGER_ENABLED": "false"},
	} {
		a := docsAPI(t, h, change)
		for _, path := range []string{"/docs", "/docs/", "/docs/openapi.json"} {
			if w := fetch(a, path); w.Code != http.StatusNotFound {
				t.Errorf("%s %s: %d", name, path, w.Code)
			}
		}
	}
}
