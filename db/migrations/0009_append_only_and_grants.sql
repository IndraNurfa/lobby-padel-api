-- +goose Up
-- +goose StatementBegin
CREATE FUNCTION forbid_modification() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'table % is append-only (% not allowed)', TG_TABLE_NAME, TG_OP
    USING ERRCODE = 'restrict_violation';
END
$$;
-- +goose StatementEnd

CREATE TRIGGER audit_log_append_only         BEFORE UPDATE OR DELETE ON audit_log         FOR EACH ROW EXECUTE FUNCTION forbid_modification();
CREATE TRIGGER ledger_entries_append_only    BEFORE UPDATE OR DELETE ON ledger_entries    FOR EACH ROW EXECUTE FUNCTION forbid_modification();
CREATE TRIGGER payment_history_append_only   BEFORE UPDATE OR DELETE ON payment_history   FOR EACH ROW EXECUTE FUNCTION forbid_modification();
CREATE TRIGGER booking_history_append_only   BEFORE UPDATE OR DELETE ON booking_history   FOR EACH ROW EXECUTE FUNCTION forbid_modification();
CREATE TRIGGER audit_log_no_truncate         BEFORE TRUNCATE ON audit_log                 FOR EACH STATEMENT EXECUTE FUNCTION forbid_modification();
CREATE TRIGGER ledger_entries_no_truncate    BEFORE TRUNCATE ON ledger_entries            FOR EACH STATEMENT EXECUTE FUNCTION forbid_modification();
CREATE TRIGGER payment_history_no_truncate   BEFORE TRUNCATE ON payment_history           FOR EACH STATEMENT EXECUTE FUNCTION forbid_modification();
CREATE TRIGGER booking_history_no_truncate   BEFORE TRUNCATE ON booking_history           FOR EACH STATEMENT EXECUTE FUNCTION forbid_modification();

-- Explicit, least-privilege grants. The app role gets no DDL and no TRUNCATE.
-- Append-only tables: INSERT and SELECT only.
GRANT SELECT, INSERT ON audit_log, ledger_entries, payment_history, booking_history TO lobby_app;
-- Mutable tables without deletes (rows are kept for history).
GRANT SELECT, INSERT, UPDATE ON venues, venue_hours, court_types, courts, court_blocks,
  users, bookings, payments, refunds, email_deliveries TO lobby_app;
-- Raw webhooks: only the processed marker may change.
GRANT SELECT, INSERT ON payment_events TO lobby_app;
GRANT UPDATE (processed_at, outcome) ON payment_events TO lobby_app;
-- Tables with expiry or purge jobs.
GRANT SELECT, INSERT, UPDATE, DELETE ON sessions, refresh_tokens, court_claims,
  outbox_events, idempotency_keys TO lobby_app;
GRANT SELECT, INSERT, DELETE ON system_events TO lobby_app;
-- The schema version table, so the API can verify it at start.
GRANT SELECT ON goose_db_version TO lobby_app, lobby_readonly;

GRANT SELECT ON ALL TABLES IN SCHEMA public TO lobby_readonly;
-- Future tables are readable by the operator role only; the app role must be
-- granted explicitly in the migration that adds the table.
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT ON TABLES TO lobby_readonly;

-- +goose Down
DROP TRIGGER audit_log_append_only ON audit_log;
DROP TRIGGER ledger_entries_append_only ON ledger_entries;
DROP TRIGGER payment_history_append_only ON payment_history;
DROP TRIGGER booking_history_append_only ON booking_history;
DROP TRIGGER audit_log_no_truncate ON audit_log;
DROP TRIGGER ledger_entries_no_truncate ON ledger_entries;
DROP TRIGGER payment_history_no_truncate ON payment_history;
DROP TRIGGER booking_history_no_truncate ON booking_history;
DROP FUNCTION forbid_modification();
