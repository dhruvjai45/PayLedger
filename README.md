# PayLedger

**A Go payment-processing and double-entry ledger sandbox.** Build reliable financial workflows, not a checkout clone. The system simulates payments and refunds and never collects card data or moves real money.

## What it does

- Merchant-scoped REST API with hashed bearer tokens, bounded request bodies and per-process rate limiting.
- Payment and partial/full refund processing with integer minor units (INR, USD, EUR).
- Idempotency records with canonical request fingerprints, exact response replay and conflict detection.
- ACID writes for payment/refund state, ledger journals, durable outbox events and idempotency receipts.
- Double-entry accounting, currency-separated balances and reconciliation checks.
- Background webhook delivery with HMAC-SHA256 signatures, exponential retry, claim leases, dead-letter status and manual replay.
- Responsive merchant console, structured logs, readiness endpoint and Prometheus-format process counters.
- PostgreSQL via Docker Compose; SQLite local fallback; tests, GitHub Actions, API specification and HTTP load-test scripts.

## Quick start (Windows / Docker Desktop)

1. Start Docker Desktop and make sure the Linux/WSL 2 engine is running.
2. Extract the archive. Open **PowerShell** in the `PayLedger` directory (the folder containing `compose.yaml`).
3. Run:

```powershell
Copy-Item .env.example .env
docker compose up --build -d
docker compose ps
docker compose logs -f app
```

Press Ctrl+C to stop following the logs; the containers stay running. Visit **http://localhost:8080**. The default demo token is `pl_demo_local_only_2027`. If you changed it in `.env`, enter the new token in the console. The token is seeded when the merchant is first created; changing it later requires resetting this disposable DB or explicitly rotating its hash (rotation is not implemented). The Compose port binds to loopback only. First build requires internet access for base images and Debian packages. PostgreSQL password should be URL-safe in this configuration.

### Verify on your laptop

```powershell
Invoke-RestMethod http://localhost:8080/health
python scripts/smoke.py
```

Use the default token or set `$env:DEMO_TOKEN` to your configured value before running scripts. The smoke script expects a fresh, healthy database without older failed deliveries. It writes actual simulated transactions. The default limit is 600 authenticated requests/minute. For large benchmarks, use a disposable database, set `RATE_LIMIT_PER_MINUTE=0`, recreate the app (`docker compose up -d --force-recreate app`), then:

```powershell
python scripts/benchmark.py --requests 1000 --workers 16
# optional heavier test (disposable database only):
python scripts/benchmark.py --requests 100000 --workers 32 --output benchmark-100k.json
```

Restore the rate limit afterwards. The benchmark measures actual HTTP payment-creation latency, not webhook completion. Inspect the result and check `/v1/reconciliation`. Measured local Docker/PostgreSQL results from 7 December 2026 are recorded in [verification notes](verification/README.md); they are not production capacity claims.

Stop without removing data: `docker compose down`. Reset **all** demo data: `docker compose down -v` (destructive).

### Native development (Linux / WSL Ubuntu)

Requires Go 1.23+, GCC, pkg-config, SQLite and PostgreSQL client development libraries. No third-party Go module downloads are necessary.

```bash
sudo apt-get install build-essential pkg-config libsqlite3-dev libpq-dev
# from repository root
go test -race ./...
go vet ./...
go run ./cmd/payledger
```

Default DB is `sqlite:payledger.db`; it persists across restarts. For an existing PostgreSQL instance, set `DATABASE_URL=postgres://...` with proper connection/TLS options. Native Windows without WSL is not the recommended development path because the DB adapter uses CGO.

## Demonstration walkthrough

1. Create a ₹1,000 payment (`100000` minor units). The balance rises and the event is queued.
2. Submit the exact same request again without changing the idempotency key. It returns the original payment; balance stays unchanged.
3. Change the amount but keep the key: the API returns `409 Conflict`.
4. Issue a ₹250 partial refund (`25000` minor units). Refund the remaining amount; the ledger balance becomes zero.
5. Create a new key and choose a failed provider outcome. A failed payment and event are recorded without ledger entries.
6. Observe webhook statuses and the reconciliation panel. Hit Refresh to update the UI.
7. To simulate an outage, set `DEMO_WEBHOOK_FAIL=true` in `.env`, recreate the app, and create a payment. After five unsuccessful attempts, the event becomes dead (refresh after roughly 20 seconds). Change it back to `false`, recreate the app, and use Replay. The event ID remains unchanged.

## API surface

| Method | Path | Purpose |
|---|---|---|
| GET | `/health` | Database readiness |
| GET | `/metrics` | Process counters |
| POST | `/v1/payments` | Simulate payment (idempotency key required) |
| GET | `/v1/payments` | Latest 100 merchant payments |
| GET | `/v1/payments/{id}` | Get merchant payment |
| POST | `/v1/payments/{id}/refunds` | Refund (idempotency key required) |
| GET | `/v1/balances` | Currency-separated balances |
| GET | `/v1/reconciliation` | Ledger / refund / event-count checks |
| GET | `/v1/events` | Latest 100 events |
| POST | `/v1/events/{id}/replay` | Requeue a dead event |
| POST | `/demo/webhook` | Local signed demo receiver |

`/v1/*` needs `Authorization: Bearer <token>`. POST payment/refund needs `Idempotency-Key`. For a repeated request with the same normalized parameters, the stored response is returned with `Idempotency-Replayed: true`; a different operation or parameters returns 409. Rejected validation and business conflicts are not stored. The mock provider failure is a recorded payment outcome, not an HTTP failure.

```bash
curl -X POST http://localhost:8080/v1/payments \
  -H 'Authorization: Bearer pl_demo_local_only_2027' \
  -H 'Idempotency-Key: example-001' \
  -H 'Content-Type: application/json' \
  -d '{"amount":100000,"currency":"INR","outcome":"succeed"}'
```

In PowerShell, use `curl.exe` or `Invoke-RestMethod` instead of Bash line continuation. See [API contract](docs/openapi.yaml), [architecture](docs/ARCHITECTURE.md), and [interview walkthrough](docs/INTERVIEW.md).

## Repository layout

```text
cmd/payledger/       server startup, demo webhook receiver, graceful shutdown
internal/db/        native SQLite/libpq SQL adapter, transaction boundary
internal/ledger/    schema, payment/refund, accounting, outbox worker and tests
internal/httpapi/   HTTP handlers, authentication, validation, rate limiting
web/                responsive static dashboard (HTML/CSS/JavaScript)
scripts/            smoke and measured load tests (Python standard library)
docs/               architecture, OpenAPI contract, learning guide
verification/       actual local test and benchmark evidence
.github/workflows/  Go CI, PostgreSQL test job and Docker build
```

## Verification evidence

On 7 December 2026, the Docker Compose stack was built and exercised locally on Docker Desktop with PostgreSQL 16. The Go race-test suite passed both in the image build and against the live PostgreSQL service; the 100-request HTTP smoke test, browser dashboard payment/refund flow, webhook dead-letter/replay flow, reconciliation, and 1,000- and 100,000-request PostgreSQL benchmarks all completed successfully. Exact commands and measured results are in [verification notes](verification/README.md). These are **local simulated results, not production throughput**; GitHub Actions itself was not run from this checkout.

## Scope and limitations

Educational sandbox, not a PCI-compliant or production payment processor. It uses a synchronous mock provider, a single DB connection per process and a coarse PostgreSQL transaction advisory lock for correctness (not high write throughput). The outbox is a SQL-backed durable queue instead of Redis/BullMQ; no additional broker is needed, and the event is atomically recorded with the transaction. The dashboard is dependency-free JavaScript instead of React. Webhook URL/secret are deployment-wide; the demo receiver's deduplication is in memory and does not guarantee exactly-once delivery. The worker is at-least-once within its bounded retry policy, so real consumers must persist deduplication IDs. No real card data, external payment network, distributed rate limiter, user management, auth rotation, settlement, fraud detection, full pagination, real-provider reconciliation or managed production deployments. No external provider exactly-once guarantees are claimed. Do not expose the default demo credentials or the sandbox directly to the internet.
