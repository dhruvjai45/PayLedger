package main

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"payledger/internal/db"
	"payledger/internal/httpapi"
	"payledger/internal/ledger"
	"strconv"
	"sync"
	"syscall"
	"time"
)

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "error", err)
		os.Exit(1)
	}
}
func run() error {
	if env("LOG_LEVEL", "info") == "debug" {
		slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug})))
	} else {
		slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	}
	d, e := db.Open(env("DATABASE_URL", "sqlite:payledger.db"))
	if e != nil {
		return e
	}
	defer d.Close()
	if e = ledger.Migrate(d); e != nil {
		return e
	}
	s := ledger.New(d)
	token := env("DEMO_TOKEN", "pl_demo_local_only_2027")
	if e = s.AddMerchant("merchant_demo", token); e != nil {
		return e
	}
	limit, e := strconv.Atoi(env("RATE_LIMIT_PER_MINUTE", "600"))
	if e != nil || limit < 0 {
		return fmt.Errorf("invalid rate limit")
	}
	port := env("PORT", "8080")
	secret := env("WEBHOOK_SECRET", "local_demo_webhook_secret")
	url := env("WEBHOOK_URL", "http://127.0.0.1:"+port+"/demo/webhook")
	w := ledger.NewWorker(s, url, secret)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	api := httpapi.New(s, limit)
	mux := http.NewServeMux()
	mux.Handle("/", api.Handler(http.FileServer(http.Dir(env("WEB_DIR", "web")))))
	var mu sync.Mutex
	seen := map[string]bool{}
	mux.HandleFunc("POST /demo/webhook", func(rw http.ResponseWriter, r *http.Request) {
		b, e := io.ReadAll(http.MaxBytesReader(rw, r.Body, 16384))
		ts := r.Header.Get("X-PayLedger-Timestamp")
		sig := r.Header.Get("X-PayLedger-Signature")
		t, te := strconv.ParseInt(ts, 10, 64)
		if e != nil || te != nil || t < time.Now().Unix()-300 || t > time.Now().Unix()+300 || !hmac.Equal([]byte(sig), []byte(ledger.Signature(secret, ts, string(b)))) {
			http.Error(rw, "invalid signature", 401)
			return
		}
		var ev struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(b, &ev) != nil || ev.ID == "" || ev.ID != r.Header.Get("X-PayLedger-Event") {
			http.Error(rw, "invalid event", 400)
			return
		}
		if env("DEMO_WEBHOOK_FAIL", "false") == "true" {
			http.Error(rw, "simulated outage", 503)
			return
		}
		mu.Lock()
		if !seen[ev.ID] {
			slog.Info("demo webhook received", "event", ev.ID)
			seen[ev.ID] = true
		}
		mu.Unlock()
		rw.WriteHeader(204)
	})
	srv := &http.Server{Addr: ":" + port, Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				for i := 0; i < 20 && ctx.Err() == nil; i++ {
					worked, err := w.RunOnce(ctx)
					if err != nil {
						slog.Error("worker", "error", err)
						break
					}
					if !worked {
						break
					}
				}
			}
		}
	}()
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(c)
	}()
	slog.Info("PayLedger sandbox listening", "port", port)
	e = srv.ListenAndServe()
	stop()
	wg.Wait()
	if e == http.ErrServerClosed {
		return nil
	}
	return e
}
