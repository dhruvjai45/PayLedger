# Verification record

## Local Docker/PostgreSQL run — 7 December 2026

Executed on Windows with Docker Desktop 4.101.0 / Docker Engine 29.10.1 (Linux WSL 2 backend), using the repository's Compose stack and PostgreSQL 16.16. The service was reached over loopback at `http://127.0.0.1:8080`. No external payment provider or real money was involved.

| Check | Actual result |
|---|---|
| Compose build | Passed; image build ran `CGO_ENABLED=1 go test -race ./...` and compiled the production binary. |
| Go checks | `go vet ./...` passed. A second `go test -race -count=1 -v ./...` against live PostgreSQL passed: HTTP API tests, payment/refund, validation, tenant isolation, failed-payment, concurrent idempotency, 20 concurrent refunds, webhook retry/signature, dead-letter replay/lease recovery, persistence, reconciliation-corruption detection, and 40 operations across two PostgreSQL connections. The SQLite-only destructive rollback test was intentionally skipped for the shared PostgreSQL database and passed during the image's SQLite test run. |
| HTTP smoke | Passed: 100 concurrent requests with one created payment and 99 idempotent replays; changed-payload conflict; partial-refund replay; over-refund rejection; balanced reconciliation; delivered local webhooks. |
| Dashboard | Browser check passed: online health, payment creation, ₹400 partial refund, balance/table updates, balanced integrity display, and webhook status display. |
| Webhook recovery | Passed: with `DEMO_WEBHOOK_FAIL=true`, a new event reached `dead` after five local HTTP 503 attempts; after restoring normal delivery, manual replay returned it to `delivered` with one recovery attempt. Reconciliation stayed balanced throughout. |
| Final reconciliation | `{"balanced":true,"unbalanced_journals":0,"refund_mismatches":0,"journal_mismatches":0,"missing_events":0}` after the benchmark and after restoring the normal app configuration. |

## Measured PostgreSQL HTTP benchmarks

Rate limiting was temporarily set to `0` only for these disposable local runs, then restored to `600` requests/minute. Each request used a unique idempotency key and executed a real HTTP payment creation with durable PostgreSQL writes. The worker was active; these results do not measure webhook completion throughput or production network latency.

| Run | Requests / workers | Success / failures | Elapsed | Throughput | p50 | p95 |
|---|---:|---:|---:|---:|---:|---:|
| `benchmark-postgres-1000.json` | 1,000 / 16 | 1,000 / 0 | 7.600 s | 131.58 req/s | 121.898 ms | 148.536 ms |
| `benchmark-postgres-100k.json` | 100,000 / 32 | 100,000 / 0 | 790.820 s | 126.45 req/s | 246.562 ms | 323.942 ms |

The machine-specific JSON reports are retained beside this file as `benchmark-postgres-1000.json` and `benchmark-postgres-100k.json`. Existing SQLite artifacts in this directory are historical results from a different environment and are not substituted for these PostgreSQL measurements. GitHub Actions was not triggered from this local checkout, so remote CI is not claimed as verified.
