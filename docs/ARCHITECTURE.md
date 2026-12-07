# Architecture and engineering decisions

```mermaid
flowchart TD
  UI[Merchant console / API client] --> API[Go HTTP API]
  API --> S[Ledger service]
  S -->|Atomic SQL transaction| DB[(PostgreSQL / SQLite)]
  DB --- P[Payments and refunds]
  DB --- L[Journals and entries]
  DB --- I[Idempotency receipts]
  DB --- O[Durable event outbox]
  W[Go background worker] -->|Claim / lease / update| DB
  W -->|Signed HTTPS in real deployments| H[Webhook consumer]
  API --> M[Health / process metrics]
```

## Payment transaction

1. Validate integer amount, supported currency and mock outcome; authenticate and resolve merchant.
2. Normalize currency/default outcome, hash operation + canonical request body.
3. Start a short DB write transaction. Lock writes across PayLedger processes (SQLite `BEGIN IMMEDIATE`; PostgreSQL transaction-scoped advisory lock).
4. Check `(merchant, idempotency_key)`. Replay stored status/body if fingerprint matches; reject changed parameters.
5. Insert the payment, two equal/opposite ledger entries for successful payments, and the outbox event. Failed simulated payments have no financial entries.
6. Insert the idempotency receipt; commit once. A lost HTTP response after commit can be retried using the original key. A failure before commit rolls back everything.

The native adapter parameterizes every user-supplied SQL value; SQL identifiers in the service are fixed. It serializes one connection with a mutex and uses CGO/libpq and SQLite rather than a Go ORM/driver. This is a small educational adapter, not a general-purpose database driver; pooling, context-aware cancellation, reconnection and richer database errors are future improvements.

## Accounting model

| Event | Debit | Credit |
|---|---|---|
| Successful payment | Processor clearing | Merchant payable |
| Refund | Merchant payable | Processor clearing |

All amounts are positive integers in currency minor units. The balance report groups by currency and sums merchant-payable credits less debits. Never add different currencies. Each journal is posted atomically with exactly two equal/opposite entries. The schema enforces positivity and foreign keys; the application enforces balancing and reconciliation detects inconsistent data. Accounting assumes no fees, FX, settlement or chargebacks. Journal records are append-only through the API, not protected from privileged direct SQL edits.

A refund reads the payment's refundable amount inside the transaction. Competing refund requests cannot both consume the same remaining balance. States: `succeeded → partially_refunded → refunded`; `failed` cannot be refunded. The global write lock deliberately favors simple correctness over scaling. Next step: switch to pgx and a connection pool, use unique-key conflict handling and row-level locking on individual payment/idempotency records; prove correctness with multi-process tests before changing the strategy.

## Transactional outbox

The `events` table is committed with the financial changes. A polling worker claims one available event under a short transaction, increments attempts, assigns a unique lease token and a 30-second lease, then releases the database lock before making HTTP requests. Successful 2xx responses mark it delivered. Failures retry after 1, 2, 4 and 8 seconds; after five failed attempts it becomes dead. Leases expire after process death; stale workers cannot overwrite newer claims because completion compares lease tokens. An expired fifth claim is conservatively marked dead. Manual replay resets attempts but keeps the event ID.

Delivery can duplicate if the receiver processes a request before the sender records success. The consumer must deduplicate durable event IDs and verify timestamp and HMAC over `timestamp + '.' + exact raw body`. The local demo receiver validates signatures and a ±5-minute timestamp window; it only remembers processed IDs in RAM. There is no global event ordering guarantee. A real provider should have independent idempotency and reconciliation; never hold a SQL transaction open across a remote payment call.

## Reconciliation

- Detect any journal without two entries or whose debits/credits differ.
- Compare each payment's stored refund total with the sum of refund records.
- Verify the expected merchant-payable entry for each successful payment and refund; failed payments must not have a payment journal.
- Check total outbox event count against payments + refunds (coarse aggregate, not per-reference matching).

This is an internal consistency check, not reconciliation against a bank statement or external payment processor. The database is the source of truth for the demo.

## Data model

`merchants 1—N payments 1—N refunds`; `merchants 1—N journals 1—N entries`; `merchants 1—N events`; `merchants 1—N idempotency`. Journals identify the logical payment/refund with unique `(kind, ref_id)`. Key indexes support merchant payment lists, due event scans, merchant/currency journal lookups, and refund summation. The outbox payload includes a stable event ID. List endpoints are capped at 100 records.

## Security / operations

No card data. High-entropy bearer tokens are stored as SHA-256 hashes; demo credentials are public and unsuitable for real deployments. Request sizes are capped, JSON unknown fields rejected, IDs generated cryptographically, queries parameterized, dashboard uses textContent and CSP, and cross-merchant accesses return 404. Rate limiting is fixed-window, in-process, per merchant. Webhook destination is operator-configured, not user-controlled. Production would require TLS, secret rotation, secure key management, distributed limits, per-merchant webhook signing, durable consumer deduplication, stronger migrations/backups, tracing and service-level monitoring. `/metrics` exposes non-sensitive process counters, not a full monitoring stack. Request logging at `LOG_LEVEL=debug`; payment data/tokens are not logged intentionally. Startup runs idempotent schema DDL rather than a versioned migration tool. CI exists but is not evidence of successful remote deployment.
