package ledger

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"payledger/internal/db"
	"strconv"
	"time"
)

type Event struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Status    string `json:"status"`
	Attempts  int    `json:"attempts"`
	Available int64  `json:"available"`
	LastError string `json:"last_error"`
	Payload   string `json:"-"`
	Lease     string `json:"-"`
}

func (s *Service) ListEvents(m string) ([]Event, error) {
	rows, e := s.DB.Query(`SELECT id,kind,status,attempts,available,last_error FROM events WHERE merchant=$1 ORDER BY created DESC,id DESC LIMIT 100`, m)
	out := []Event{}
	for _, r := range rows {
		out = append(out, Event{ID: r[0], Kind: r[1], Status: r[2], Attempts: int(number(r[3])), Available: number(r[4]), LastError: r[5]})
	}
	return out, e
}

type Worker struct {
	Service     *Service
	URL, Secret string
	Client      *http.Client
	MaxAttempts int
	BaseDelay   time.Duration
	Lease       time.Duration
}

func NewWorker(s *Service, url, secret string) *Worker {
	return &Worker{s, url, secret, &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, 5, time.Second, 30 * time.Second}
}
func (w *Worker) claim() (ev *Event, err error) {
	now := w.Service.Now().UnixMilli()
	err = w.Service.DB.Within(func(t *db.Tx) error {
		// Expired claims are recoverable after a process crash. Exhausted ones become dead.
		if e := t.Exec(`UPDATE events SET status='dead',last_error='lease expired after final attempt',lease_token='' WHERE status='processing' AND available<=$1 AND attempts>=$2`, now, w.MaxAttempts); e != nil {
			return e
		}
		r, e := t.Query(`SELECT id,kind,payload,attempts FROM events WHERE (status='pending' OR status='processing') AND available<=$1 AND attempts<$2 ORDER BY available,id LIMIT 1`, now, w.MaxAttempts)
		if e != nil || len(r) == 0 {
			return e
		}
		v := r[0]
		ev = &Event{ID: v[0], Kind: v[1], Payload: v[2], Attempts: int(number(v[3])) + 1, Lease: ID("lease_")}
		return t.Exec(`UPDATE events SET status='processing',attempts=$1,available=$2,lease_token=$3 WHERE id=$4`, ev.Attempts, now+w.Lease.Milliseconds(), ev.Lease, ev.ID)
	})
	return
}
func Signature(secret, timestamp, payload string) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(timestamp + "." + payload))
	return hex.EncodeToString(h.Sum(nil))
}
func (w *Worker) RunOnce(ctx context.Context) (bool, error) {
	ev, e := w.claim()
	if e != nil || ev == nil {
		return false, e
	}
	ts := strconv.FormatInt(w.Service.Now().Unix(), 10)
	req, e := http.NewRequestWithContext(ctx, "POST", w.URL, bytes.NewBufferString(ev.Payload))
	if e == nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-PayLedger-Event", ev.ID)
		req.Header.Set("X-PayLedger-Timestamp", ts)
		req.Header.Set("X-PayLedger-Signature", Signature(w.Secret, ts, ev.Payload))
		resp, err := w.Client.Do(req)
		e = err
		if resp != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				e = fmt.Errorf("webhook HTTP %d", resp.StatusCode)
			}
		}
	}
	status, last := "delivered", ""
	due := w.Service.Now().UnixMilli()
	if e != nil {
		last = e.Error()
		if len(last) > 500 {
			last = last[:500]
		}
		status = "pending"
		if ev.Attempts >= w.MaxAttempts {
			status = "dead"
		} else {
			due += (w.BaseDelay * time.Duration(1<<min(ev.Attempts-1, 10))).Milliseconds()
		}
	}
	// Compare lease token so a stale worker cannot overwrite a newer claim.
	err := w.Service.DB.Within(func(t *db.Tx) error {
		return t.Exec(`UPDATE events SET status=$1,available=$2,last_error=$3,lease_token='' WHERE id=$4 AND lease_token=$5`, status, due, last, ev.ID, ev.Lease)
	})
	return true, err
}
func (s *Service) ReplayEvent(m, id string) error {
	return s.DB.Within(func(t *db.Tx) error {
		r, e := t.Query(`SELECT status FROM events WHERE merchant=$1 AND id=$2`, m, id)
		if e != nil {
			return e
		}
		if len(r) == 0 {
			return fault(404, "not_found", "Event not found")
		}
		if r[0][0] != "dead" {
			return fault(409, "not_dead", "Only dead events can be replayed")
		}
		return t.Exec(`UPDATE events SET status='pending',attempts=0,available=$1,last_error='',lease_token='' WHERE id=$2`, s.Now().UnixMilli(), id)
	})
}
