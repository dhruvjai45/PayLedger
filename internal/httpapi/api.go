package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"payledger/internal/ledger"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type API struct {
	S                           *ledger.Service
	Limit                       int
	mu                          sync.Mutex
	counters                    map[string]window
	requests, failures, replays atomic.Int64
}
type window struct {
	start time.Time
	count int
}

func New(s *ledger.Service, limit int) *API {
	return &API{S: s, Limit: limit, counters: map[string]window{}}
}
func (a *API) Handler(static http.Handler) http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		if _, e := a.S.DB.Query("SELECT 1"); e != nil {
			write(w, 503, map[string]string{"status": "unavailable"})
			return
		}
		write(w, 200, map[string]string{"status": "ok"})
	})
	m.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		fmt.Fprintf(w, "# TYPE payledger_requests_total counter\npayledger_requests_total %d\n# TYPE payledger_errors_total counter\npayledger_errors_total %d\n# TYPE payledger_idempotent_replays_total counter\npayledger_idempotent_replays_total %d\n", a.requests.Load(), a.failures.Load(), a.replays.Load())
	})
	m.HandleFunc("POST /v1/payments", a.auth(func(w http.ResponseWriter, r *http.Request, m string) {
		var in ledger.PaymentInput
		if !decode(w, r, &in) {
			return
		}
		res, e := a.S.CreatePayment(m, r.Header.Get("Idempotency-Key"), in)
		a.result(w, res, e)
	}))
	m.HandleFunc("GET /v1/payments", a.auth(func(w http.ResponseWriter, r *http.Request, m string) {
		v, e := a.S.ListPayments(m)
		a.respond(w, v, e)
	}))
	m.HandleFunc("GET /v1/payments/{id}", a.auth(func(w http.ResponseWriter, r *http.Request, m string) {
		v, e := a.S.GetPayment(m, r.PathValue("id"))
		a.respond(w, v, e)
	}))
	m.HandleFunc("POST /v1/payments/{id}/refunds", a.auth(func(w http.ResponseWriter, r *http.Request, m string) {
		var in ledger.RefundInput
		if !decode(w, r, &in) {
			return
		}
		res, e := a.S.Refund(m, r.Header.Get("Idempotency-Key"), r.PathValue("id"), in)
		a.result(w, res, e)
	}))
	m.HandleFunc("GET /v1/balances", a.auth(func(w http.ResponseWriter, r *http.Request, m string) { v, e := a.S.Balances(m); a.respond(w, v, e) }))
	m.HandleFunc("GET /v1/reconciliation", a.auth(func(w http.ResponseWriter, r *http.Request, m string) { v, e := a.S.Reconcile(m); a.respond(w, v, e) }))
	m.HandleFunc("GET /v1/events", a.auth(func(w http.ResponseWriter, r *http.Request, m string) { v, e := a.S.ListEvents(m); a.respond(w, v, e) }))
	m.HandleFunc("POST /v1/events/{id}/replay", a.auth(func(w http.ResponseWriter, r *http.Request, m string) {
		e := a.S.ReplayEvent(m, r.PathValue("id"))
		a.respond(w, map[string]string{"status": "pending"}, e)
	}))
	if static != nil {
		m.Handle("/", static)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'")
		id := ledger.ID("req_")
		w.Header().Set("X-Request-ID", id)
		a.requests.Add(1)
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		defer func() {
			if sw.status >= 400 {
				a.failures.Add(1)
			}
			slog.Debug("request", "id", id, "method", r.Method, "path", r.URL.Path, "status", sw.status, "duration_ms", time.Since(start).Milliseconds())
		}()
		m.ServeHTTP(sw, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(s int) { w.status = s; w.ResponseWriter.WriteHeader(s) }
func (a *API) auth(fn func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Get("Authorization")
		if !strings.HasPrefix(h, "Bearer ") {
			failure(w, &ledger.Fault{Status: 401, Code: "unauthorized", Message: "Bearer token required"})
			return
		}
		m, e := a.S.Authenticate(strings.TrimPrefix(h, "Bearer "))
		if e != nil {
			failure(w, e)
			return
		}
		if !a.allow(m) {
			w.Header().Set("Retry-After", "60")
			failure(w, &ledger.Fault{Status: 429, Code: "rate_limited", Message: "Too many requests"})
			return
		}
		fn(w, r, m)
	}
}
func (a *API) allow(m string) bool {
	if a.Limit <= 0 {
		return true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	v := a.counters[m]
	now := time.Now()
	if now.Sub(v.start) >= time.Minute {
		v = window{start: now}
	}
	if v.count >= a.Limit {
		return false
	}
	v.count++
	a.counters[m] = v
	return true
}
func decode(w http.ResponseWriter, r *http.Request, out any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if e := d.Decode(out); e != nil {
		failure(w, &ledger.Fault{Status: 400, Code: "invalid_json", Message: "Invalid JSON body"})
		return false
	}
	if e := d.Decode(new(any)); e != io.EOF {
		failure(w, &ledger.Fault{Status: 400, Code: "invalid_json", Message: "Exactly one JSON object required"})
		return false
	}
	return true
}
func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func failure(w http.ResponseWriter, e error) {
	var f *ledger.Fault
	if errors.As(e, &f) {
		write(w, f.Status, map[string]any{"error": map[string]string{"code": f.Code, "message": f.Message}})
		return
	}
	slog.Error("request failed", "error", e)
	write(w, 500, map[string]any{"error": map[string]string{"code": "internal_error", "message": "Internal server error"}})
}
func (a *API) respond(w http.ResponseWriter, v any, e error) {
	if e != nil {
		failure(w, e)
		return
	}
	write(w, 200, v)
}
func (a *API) result(w http.ResponseWriter, res ledger.Result, e error) {
	if e != nil {
		failure(w, e)
		return
	}
	if res.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
		a.replays.Add(1)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(res.Status)
	_, _ = w.Write(res.Body)
}
