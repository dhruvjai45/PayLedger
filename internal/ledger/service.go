package ledger

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"payledger/internal/db"
	"strconv"
	"strings"
	"time"
)

type Service struct {
	DB  *db.DB
	Now func() time.Time
}

func New(d *db.DB) *Service { return &Service{DB: d, Now: time.Now} }

type Fault struct {
	Status  int
	Code    string
	Message string
}

func (f *Fault) Error() string       { return f.Message }
func fault(s int, c, m string) error { return &Fault{s, c, m} }

type Result struct {
	Status   int
	Body     []byte
	Replayed bool
}
type Payment struct {
	ID       string `json:"id"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	Status   string `json:"status"`
	Refunded int64  `json:"refunded"`
	Created  int64  `json:"created"`
}
type Refund struct {
	ID        string `json:"id"`
	PaymentID string `json:"payment_id"`
	Amount    int64  `json:"amount"`
	Created   int64  `json:"created"`
}
type PaymentInput struct {
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	Outcome  string `json:"outcome"`
}
type RefundInput struct {
	Amount int64 `json:"amount"`
}

func ID(prefix string) string {
	b := make([]byte, 16)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return prefix + hex.EncodeToString(b)
}
func hash(v string) string { h := sha256.Sum256([]byte(v)); return hex.EncodeToString(h[:]) }
func number(s string) int64 {
	v, e := strconv.ParseInt(s, 10, 64)
	if e != nil {
		panic("invalid database integer")
	}
	return v
}
func encode(v any) []byte {
	b, e := json.Marshal(v)
	if e != nil {
		panic(e)
	}
	return b
}
func (s *Service) AddMerchant(id, token string) error {
	if id == "" || len(token) < 16 {
		return errors.New("merchant ID and token (16+ chars) required")
	}
	return s.DB.Within(func(t *db.Tx) error {
		return t.Exec(`INSERT INTO merchants(id,token_hash) VALUES($1,$2) ON CONFLICT(id) DO NOTHING`, id, hash(token))
	})
}
func (s *Service) Authenticate(token string) (string, error) {
	if token == "" {
		return "", fault(401, "unauthorized", "Bearer token required")
	}
	r, e := s.DB.Query(`SELECT id FROM merchants WHERE token_hash=$1`, hash(token))
	if e != nil {
		return "", e
	}
	if len(r) != 1 {
		return "", fault(401, "unauthorized", "Invalid bearer token")
	}
	return r[0][0], nil
}
func (s *Service) idem(m, key, operation string, in any, fn func(*db.Tx) (int, any, error)) (res Result, err error) {
	if strings.TrimSpace(key) == "" || len(key) > 128 {
		return res, fault(400, "invalid_idempotency_key", "Idempotency-Key must be 1-128 characters")
	}
	fp := hash(operation + ":" + string(encode(in)))
	err = s.DB.Within(func(t *db.Tx) error {
		r, e := t.Query(`SELECT fingerprint,status,response FROM idempotency WHERE merchant=$1 AND idem_key=$2`, m, key)
		if e != nil {
			return e
		}
		if len(r) > 0 {
			if r[0][0] != fp {
				return fault(409, "idempotency_conflict", "Key was already used with different parameters")
			}
			res = Result{int(number(r[0][1])), []byte(r[0][2]), true}
			return nil
		}
		status, v, e := fn(t)
		if e != nil {
			return e
		}
		res = Result{status, encode(v), false}
		return t.Exec(`INSERT INTO idempotency(merchant,idem_key,fingerprint,status,response) VALUES($1,$2,$3,$4,$5)`, m, key, fp, status, string(res.Body))
	})
	return
}
func (s *Service) CreatePayment(m, key string, in PaymentInput) (Result, error) {
	in.Currency = strings.ToUpper(in.Currency)
	if in.Outcome == "" {
		in.Outcome = "succeed"
	}
	if in.Amount <= 0 || in.Amount > 1000000000 {
		return Result{}, fault(400, "invalid_amount", "Amount must be 1 to 1000000000 minor units")
	}
	if in.Currency != "INR" && in.Currency != "USD" && in.Currency != "EUR" {
		return Result{}, fault(400, "invalid_currency", "Supported currencies: INR, USD, EUR")
	}
	if in.Outcome != "succeed" && in.Outcome != "fail" {
		return Result{}, fault(400, "invalid_outcome", "Outcome must be succeed or fail")
	}
	return s.idem(m, key, "payment.create", in, func(t *db.Tx) (int, any, error) {
		p := Payment{ID: ID("pay_"), Amount: in.Amount, Currency: in.Currency, Status: "succeeded", Created: s.Now().UnixMilli()}
		if in.Outcome == "fail" {
			p.Status = "failed"
		}
		if e := t.Exec(`INSERT INTO payments(id,merchant,amount,currency,status,refunded,created) VALUES($1,$2,$3,$4,$5,$6,$7)`, p.ID, m, p.Amount, p.Currency, p.Status, p.Refunded, p.Created); e != nil {
			return 0, nil, e
		}
		if p.Status == "succeeded" {
			if e := post(t, m, "payment", p.ID, p.Currency, p.Amount, p.Created, "processor_clearing", "merchant_payable"); e != nil {
				return 0, nil, e
			}
		}
		if e := event(t, m, "payment."+p.Status, p, p.Created); e != nil {
			return 0, nil, e
		}
		return 201, p, nil
	})
}
func readPayment(r []string) Payment {
	return Payment{r[0], number(r[1]), r[2], r[3], number(r[4]), number(r[5])}
}

const paymentCols = `id,amount,currency,status,refunded,created`

func (s *Service) GetPayment(m, id string) (Payment, error) {
	r, e := s.DB.Query(`SELECT `+paymentCols+` FROM payments WHERE merchant=$1 AND id=$2`, m, id)
	if e != nil {
		return Payment{}, e
	}
	if len(r) == 0 {
		return Payment{}, fault(404, "not_found", "Payment not found")
	}
	return readPayment(r[0]), nil
}
func (s *Service) ListPayments(m string) ([]Payment, error) {
	r, e := s.DB.Query(`SELECT `+paymentCols+` FROM payments WHERE merchant=$1 ORDER BY created DESC,id DESC LIMIT 100`, m)
	out := []Payment{}
	for _, v := range r {
		out = append(out, readPayment(v))
	}
	return out, e
}
func (s *Service) Refund(m, key, id string, in RefundInput) (Result, error) {
	if in.Amount <= 0 || in.Amount > 1000000000 {
		return Result{}, fault(400, "invalid_amount", "Refund amount must be positive and within limits")
	}
	return s.idem(m, key, "payment.refund:"+id, in, func(t *db.Tx) (int, any, error) {
		rows, e := t.Query(`SELECT `+paymentCols+` FROM payments WHERE merchant=$1 AND id=$2`, m, id)
		if e != nil {
			return 0, nil, e
		}
		if len(rows) == 0 {
			return 0, nil, fault(404, "not_found", "Payment not found")
		}
		p := readPayment(rows[0])
		if p.Status == "failed" || in.Amount > p.Amount-p.Refunded {
			return 0, nil, fault(409, "refund_not_allowed", "Refund exceeds refundable balance or payment failed")
		}
		r := Refund{ID("ref_"), p.ID, in.Amount, s.Now().UnixMilli()}
		p.Refunded += in.Amount
		p.Status = "partially_refunded"
		if p.Refunded == p.Amount {
			p.Status = "refunded"
		}
		if e = t.Exec(`INSERT INTO refunds(id,payment_id,amount,created) VALUES($1,$2,$3,$4)`, r.ID, p.ID, r.Amount, r.Created); e != nil {
			return 0, nil, e
		}
		if e = t.Exec(`UPDATE payments SET refunded=$1,status=$2 WHERE id=$3`, p.Refunded, p.Status, p.ID); e != nil {
			return 0, nil, e
		}
		if e = post(t, m, "refund", r.ID, p.Currency, r.Amount, r.Created, "merchant_payable", "processor_clearing"); e != nil {
			return 0, nil, e
		}
		if e = event(t, m, "refund.succeeded", r, r.Created); e != nil {
			return 0, nil, e
		}
		return 201, r, nil
	})
}
func post(t *db.Tx, m, kind, ref, currency string, amount, now int64, debit, credit string) error {
	id := ID("jnl_")
	if e := t.Exec(`INSERT INTO journals(id,merchant,kind,ref_id,currency,created) VALUES($1,$2,$3,$4,$5,$6)`, id, m, kind, ref, currency, now); e != nil {
		return e
	}
	for _, v := range []struct{ account, side string }{{debit, "debit"}, {credit, "credit"}} {
		if e := t.Exec(`INSERT INTO entries(journal_id,account,side,amount) VALUES($1,$2,$3,$4)`, id, v.account, v.side, amount); e != nil {
			return e
		}
	}
	return nil
}
func event(t *db.Tx, m, kind string, data any, now int64) error {
	id := ID("evt_")
	payload := encode(map[string]any{"id": id, "type": kind, "data": data, "created": now})
	return t.Exec(`INSERT INTO events(id,merchant,kind,payload,status,available,created) VALUES($1,$2,$3,$4,'pending',$5,$6)`, id, m, kind, string(payload), now, now)
}

type Balance struct {
	Currency        string `json:"currency"`
	Debits          int64  `json:"debits"`
	Credits         int64  `json:"credits"`
	MerchantPayable int64  `json:"merchant_payable"`
}

func (s *Service) Balances(m string) ([]Balance, error) {
	r, e := s.DB.Query(`SELECT j.currency, SUM(CASE WHEN e.side='debit' THEN e.amount ELSE 0 END), SUM(CASE WHEN e.side='credit' THEN e.amount ELSE 0 END), SUM(CASE WHEN e.account='merchant_payable' AND e.side='credit' THEN e.amount WHEN e.account='merchant_payable' AND e.side='debit' THEN -e.amount ELSE 0 END) FROM journals j JOIN entries e ON e.journal_id=j.id WHERE j.merchant=$1 GROUP BY j.currency ORDER BY j.currency`, m)
	out := []Balance{}
	for _, v := range r {
		out = append(out, Balance{v[0], number(v[1]), number(v[2]), number(v[3])})
	}
	return out, e
}

type Reconciliation struct {
	Balanced           bool  `json:"balanced"`
	UnbalancedJournals int64 `json:"unbalanced_journals"`
	RefundMismatches   int64 `json:"refund_mismatches"`
	JournalMismatches  int64 `json:"journal_mismatches"`
	MissingEvents      int64 `json:"missing_events"`
}

func (s *Service) Reconcile(m string) (out Reconciliation, err error) {
	err = s.DB.Within(func(t *db.Tx) error {
		queries := []string{
			`SELECT COUNT(*) FROM (SELECT j.id FROM journals j LEFT JOIN entries e ON e.journal_id=j.id WHERE j.merchant=$1 GROUP BY j.id HAVING COUNT(e.journal_id)<>2 OR COALESCE(SUM(CASE WHEN e.side='debit' THEN e.amount WHEN e.side='credit' THEN -e.amount ELSE 0 END),0)<>0) x`,
			`SELECT COUNT(*) FROM payments p WHERE p.merchant=$1 AND p.refunded<>(SELECT COALESCE(SUM(r.amount),0) FROM refunds r WHERE r.payment_id=p.id)`,
			`SELECT COUNT(*) FROM (SELECT p.id FROM payments p WHERE p.merchant=$1 AND ((p.status='failed' AND EXISTS(SELECT 1 FROM journals j WHERE j.kind='payment' AND j.ref_id=p.id)) OR (p.status<>'failed' AND NOT EXISTS(SELECT 1 FROM journals j JOIN entries e ON e.journal_id=j.id WHERE j.kind='payment' AND j.ref_id=p.id AND j.currency=p.currency AND e.account='merchant_payable' AND e.side='credit' AND e.amount=p.amount))) UNION ALL SELECT r.id FROM refunds r JOIN payments p ON p.id=r.payment_id WHERE p.merchant=$1 AND NOT EXISTS(SELECT 1 FROM journals j JOIN entries e ON e.journal_id=j.id WHERE j.kind='refund' AND j.ref_id=r.id AND j.currency=p.currency AND e.account='merchant_payable' AND e.side='debit' AND e.amount=r.amount)) x`,
			`SELECT CASE WHEN (SELECT COUNT(*) FROM events WHERE merchant=$1)=(SELECT COUNT(*) FROM payments WHERE merchant=$1)+(SELECT COUNT(*) FROM refunds r JOIN payments p ON p.id=r.payment_id WHERE p.merchant=$1) THEN 0 ELSE 1 END`,
		}
		vals := []*int64{&out.UnbalancedJournals, &out.RefundMismatches, &out.JournalMismatches, &out.MissingEvents}
		for i, q := range queries {
			r, e := t.Query(q, m)
			if e != nil {
				return fmt.Errorf("reconcile %d: %w", i, e)
			}
			*vals[i] = number(r[0][0])
		}
		out.Balanced = out.UnbalancedJournals+out.RefundMismatches+out.JournalMismatches+out.MissingEvents == 0
		return nil
	})
	return
}
