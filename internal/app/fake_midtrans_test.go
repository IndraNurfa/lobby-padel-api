package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeMidtrans imitates Snap's create call and the status and cancel API.
type fakeMidtrans struct {
	url string

	mu       sync.Mutex
	created  []obj             // bodies of the create calls
	statuses map[string]obj    // by order id; absent means not found
	cancels  []string          // order ids
	fail     int               // HTTP status of the next calls, 0 for success
	auth     map[string]string // Authorization header by path
	// gate, when set, keeps create calls waiting: one value on entered per
	// call, released by closing gate.
	gate, entered chan struct{}
}

func newFakeMidtrans(t *testing.T) *fakeMidtrans {
	f := &fakeMidtrans{statuses: map[string]obj{}, auth: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /snap/v1/transactions", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		gate, entered := f.gate, f.entered
		f.mu.Unlock()
		if gate != nil {
			entered <- struct{}{}
			<-gate
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.auth[r.URL.Path] = r.Header.Get("Authorization")
		if f.fail != 0 {
			w.WriteHeader(f.fail)
			_, _ = w.Write([]byte(`{"error_messages":["nope"]}`))
			return
		}
		body := obj{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.created = append(f.created, body)
		order, _ := body["transaction_details"].(obj)["order_id"].(string)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(obj{"token": "tok-" + order, "redirect_url": "https://pay.example.test/" + order})
	})
	mux.HandleFunc("/v2/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.fail != 0 {
			w.WriteHeader(f.fail)
			return
		}
		order, action, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v2/"), "/")
		st, known := f.statuses[order]
		if action == "cancel" {
			f.cancels = append(f.cancels, order)
		}
		switch {
		case !known:
			// The real API answers 200 with the code in the body.
			_ = json.NewEncoder(w).Encode(obj{"status_code": "404", "status_message": "Transaction doesn't exist."})
		case action == "cancel":
			_ = json.NewEncoder(w).Encode(obj{"status_code": "200", "transaction_status": "cancel", "order_id": order})
		default:
			_ = json.NewEncoder(w).Encode(st)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}

func (f *fakeMidtrans) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}
