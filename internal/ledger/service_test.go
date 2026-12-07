package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"payledger/internal/db"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func setup(t *testing.T) (*Service, string) {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" || t.Name() == "TestWebhookRetryAndSignature" || t.Name() == "TestDeadLetterReplayAndLeaseRecovery" {
		url = "sqlite:" + filepath.Join(t.TempDir(), "test.db")
	}
	d, e := db.Open(url)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(d.Close)
	if e = Migrate(d); e != nil {
		t.Fatal(e)
	}
	s := New(d)
	m := ID("m_")
	if e = s.AddMerchant(m, ID("token_")); e != nil {
		t.Fatal(e)
	}
	return s, m
}
func pay(t *testing.T, s *Service, m, key string, amount int64) Payment {
	t.Helper()
	r, e := s.CreatePayment(m, key, PaymentInput{amount, "INR", "succeed"})
	if e != nil {
		t.Fatal(e)
	}
	var p Payment
	if e = json.Unmarshal(r.Body, &p); e != nil {
		t.Fatal(e)
	}
	return p
}
func code(t *testing.T, e error, want int) {
	t.Helper()
	var f *Fault
	if !errors.As(e, &f) || f.Status != want {
		t.Fatalf("expected %d got %v", want, e)
	}
}
func check(t *testing.T, s *Service, m string, expected int64) {
	t.Helper()
	b, e := s.Balances(m)
	if e != nil || len(b) != 1 || b[0].MerchantPayable != expected || b[0].Debits != b[0].Credits {
		t.Fatalf("balance %+v %v", b, e)
	}
	r, e := s.Reconcile(m)
	if e != nil || !r.Balanced {
		t.Fatalf("reconcile %+v %v", r, e)
	}
}
func TestPaymentAndRefund(t *testing.T) {
	s, m := setup(t)
	p := pay(t, s, m, "pay", 1000)
	check(t, s, m, 1000)
	r, e := s.Refund(m, "r1", p.ID, RefundInput{400})
	if e != nil {
		t.Fatal(e)
	}
	again, e := s.Refund(m, "r1", p.ID, RefundInput{400})
	if e != nil || !again.Replayed || string(r.Body) != string(again.Body) {
		t.Fatal("refund replay", e)
	}
	v, e := s.GetPayment(m, p.ID)
	if e != nil || v.Status != "partially_refunded" || v.Refunded != 400 {
		t.Fatal(v, e)
	}
	_, e = s.Refund(m, "r2", p.ID, RefundInput{600})
	if e != nil {
		t.Fatal(e)
	}
	v, _ = s.GetPayment(m, p.ID)
	if v.Status != "refunded" {
		t.Fatal(v)
	}
	_, e = s.Refund(m, "r3", p.ID, RefundInput{1})
	code(t, e, 409)
	check(t, s, m, 0)
}
func TestConcurrentIdempotency(t *testing.T) {
	s, m := setup(t)
	var wg sync.WaitGroup
	var created atomic.Int32
	ids := make(chan string, 100)
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, e := s.CreatePayment(m, "same", PaymentInput{999, "INR", ""})
			if e != nil {
				t.Error(e)
				return
			}
			if !r.Replayed {
				created.Add(1)
			}
			ids <- string(r.Body)
		}()
	}
	wg.Wait()
	close(ids)
	var first string
	for v := range ids {
		if first == "" {
			first = v
		}
		if first != v {
			t.Fatal("different response")
		}
	}
	if created.Load() != 1 {
		t.Fatal(created.Load())
	}
	p, e := s.ListPayments(m)
	if e != nil || len(p) != 1 {
		t.Fatal(p, e)
	}
	check(t, s, m, 999)
	_, e = s.CreatePayment(m, "same", PaymentInput{1000, "INR", ""})
	code(t, e, 409)
}
func TestConcurrentRefunds(t *testing.T) {
	s, m := setup(t)
	p := pay(t, s, m, "p", 1000)
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, e := s.Refund(m, fmt.Sprint(i), p.ID, RefundInput{100})
			if e == nil {
				ok.Add(1)
			} else {
				code(t, e, 409)
			}
		}(i)
	}
	wg.Wait()
	if ok.Load() != 10 {
		t.Fatal(ok.Load())
	}
	check(t, s, m, 0)
}
func TestTenantIsolation(t *testing.T) {
	s, m := setup(t)
	other := ID("m_")
	token := ID("t_")
	if e := s.AddMerchant(other, token); e != nil {
		t.Fatal(e)
	}
	p := pay(t, s, m, "same", 500)
	p2 := pay(t, s, other, "same", 500)
	if p.ID == p2.ID {
		t.Fatal("collision")
	}
	_, e := s.GetPayment(other, p.ID)
	code(t, e, 404)
	_, e = s.Refund(other, "r", p.ID, RefundInput{1})
	code(t, e, 404)
	id, e := s.Authenticate(token)
	if e != nil || id != other {
		t.Fatal(id, e)
	}
	_, e = s.Authenticate("wrong")
	code(t, e, 401)
}
func TestFailedPayment(t *testing.T) {
	s, m := setup(t)
	r, e := s.CreatePayment(m, "failed", PaymentInput{10, "USD", "fail"})
	if e != nil {
		t.Fatal(e)
	}
	var p Payment
	_ = json.Unmarshal(r.Body, &p)
	if p.Status != "failed" {
		t.Fatal(p)
	}
	b, e := s.Balances(m)
	if e != nil || len(b) != 0 {
		t.Fatal(b, e)
	}
	_, e = s.Refund(m, "r", p.ID, RefundInput{1})
	code(t, e, 409)
	rec, e := s.Reconcile(m)
	if e != nil || !rec.Balanced {
		t.Fatal(rec, e)
	}
}
func TestValidation(t *testing.T) {
	s, m := setup(t)
	for _, in := range []PaymentInput{{0, "INR", ""}, {-1, "INR", ""}, {1, "BAD", ""}, {1, "USD", "bad"}, {1000000001, "USD", ""}} {
		_, e := s.CreatePayment(m, "key", in)
		code(t, e, 400)
	}
	_, e := s.CreatePayment(m, "", PaymentInput{1, "USD", ""})
	code(t, e, 400)
	_, e = s.Refund(m, "r", "missing", RefundInput{1})
	code(t, e, 404)
}
func TestWebhookRetryAndSignature(t *testing.T) {
	s, m := setup(t)
	clock := time.Now()
	s.Now = func() time.Time { return clock }
	pay(t, s, m, "p", 50)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if r.Header.Get("X-PayLedger-Signature") != Signature("secret", r.Header.Get("X-PayLedger-Timestamp"), string(payload)) {
			t.Error("bad signature")
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
		} else {
			w.WriteHeader(204)
		}
	}))
	defer server.Close()
	w := NewWorker(s, server.URL, "secret")
	if worked, e := w.RunOnce(context.Background()); !worked || e != nil {
		t.Fatal(worked, e)
	}
	ev, _ := s.ListEvents(m)
	if ev[0].Status != "pending" || ev[0].Attempts != 1 {
		t.Fatal(ev)
	}
	clock = clock.Add(2 * time.Second)
	if worked, e := w.RunOnce(context.Background()); !worked || e != nil {
		t.Fatal(worked, e)
	}
	ev, _ = s.ListEvents(m)
	if ev[0].Status != "delivered" || ev[0].Attempts != 2 {
		t.Fatal(ev)
	}
}
func TestDeadLetterReplayAndLeaseRecovery(t *testing.T) {
	s, m := setup(t)
	clock := time.Now()
	s.Now = func() time.Time { return clock }
	pay(t, s, m, "p", 50)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer srv.Close()
	w := NewWorker(s, srv.URL, "secret")
	w.MaxAttempts = 2
	ev, e := w.claim()
	if e != nil || ev == nil {
		t.Fatal(ev, e)
	}
	clock = clock.Add(31 * time.Second)
	if worked, e := w.RunOnce(context.Background()); !worked || e != nil {
		t.Fatal(worked, e)
	}
	list, _ := s.ListEvents(m)
	if list[0].Status != "dead" {
		t.Fatal(list)
	}
	if e = s.ReplayEvent(m, ev.ID); e != nil {
		t.Fatal(e)
	}
	list, _ = s.ListEvents(m)
	if list[0].Status != "pending" || list[0].Attempts != 0 {
		t.Fatal(list)
	}
	e = s.ReplayEvent(m, ev.ID)
	code(t, e, 409)
}
func TestRollbackWhenOutboxFails(t *testing.T) {
	if os.Getenv("TEST_DATABASE_URL") != "" {
		t.Skip("destructive schema fault injection only on disposable SQLite")
	}
	s, m := setup(t)
	if _, e := s.DB.Query(`DROP TABLE events`); e != nil {
		t.Fatal(e)
	}
	_, e := s.CreatePayment(m, "p", PaymentInput{100, "INR", ""})
	if e == nil {
		t.Fatal("expected failure")
	}
	for _, table := range []string{"payments", "journals", "entries", "idempotency"} {
		r, e := s.DB.Query("SELECT COUNT(*) FROM " + table)
		if e != nil || r[0][0] != "0" {
			t.Fatal(table, r, e)
		}
	}
}
func TestPersistenceAcrossConnections(t *testing.T) {
	path := "sqlite:" + filepath.Join(t.TempDir(), "persist.db")
	d, e := db.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	if e = Migrate(d); e != nil {
		t.Fatal(e)
	}
	s := New(d)
	m := "m"
	_ = s.AddMerchant(m, "test-token-12345678")
	p := pay(t, s, m, "p", 123)
	d.Close()
	d, e = db.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer d.Close()
	s = New(d)
	r, e := s.CreatePayment(m, "p", PaymentInput{123, "INR", ""})
	if e != nil || !r.Replayed {
		t.Fatal(r, e)
	}
	v, e := s.GetPayment(m, p.ID)
	if e != nil || v.Amount != 123 {
		t.Fatal(v, e)
	}
	check(t, s, m, 123)
}
func TestReconcileDetectsCorruption(t *testing.T) {
	s, m := setup(t)
	p := pay(t, s, m, "p", 200)
	_, e := s.DB.Query(`UPDATE entries SET amount=100 WHERE side='credit' AND journal_id IN (SELECT id FROM journals WHERE ref_id=$1)`, p.ID)
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Reconcile(m)
	if e != nil || r.Balanced || r.UnbalancedJournals != 1 || r.JournalMismatches != 1 {
		t.Fatal(r, e)
	}
}

func TestConcurrentAcrossConnections(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		url = "sqlite:" + filepath.Join(t.TempDir(), "shared.db")
	}
	d1, e := db.Open(url)
	if e != nil {
		t.Fatal(e)
	}
	defer d1.Close()
	if e = Migrate(d1); e != nil {
		t.Fatal(e)
	}
	d2, e := db.Open(url)
	if e != nil {
		t.Fatal(e)
	}
	defer d2.Close()
	s1, s2 := New(d1), New(d2)
	m := ID("m_")
	if e = s1.AddMerchant(m, ID("token_")); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	var created atomic.Int32
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s := s1
			if i%2 == 1 {
				s = s2
			}
			r, e := s.CreatePayment(m, "shared-key", PaymentInput{100, "INR", ""})
			if e != nil {
				t.Error(e)
				return
			}
			if !r.Replayed {
				created.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if created.Load() != 1 {
		t.Fatal(created.Load())
	}
	check(t, s2, m, 100)
}
