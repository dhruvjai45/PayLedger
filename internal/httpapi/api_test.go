package httpapi

import (
	"net/http/httptest"
	"path/filepath"
	"payledger/internal/db"
	"payledger/internal/ledger"
	"strings"
	"testing"
)

func TestAPI(t *testing.T) {
	d, e := db.Open("sqlite:" + filepath.Join(t.TempDir(), "test.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer d.Close()
	if e = ledger.Migrate(d); e != nil {
		t.Fatal(e)
	}
	s := ledger.New(d)
	token := "test-token-12345678"
	if e = s.AddMerchant("m", token); e != nil {
		t.Fatal(e)
	}
	h := New(s, 5).Handler(nil)
	req := func(method, path, body, auth, key string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s got %d expected %d: %s", method, path, w.Code, want, w.Body.String())
		}
		return w
	}
	req("GET", "/health", "", "", "", 200)
	req("GET", "/v1/payments", "", "", "", 401)
	req("GET", "/v1/payments", "", "wrong", "", 401)
	req("POST", "/v1/payments", `{"amount":100,"currency":"INR","unknown":true}`, token, "a", 400)
	body := `{"amount":100,"currency":"INR"}`
	r := req("POST", "/v1/payments", body, token, "a", 201)
	r2 := req("POST", "/v1/payments", body, token, "a", 201)
	if r2.Header().Get("Idempotency-Replayed") != "true" || r.Body.String() != r2.Body.String() {
		t.Fatal("replay header/body")
	}
	req("POST", "/v1/payments", `{"amount":101,"currency":"INR"}`, token, "a", 409)
	req("GET", "/v1/reconciliation", "", token, "", 200)
	req("GET", "/v1/payments", "", token, "", 429)
	req("GET", "/metrics", "", "", "", 200)
}
