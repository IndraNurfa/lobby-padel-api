package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/logging"
	"github.com/IndraNurfa/lobby-padel-api/internal/platform/problem"
)

func testRouter(t *testing.T, o RouterOptions) (*gin.Engine, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	o.Logger = logging.New(&buf, logging.Options{Level: slog.LevelDebug, Service: "api"})
	return NewRouter(o), &buf
}

func do(r http.Handler, method, path string, hdr map[string]string, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), method, path, body)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func logLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("bad log line %q: %v", l, err)
		}
		out = append(out, m)
	}
	return out
}

func TestRequestIDGeneratedAndValidated(t *testing.T) {
	r, buf := testRouter(t, RouterOptions{})
	r.GET("/x", func(c *gin.Context) { c.String(200, ID(c)) })

	rec := do(r, "GET", "/x", nil, nil)
	id := rec.Header().Get(HeaderRequestID)
	if !uuidRE.MatchString(id) || rec.Body.String() != id {
		t.Fatalf("generated id %q body %q", id, rec.Body.String())
	}
	mine := "1d6c0a4e-3b7f-4c1a-9a55-0f2d9a1b2c3d"
	if got := do(r, "GET", "/x", map[string]string{HeaderRequestID: mine}, nil).Header().Get(HeaderRequestID); got != mine {
		t.Errorf("valid client id must be kept: %q", got)
	}
	for _, bad := range []string{"not-a-uuid", "x\ninjected", strings.Repeat("a", 500)} {
		got := do(r, "GET", "/x", map[string]string{HeaderRequestID: bad}, nil).Header().Get(HeaderRequestID)
		if got == bad || !uuidRE.MatchString(got) {
			t.Errorf("invalid id %q must be replaced, got %q", bad, got)
		}
	}
	for _, l := range logLines(t, buf) {
		if l["request_id"] == nil || l["request_id"] == "" {
			t.Errorf("log line without request_id: %v", l)
		}
	}
	a, b := NewRequestID(), NewRequestID()
	if a == b {
		t.Error("ids must be unique")
	}
	if !uuidRE.MatchString(a) || a[14] != '4' {
		t.Errorf("%q is not a UUIDv4 accepted by the request id middleware", a)
	}
}

func TestNotFoundIsProblemJSON(t *testing.T) {
	r, _ := testRouter(t, RouterOptions{})
	rec := do(r, "GET", "/nope", nil, nil)
	if rec.Code != 404 || rec.Header().Get("Content-Type") != "application/problem+json" {
		t.Fatalf("%d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	var p problem.Problem
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if p.Code != problem.NotFound || p.RequestID == "" {
		t.Errorf("%+v", p)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("missing nosniff")
	}
}

func TestPanicBecomesGeneric500(t *testing.T) {
	r, buf := testRouter(t, RouterOptions{})
	r.GET("/boom", func(c *gin.Context) { panic("db password is hunter2") })
	rec := do(r, "GET", "/boom", nil, nil)
	if rec.Code != 500 {
		t.Fatalf("status %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "hunter2") || strings.Contains(rec.Body.String(), "goroutine") {
		t.Errorf("panic details reached the client: %s", rec.Body.String())
	}
	var found bool
	for _, l := range logLines(t, buf) {
		if l["msg"] == "panic recovered" && l["stack"] != nil {
			found = true
		}
	}
	if !found {
		t.Error("panic must be logged with a stack")
	}
	// the server keeps working
	r.GET("/ok", func(c *gin.Context) { c.Status(204) })
	if do(r, "GET", "/ok", nil, nil).Code != 204 {
		t.Error("router unusable after panic")
	}
}

func TestFailLogsCauseButNotToClient(t *testing.T) {
	r, buf := testRouter(t, RouterOptions{})
	r.GET("/e", func(c *gin.Context) {
		Fail(c, problem.Wrap(problem.ServiceUnavailable, "Try again shortly.", errors.New("dial tcp 10.1.2.3:6379: refused")))
	})
	rec := do(r, "GET", "/e", nil, nil)
	if rec.Code != 503 || strings.Contains(rec.Body.String(), "10.1.2.3") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	var logged bool
	for _, l := range logLines(t, buf) {
		if l["msg"] == "request" && strings.Contains(l["error"].(string), "10.1.2.3") && l["level"] == "ERROR" {
			logged = true
		}
	}
	if !logged {
		t.Errorf("cause must be in the access log at error level: %s", buf.String())
	}
}

func TestAccessLogLevelsAndNoQueryString(t *testing.T) {
	r, buf := testRouter(t, RouterOptions{})
	r.GET("/ok", func(c *gin.Context) { c.Status(200) })
	r.GET("/bad", func(c *gin.Context) { Fail(c, problem.New(problem.BadRequest, "x")) })
	do(r, "GET", "/ok?token=abc123secret&email=a@b.c", nil, nil)
	do(r, "GET", "/bad", nil, nil)
	got := map[string]string{}
	for _, l := range logLines(t, buf) {
		got[l["route"].(string)] = l["level"].(string)
	}
	if got["/ok"] != "DEBUG" || got["/bad"] != "INFO" {
		t.Errorf("levels: %v", got)
	}
	if strings.Contains(buf.String(), "abc123secret") || strings.Contains(buf.String(), "a@b.c") {
		t.Errorf("query string leaked into logs: %s", buf.String())
	}
}

func TestUnmatchedRouteLabel(t *testing.T) {
	r, buf := testRouter(t, RouterOptions{})
	do(r, "GET", "/users/12345/secret-path", nil, nil)
	if strings.Contains(buf.String(), "12345") {
		t.Errorf("raw path must not be logged (cardinality and privacy): %s", buf.String())
	}
}

func TestMaxBody(t *testing.T) {
	r, _ := testRouter(t, RouterOptions{MaxBodyBytes: 10})
	r.POST("/b", func(c *gin.Context) {
		if _, err := io.ReadAll(c.Request.Body); err != nil {
			Fail(c, problem.New(problem.BadRequest, "Body too large."))
			return
		}
		c.Status(204)
	})
	if rec := do(r, "POST", "/b", nil, strings.NewReader("short")); rec.Code != 204 {
		t.Errorf("small body: %d", rec.Code)
	}
	if rec := do(r, "POST", "/b", nil, strings.NewReader(strings.Repeat("x", 100))); rec.Code != 400 {
		t.Errorf("large body: %d", rec.Code)
	}
}

func TestClientIPOnlyTrustsConfiguredProxies(t *testing.T) {
	handler := func(c *gin.Context) { c.String(200, c.ClientIP()) }
	req := func(r http.Handler) string {
		rq := httptest.NewRequestWithContext(context.Background(), "GET", "/ip", nil)
		rq.RemoteAddr = "10.0.0.7:5555"
		rq.Header.Set("X-Forwarded-For", "203.0.113.9")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, rq)
		return rec.Body.String()
	}
	none, _ := testRouter(t, RouterOptions{})
	none.GET("/ip", handler)
	if got := req(none); got != "10.0.0.7" {
		t.Errorf("no trusted proxies: X-Forwarded-For must be ignored, got %s", got)
	}
	trusted, _ := testRouter(t, RouterOptions{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}})
	trusted.GET("/ip", handler)
	if got := req(trusted); got != "203.0.113.9" {
		t.Errorf("trusted proxy: got %s", got)
	}
}

func TestHealthz(t *testing.T) {
	r, _ := testRouter(t, RouterOptions{})
	r.GET("/healthz", Healthz())
	if rec := do(r, "GET", "/healthz", nil, nil); rec.Code != 200 {
		t.Errorf("%d", rec.Code)
	}
}

func TestReadyz(t *testing.T) {
	ok := Check{"postgres", func(context.Context) error { return nil }}
	bad := Check{"redis", func(context.Context) error { return errors.New("dial tcp 10.9.9.9: refused") }}

	r, _ := testRouter(t, RouterOptions{})
	r.GET("/ready", Readyz(ok))
	r.GET("/notready", Readyz(ok, bad))
	r.GET("/none", Readyz())

	if rec := do(r, "GET", "/ready", nil, nil); rec.Code != 200 {
		t.Errorf("all ok: %d", rec.Code)
	}
	if rec := do(r, "GET", "/none", nil, nil); rec.Code != 200 {
		t.Errorf("no checks: %d", rec.Code)
	}
	rec := do(r, "GET", "/notready", nil, nil)
	if rec.Code != 503 {
		t.Fatalf("one failing: %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "10.9.9.9") || !strings.Contains(rec.Body.String(), `"redis"`) || strings.Contains(rec.Body.String(), "postgres") {
		t.Errorf("must name only the failing dependency, never the error: %s", rec.Body.String())
	}
}

func TestReadyzTimesOutSlowChecks(t *testing.T) {
	slow := Check{"redis", func(ctx context.Context) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Second):
			return nil
		}
	}}
	r, _ := testRouter(t, RouterOptions{})
	r.GET("/ready", Readyz(slow))
	start := time.Now()
	rec := do(r, "GET", "/ready", nil, nil)
	if rec.Code != 503 || time.Since(start) > 3*time.Second {
		t.Errorf("slow check: %d after %v", rec.Code, time.Since(start))
	}
}

func get(ln net.Listener) (*http.Response, error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+ln.Addr().String(), nil)
	if err != nil {
		return nil, err
	}
	return http.DefaultClient.Do(req)
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return ln
}

func TestGracefulShutdownDrainsInFlight(t *testing.T) {
	started := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte("done"))
	})
	ln := listen(t)
	srv := NewServer("", h)
	ctx, cancel := context.WithCancel(context.Background())
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	served := make(chan error, 1)
	go func() { served <- Serve(ctx, log, srv, ln, 5*time.Second) }()

	type result struct {
		body string
		err  error
	}
	res := make(chan result, 1)
	go func() {
		resp, err := get(ln)
		if err != nil {
			res <- result{err: err}
			return
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		res <- result{body: string(b)}
	}()
	<-started
	cancel() // SIGTERM equivalent while the request is in flight

	if r := <-res; r.err != nil || r.body != "done" {
		t.Errorf("in-flight request must finish: %+v", r)
	}
	if err := <-served; err != nil {
		t.Errorf("clean shutdown must return nil: %v", err)
	}
	if resp, err := get(ln); err == nil {
		_ = resp.Body.Close()
		t.Error("server must stop accepting after shutdown")
	}
}

func TestShutdownGivesUpAfterDrainTimeout(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(started)
		<-release
	})
	ln := listen(t)
	srv := NewServer("", h)
	ctx, cancel := context.WithCancel(context.Background())
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	served := make(chan error, 1)
	go func() { served <- Serve(ctx, log, srv, ln, 100*time.Millisecond) }()
	go func() {
		if resp, err := get(ln); err == nil {
			_ = resp.Body.Close()
		}
	}()
	<-started
	cancel()
	select {
	case err := <-served:
		if err == nil {
			t.Error("expected a drain timeout error")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not return after the drain timeout")
	}
	close(release)
}

func TestServerTimeoutsSet(t *testing.T) {
	s := NewServer(":0", http.NotFoundHandler())
	if s.ReadHeaderTimeout == 0 || s.ReadTimeout == 0 || s.WriteTimeout == 0 || s.IdleTimeout == 0 || s.MaxHeaderBytes == 0 {
		t.Errorf("missing timeouts: %+v", s)
	}
}

type bindDst struct {
	Name string `json:"name"`
	Age  int    `json:"age"`
}

func bindRouter(t *testing.T, limit int64) *gin.Engine {
	r, _ := testRouter(t, RouterOptions{MaxBodyBytes: limit})
	r.POST("/b", func(c *gin.Context) {
		var d bindDst
		if err := BindJSON(c, &d); err != nil {
			Fail(c, err)
			return
		}
		c.JSON(200, d)
	})
	return r
}

func TestBindJSON(t *testing.T) {
	r := bindRouter(t, 64)
	jsonCT := map[string]string{"Content-Type": "application/json"}
	cases := []struct {
		name    string
		hdr     map[string]string
		body    string
		status  int
		contain string
	}{
		{"ok", jsonCT, `{"name":"Dina","age":30}`, 200, "Dina"},
		{"ok with charset", map[string]string{"Content-Type": "application/json; charset=utf-8"}, `{"name":"x"}`, 200, ""},
		{"wrong content type", map[string]string{"Content-Type": "text/plain"}, `{"name":"x"}`, 400, "Content-Type"},
		{"no content type", nil, `{"name":"x"}`, 400, "Content-Type"},
		{"empty", jsonCT, ``, 400, "required"},
		{"whitespace", jsonCT, "  \n", 400, "required"},
		{"malformed", jsonCT, `{"name":`, 400, "not valid JSON"},
		{"unknown field", jsonCT, `{"name":"x","admin":true}`, 400, `Unknown field "admin"`},
		{"wrong type", jsonCT, `{"name":"x","age":"old"}`, 400, `"age"`},
		{"trailing value", jsonCT, `{"name":"x"}{"name":"y"}`, 400, "single JSON value"},
		{"too large", jsonCT, `{"name":"` + strings.Repeat("a", 100) + `"}`, 400, "too large"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := do(r, "POST", "/b", tc.hdr, strings.NewReader(tc.body))
			if rec.Code != tc.status {
				t.Fatalf("status %d, want %d: %s", rec.Code, tc.status, rec.Body.String())
			}
			if tc.status == 400 && rec.Header().Get("Content-Type") != "application/problem+json" {
				t.Error("errors must be problem+json")
			}
			var p problem.Problem
			_ = json.Unmarshal(rec.Body.Bytes(), &p)
			if tc.contain != "" && !strings.Contains(rec.Body.String(), tc.contain) && !strings.Contains(p.Detail, tc.contain) {
				t.Errorf("body %s lacks %q", rec.Body.String(), tc.contain)
			}
		})
	}
}

func TestBindJSONDoesNotEchoValues(t *testing.T) {
	r := bindRouter(t, 1024)
	rec := do(r, "POST", "/b", map[string]string{"Content-Type": "application/json"},
		strings.NewReader(`{"name":"x","age":"hunter2-secret"}`))
	if rec.Code != 400 || strings.Contains(rec.Body.String(), "hunter2-secret") {
		t.Errorf("%d %s", rec.Code, rec.Body.String())
	}
}
