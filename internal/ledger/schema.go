package ledger

import "payledger/internal/db"

var schema = []string{
	`CREATE TABLE IF NOT EXISTS merchants (id TEXT PRIMARY KEY, token_hash TEXT NOT NULL UNIQUE)`,
	`CREATE TABLE IF NOT EXISTS payments (id TEXT PRIMARY KEY, merchant TEXT NOT NULL REFERENCES merchants(id), amount BIGINT NOT NULL CHECK(amount>0), currency TEXT NOT NULL, status TEXT NOT NULL CHECK(status IN ('succeeded','failed','partially_refunded','refunded')), refunded BIGINT NOT NULL DEFAULT 0 CHECK(refunded>=0 AND refunded<=amount), created BIGINT NOT NULL)`,
	`CREATE TABLE IF NOT EXISTS refunds (id TEXT PRIMARY KEY, payment_id TEXT NOT NULL REFERENCES payments(id), amount BIGINT NOT NULL CHECK(amount>0), created BIGINT NOT NULL)`,
	`CREATE TABLE IF NOT EXISTS journals (id TEXT PRIMARY KEY, merchant TEXT NOT NULL REFERENCES merchants(id), kind TEXT NOT NULL, ref_id TEXT NOT NULL, currency TEXT NOT NULL, created BIGINT NOT NULL, UNIQUE(kind,ref_id))`,
	`CREATE TABLE IF NOT EXISTS entries (journal_id TEXT NOT NULL REFERENCES journals(id), account TEXT NOT NULL, side TEXT NOT NULL CHECK(side IN ('debit','credit')), amount BIGINT NOT NULL CHECK(amount>0), PRIMARY KEY(journal_id,account,side))`,
	`CREATE TABLE IF NOT EXISTS idempotency (merchant TEXT NOT NULL REFERENCES merchants(id), idem_key TEXT NOT NULL, fingerprint TEXT NOT NULL, status INTEGER NOT NULL, response TEXT NOT NULL, PRIMARY KEY(merchant,idem_key))`,
	`CREATE TABLE IF NOT EXISTS events (id TEXT PRIMARY KEY, merchant TEXT NOT NULL REFERENCES merchants(id), kind TEXT NOT NULL, payload TEXT NOT NULL, status TEXT NOT NULL CHECK(status IN ('pending','processing','delivered','dead')), attempts INTEGER NOT NULL DEFAULT 0, available BIGINT NOT NULL, lease_token TEXT NOT NULL DEFAULT '', last_error TEXT NOT NULL DEFAULT '', created BIGINT NOT NULL)`,
	`CREATE INDEX IF NOT EXISTS idx_payments_merchant ON payments(merchant,created,id)`,
	`CREATE INDEX IF NOT EXISTS idx_events_due ON events(status,available)`,
	`CREATE INDEX IF NOT EXISTS idx_journal_merchant ON journals(merchant,currency)`,
	`CREATE INDEX IF NOT EXISTS idx_refunds_payment ON refunds(payment_id)`,
}

func Migrate(d *db.DB) error {
	return d.Within(func(t *db.Tx) error {
		for _, q := range schema {
			if e := t.Exec(q); e != nil {
				return e
			}
		}
		return nil
	})
}
