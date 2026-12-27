package payment

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ProviderConfig is how to reach Midtrans.
type ProviderConfig struct {
	ServerKey    string // authorises API calls
	SignatureKey string // signs notifications
	SnapURL      string // Snap: creating a payment page
	APIURL       string // Core API: status and cancel
}

// enabledPayments are the methods offered (D-044); cards are left out. The
// identifiers still have to be checked against the sandbox.
var enabledPayments = []string{"bca_va", "bni_va", "bri_va", "permata_va", "cimb_va", "echannel",
	"other_qris", "gopay", "shopeepay"}

const providerTimeout = 10 * time.Second

// midtrans is the client. Errors never carry the server key.
type midtrans struct {
	cfg  ProviderConfig
	http *http.Client
}

func newMidtrans(cfg ProviderConfig) midtrans {
	cfg.SnapURL, cfg.APIURL = strings.TrimRight(cfg.SnapURL, "/"), strings.TrimRight(cfg.APIURL, "/")
	return midtrans{cfg, &http.Client{Timeout: providerTimeout}}
}

func (m midtrans) do(ctx context.Context, method, url string, body, out any) (int, error) {
	var in io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, fmt.Errorf("midtrans: request: %w", err)
		}
		in = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, in)
	if err != nil {
		return 0, fmt.Errorf("midtrans: request: %w", err)
	}
	req.SetBasicAuth(m.cfg.ServerKey, "")
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := m.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("midtrans: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return resp.StatusCode, fmt.Errorf("midtrans: response: %w", err)
	}
	if resp.StatusCode >= 500 {
		return resp.StatusCode, fmt.Errorf("midtrans: status %d", resp.StatusCode)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return resp.StatusCode, fmt.Errorf("midtrans: status %d: unreadable body", resp.StatusCode)
	}
	return resp.StatusCode, nil
}

// create opens a Snap payment page. Only the order id and the amount are sent:
// no personal data.
func (m midtrans) create(ctx context.Context, order string, amount int64, e Expiry, finishURL string) (token, redirect string, err error) {
	body := map[string]any{
		"transaction_details": map[string]any{"order_id": order, "gross_amount": amount},
		"expiry":              map[string]any{"start_time": e.StartTime, "unit": "minutes", "duration": e.Minutes},
		"page_expiry":         map[string]any{"unit": "minutes", "duration": e.PageMinutes},
		"enabled_payments":    enabledPayments,
		"callbacks":           map[string]any{"finish": finishURL},
	}
	var out struct {
		Token       string   `json:"token"`
		RedirectURL string   `json:"redirect_url"`
		Errors      []string `json:"error_messages"`
	}
	code, err := m.do(ctx, http.MethodPost, m.cfg.SnapURL+"/snap/v1/transactions", body, &out)
	if err != nil {
		return "", "", err
	}
	if code != http.StatusCreated || out.Token == "" {
		return "", "", fmt.Errorf("midtrans: create: status %d: %s", code, strings.Join(out.Errors, "; "))
	}
	return out.Token, out.RedirectURL, nil
}

// status asks for the current state of an order. found is false when the
// player never chose a payment method, so no transaction exists.
func (m midtrans) status(ctx context.Context, order string) (n Notification, found bool, err error) {
	if _, err := m.do(ctx, http.MethodGet, m.cfg.APIURL+"/v2/"+order+"/status", nil, &n); err != nil {
		return n, false, err
	}
	switch {
	case n.StatusCode == "404":
		return n, false, nil
	case n.TransactionStatus == "" || n.OrderID != order:
		return n, false, fmt.Errorf("midtrans: status: code %s", n.StatusCode)
	}
	return n, true, nil
}

// cancel stops a pending transaction. One that does not exist (404) or can no
// longer change (407 expired, 412 final) counts as done.
func (m midtrans) cancel(ctx context.Context, order string) error {
	var out struct {
		StatusCode string `json:"status_code"`
	}
	if _, err := m.do(ctx, http.MethodPost, m.cfg.APIURL+"/v2/"+order+"/cancel", nil, &out); err != nil {
		return err
	}
	switch out.StatusCode {
	case "200", "404", "407", "412":
		return nil
	}
	return fmt.Errorf("midtrans: cancel: code %s", out.StatusCode)
}
