# Learn PayLedger for software engineering interviews

This is a generated starter project. Run it, read the code, change it and validate it yourself before describing it as your own work. Do not memorize claims you cannot reproduce.

## Go learning order

1. Go syntax: packages, modules, functions, structs, slices, maps, pointers, errors and interfaces. Read `internal/ledger/service.go`.
2. JSON struct tags, `net/http`, HTTP methods/status codes and routing. Read `internal/httpapi/api.go`.
3. Goroutines, `sync.Mutex`, `sync.WaitGroup`, atomics, `context` and cancellation. Read worker/startup and concurrent tests.
4. SQL transaction isolation, constraints, integer money and idempotency. Read `schema.go`, `db.go` and service transaction.
5. Fault tolerance: transactional outbox, retry, leases, duplicate delivery and dead-letter handling. Read `worker.go`.
6. Tests: run `go test -race -v ./...`, break one invariant intentionally in a branch, observe tests fail, fix and commit.

## Questions you should be able to explain

- **What is idempotency?** Repeating the same logical operation does not repeat its effects. A stored response and request fingerprint prevent double charging inside this system.
- **Why is a unique constraint not enough by itself?** It prevents duplicate keys but does not by itself atomically couple payment, ledger, response and event writes or prevent conflicting parameters. The transaction ensures those changes are all-or-nothing.
- **Why not use floating point for money?** Binary floats cannot exactly represent many decimal fractions. Integer minor units avoid rounding drift in these operations.
- **Why does the ledger use two entries?** Each financial change is represented on both sides of an accounting equation; debit and credit totals should balance by currency.
- **What happens if two refund requests race?** They serialize in the demo transaction lock. Each reads the committed remaining amount, and requests exceeding it are rejected.
- **What if the server crashes after DB commit but before sending the HTTP response?** The client retries with the same key; the durable receipt returns the original response.
- **What if it crashes after sending a webhook but before recording delivery?** The lease expires and the worker can resend. The recipient must deduplicate using the stable event ID. It is not exactly-once delivery.
- **Why not Redis?** The SQL outbox makes event persistence atomic with payment writes. Redis is not required for this workload; a broker can be added later via a relay if throughput demands it.
- **What is your biggest scalability limitation?** One connection and coarse write lock serialize operations; use a pool and finer-grained locking after testing invariants. Do not pretend the current code is horizontally scalable at high throughput.
- **How do you know it works?** Race-detector tests, injected rollback failure, concurrent HTTP retries, concurrent refunds, tenant isolation, signed webhook retry tests, reconciliation and an actual HTTP benchmark. Cite the environment and counts accurately.
- **How did you use AI responsibly?** Explain which pieces were AI-generated, what you reviewed/modified, what tests you ran, and what problems you independently investigated. Don't claim human code reviews or production experience from this solo project.

## Suggested resume bullets (only after personal verification)

- Implemented a Go payment-processing sandbox with merchant-scoped APIs, integer-money double-entry accounting, and ACID transactions for payment/refund state and ledger updates.
- Designed idempotent request processing and a durable SQL webhook outbox with signed delivery, exponential retry, lease recovery, and dead-letter replay.
- Validated concurrent retries and refund invariants with automated tests and HTTP load testing; report personally reproduced throughput, p95 latency and reconciliation results.

Replace generic wording with your own measured results. Mention PostgreSQL only after running the Compose/CI verification. Add Go to your skills after you can explain and modify the code without relying solely on AI.

## Meaningful next contribution

Replace the simple SQL adapter with `database/sql` + pgx, introduce migrations, add a persistent consumer deduplication table, then implement separate merchant webhook configs. Add pagination, metrics histograms and a reconciliation report against a mock external provider. Review changes via a pull request and invite a peer to review. This gives you genuine project ownership, collaboration and engineering trade-off discussion.
