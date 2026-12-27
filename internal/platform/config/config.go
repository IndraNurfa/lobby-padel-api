// Package config loads and validates process configuration from the
// environment. Loading fails closed: a missing or malformed required value
// is an error, no secret has a default, and all problems are reported at once.
package config

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// Role is the process role that is loading configuration.
type Role string

const (
	RoleAPI       Role = "api"
	RoleWorker    Role = "worker"
	RoleScheduler Role = "scheduler"
	RoleMigrate   Role = "migrate"
	RoleCLI       Role = "cli"
	// RoleMail is `cli email-test`: the SMTP settings and nothing else.
	RoleMail Role = "mail"
)

// Env is the deployment environment.
type Env string

const (
	EnvDevelopment Env = "development"
	EnvTest        Env = "test"
	EnvStaging     Env = "staging"
	EnvProduction  Env = "production"
)

const (
	minJWTKeyBytes  = 32
	phoneKeyBytes   = 32 // AES-256
	minHMACKeyBytes = 32
)

// Keyring is a set of keys by id with one active key.
type Keyring struct {
	Keys     map[string][]byte
	ActiveID string
}

// Config is the validated configuration. Fields not needed by the role that
// loaded it are left at their zero value.
type Config struct {
	Role Role
	Env  Env

	HTTPAddr    string
	MetricsAddr string // internal port for /metrics, never behind the ingress
	LogLevel    string

	DatabaseURL        Secret
	MigrateDatabaseURL Secret
	RedisURL           Secret

	JWT               Keyring
	TokenHMAC         Keyring // exactly one key
	PhoneEnc          Keyring // key ids are 1 to 255 (one byte on the wire)
	MidtransKey       Secret
	MidtransSignature Secret // verifies notifications
	MidtransClientKey string
	MidtransBase      string // Snap
	MidtransAPI       string // status and cancel

	SMTPHost string
	SMTPPort int
	SMTPUser string
	SMTPPass Secret
	SMTPFrom string
	// EmailDevAllowlist limits recipients outside production (lower-cased).
	EmailDevAllowlist []string

	WebBaseURL     string
	OTLPEndpoint   string
	SwaggerEnabled bool
	TrustedProxies []netip.Prefix
}

// Load reads configuration for a role using getenv (os.Getenv in production,
// a map lookup in tests). All validation errors are returned together.
func Load(role Role, getenv func(string) string) (*Config, error) {
	l := &loader{get: getenv}
	c := &Config{Role: role}

	switch role {
	case RoleAPI, RoleWorker, RoleScheduler, RoleMigrate, RoleCLI, RoleMail:
	default:
		return nil, fmt.Errorf("config: unknown role %q", role)
	}

	c.Env = Env(l.oneOf("APP_ENV", true, "", string(EnvDevelopment), string(EnvTest), string(EnvStaging), string(EnvProduction)))
	c.LogLevel = l.oneOf("LOG_LEVEL", false, "info", "debug", "info", "warn", "error")

	if role == RoleMigrate {
		c.MigrateDatabaseURL = l.urlSecret("MIGRATE_DATABASE_URL", "postgres", "postgresql")
		return c, l.err()
	}

	if role == RoleMail {
		l.mail(c)
		c.WebBaseURL = l.httpURL("WEB_BASE_URL", false, "http://localhost:3000")
		return c, l.err()
	}

	c.HTTPAddr = l.str("HTTP_ADDR", false, ":8080")
	c.MetricsAddr = l.str("METRICS_ADDR", false, ":9090")
	c.DatabaseURL = l.urlSecret("DATABASE_URL", "postgres", "postgresql")
	c.RedisURL = l.urlSecret("REDIS_URL", "redis", "rediss")
	c.JWT = l.keyring("JWT_KEYS", "JWT_ACTIVE_KID", minJWTKeyBytes, false)
	c.TokenHMAC = l.singleKey("TOKEN_HMAC_KEY", "TOKEN_HMAC_KID", minHMACKeyBytes)
	c.PhoneEnc = l.keyring("PHONE_ENC_KEYS", "PHONE_ENC_ACTIVE_KID", phoneKeyBytes, true)

	c.MidtransKey = NewSecret(l.str("MIDTRANS_SERVER_KEY", true, ""))
	// Accounts from before 28 October 2026 sign with the server key.
	c.MidtransSignature = NewSecret(l.str("MIDTRANS_SIGNATURE_KEY", false, c.MidtransKey.Reveal()))
	c.MidtransClientKey = l.str("MIDTRANS_CLIENT_KEY", true, "")
	c.MidtransBase = l.httpURL("MIDTRANS_BASE_URL", false, "https://app.sandbox.midtrans.com")
	c.MidtransAPI = l.httpURL("MIDTRANS_API_URL", false, "https://api.sandbox.midtrans.com")

	l.mail(c)

	c.WebBaseURL = l.httpURL("WEB_BASE_URL", true, "")
	c.OTLPEndpoint = l.str("OTEL_EXPORTER_OTLP_ENDPOINT", false, "")
	c.TrustedProxies = l.cidrs("TRUSTED_PROXIES")

	swagger := l.boolean("SWAGGER_ENABLED", false)
	c.SwaggerEnabled = swagger && c.Env != EnvProduction // forced off in production

	return c, l.err()
}

// loader accumulates errors so every problem is reported in one pass.
type loader struct {
	get  func(string) string
	errs []error
}

func (l *loader) fail(name, format string, args ...any) {
	l.errs = append(l.errs, fmt.Errorf("%s: %s", name, fmt.Sprintf(format, args...)))
}

func (l *loader) err() error {
	if len(l.errs) == 0 {
		return nil
	}
	return fmt.Errorf("invalid configuration: %w", errors.Join(l.errs...))
}

func (l *loader) str(name string, required bool, def string) string {
	v := strings.TrimSpace(l.get(name))
	if v == "" {
		if required {
			l.fail(name, "required")
		}
		return def
	}
	return v
}

func (l *loader) oneOf(name string, required bool, def string, allowed ...string) string {
	v := l.str(name, required, def)
	if v == "" {
		return v
	}
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	l.fail(name, "must be one of %s", strings.Join(allowed, ", "))
	return def
}

func (l *loader) boolean(name string, def bool) bool {
	v := strings.TrimSpace(l.get(name))
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		l.fail(name, "must be a boolean")
		return def
	}
	return b
}

func (l *loader) port(name string) int {
	v := l.str(name, true, "")
	if v == "" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 65535 {
		l.fail(name, "must be a port number between 1 and 65535")
		return 0
	}
	return n
}

func (l *loader) urlSecret(name string, schemes ...string) Secret {
	v := l.str(name, true, "")
	if v == "" {
		return Secret{}
	}
	u, err := url.Parse(v)
	if err != nil || u.Host == "" || !contains(schemes, u.Scheme) {
		// The value is deliberately not echoed: it may embed credentials.
		l.fail(name, "must be a URL with scheme %s and a host", strings.Join(schemes, " or "))
		return Secret{}
	}
	return NewSecret(v)
}

func (l *loader) httpURL(name string, required bool, def string) string {
	v := l.str(name, required, def)
	if v == "" {
		return v
	}
	u, err := url.Parse(v)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		l.fail(name, "must be an http or https URL")
		return def
	}
	return strings.TrimRight(v, "/")
}

func (l *loader) cidrs(name string) []netip.Prefix {
	v := strings.TrimSpace(l.get(name))
	if v == "" {
		return nil
	}
	var out []netip.Prefix
	for _, part := range strings.Split(v, ",") {
		p, err := netip.ParsePrefix(strings.TrimSpace(part))
		if err != nil {
			l.fail(name, "contains an invalid CIDR")
			return nil
		}
		out = append(out, p)
	}
	return out
}

// mail reads the SMTP settings and the development allow-list.
func (l *loader) mail(c *Config) {
	c.SMTPHost = l.str("SMTP_HOST", true, "")
	c.SMTPPort = l.port("SMTP_PORT")
	if c.SMTPPort == 465 {
		l.fail("SMTP_PORT", "465 is not supported, use 587 (STARTTLS)")
	}
	c.SMTPUser = l.str("SMTP_USERNAME", true, "")
	c.SMTPPass = NewSecret(l.str("SMTP_PASSWORD", true, ""))
	c.SMTPFrom = l.str("SMTP_FROM", true, "")
	c.EmailDevAllowlist = l.emails("EMAIL_DEV_ALLOWLIST")
}

// emails parses a comma-separated list of plain addresses. Values are never
// echoed: they are personal data.
func (l *loader) emails(name string) []string {
	var out []string
	for _, part := range strings.Split(l.get(name), ",") {
		if part = strings.ToLower(strings.TrimSpace(part)); part == "" {
			continue
		}
		a, err := mail.ParseAddress(part)
		if err != nil || a.Address != part {
			l.fail(name, "contains an invalid address")
			return nil
		}
		out = append(out, part)
	}
	return out
}

// keyring parses a JSON object of kid to base64 key. When byteIDs is true the
// ids must be integers 1 to 255 and keys must be exactly minBytes long;
// otherwise keys must be at least minBytes long.
func (l *loader) keyring(keysName, activeName string, minBytes int, byteIDs bool) Keyring {
	raw := l.str(keysName, true, "")
	active := l.str(activeName, true, "")
	if raw == "" || active == "" {
		return Keyring{}
	}
	var enc map[string]string
	if err := json.Unmarshal([]byte(raw), &enc); err != nil || len(enc) == 0 {
		l.fail(keysName, "must be a non-empty JSON object mapping key id to base64 key")
		return Keyring{}
	}
	keys := make(map[string][]byte, len(enc))
	ok := true
	for kid, b64 := range enc {
		if byteIDs {
			if n, err := strconv.Atoi(kid); err != nil || n < 1 || n > 255 {
				l.fail(keysName, "key id %q must be an integer from 1 to 255", kid)
				ok = false
				continue
			}
		}
		k, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			l.fail(keysName, "key %q is not valid base64", kid)
			ok = false
			continue
		}
		if (byteIDs && len(k) != minBytes) || (!byteIDs && len(k) < minBytes) {
			l.fail(keysName, "key %q must be %s%d bytes", kid, atLeast(byteIDs), minBytes)
			ok = false
			continue
		}
		keys[kid] = k
	}
	if _, found := keys[active]; ok && !found {
		l.fail(activeName, "key id %q is not in %s", active, keysName)
		ok = false
	}
	if !ok {
		return Keyring{}
	}
	return Keyring{Keys: keys, ActiveID: active}
}

func atLeast(exact bool) string {
	if exact {
		return ""
	}
	return "at least "
}

func (l *loader) singleKey(keyName, kidName string, minBytes int) Keyring {
	b64 := l.str(keyName, true, "")
	kid := l.str(kidName, true, "")
	if b64 == "" || kid == "" {
		return Keyring{}
	}
	k, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		l.fail(keyName, "is not valid base64")
		return Keyring{}
	}
	if len(k) < minBytes {
		l.fail(keyName, "must be at least %d bytes", minBytes)
		return Keyring{}
	}
	return Keyring{Keys: map[string][]byte{kid: k}, ActiveID: kid}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
