// Package db provides a deliberately small parameterized SQL adapter for the demo.
// It uses the native SQLite and PostgreSQL client libraries, not an ORM.
package db

/*
#cgo pkg-config: sqlite3 libpq
#include <sqlite3.h>
#include <libpq-fe.h>
#include <stdlib.h>
static int bind_text(sqlite3_stmt *s, int i, const char *v) {
 return sqlite3_bind_text(s,i,v,-1,SQLITE_TRANSIENT);
}
static PGresult *exec_params(PGconn *c, const char *q, int n, char **v) {
 return PQexecParams(c,q,n,NULL,(const char *const*)v,NULL,NULL,0);
}
*/
import "C"
import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"unsafe"
)

type DB struct {
	mu     sync.Mutex
	sqlite *C.sqlite3
	pg     *C.PGconn
}
type Tx struct{ d *DB }
type Rows [][]string

func Open(url string) (*DB, error) {
	d := &DB{}
	if strings.HasPrefix(url, "postgres://") || strings.HasPrefix(url, "postgresql://") {
		s := C.CString(url)
		defer C.free(unsafe.Pointer(s))
		d.pg = C.PQconnectdb(s)
		if d.pg == nil {
			return nil, errors.New("cannot allocate PostgreSQL connection")
		}
		if C.PQstatus(d.pg) != C.CONNECTION_OK {
			err := errors.New(C.GoString(C.PQerrorMessage(d.pg)))
			C.PQfinish(d.pg)
			return nil, err
		}
	} else {
		s := C.CString(strings.TrimPrefix(url, "sqlite:"))
		defer C.free(unsafe.Pointer(s))
		if C.sqlite3_open_v2(s, &d.sqlite, C.SQLITE_OPEN_READWRITE|C.SQLITE_OPEN_CREATE|C.SQLITE_OPEN_FULLMUTEX, nil) != C.SQLITE_OK {
			err := errors.New(C.GoString(C.sqlite3_errmsg(d.sqlite)))
			C.sqlite3_close(d.sqlite)
			return nil, err
		}
		C.sqlite3_busy_timeout(d.sqlite, 5000)
		for _, q := range []string{"PRAGMA foreign_keys=ON", "PRAGMA journal_mode=WAL", "PRAGMA synchronous=FULL"} {
			if _, err := d.run(q); err != nil {
				d.Close()
				return nil, err
			}
		}
	}
	return d, nil
}
func (d *DB) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pg != nil {
		C.PQfinish(d.pg)
		d.pg = nil
	}
	if d.sqlite != nil {
		C.sqlite3_close(d.sqlite)
		d.sqlite = nil
	}
}

// Within serializes short write transactions. PostgreSQL advisory lock also
// serializes writes from other PayLedger processes using the same database.
// This favors correctness over write throughput in this educational system.
func (d *DB) Within(fn func(*Tx) error) (err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	begin := "BEGIN IMMEDIATE"
	if d.pg != nil {
		begin = "BEGIN"
	}
	if _, err = d.run(begin); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = d.run("ROLLBACK")
		}
	}()
	if d.pg != nil {
		if _, err = d.run("SELECT pg_advisory_xact_lock(918273645)"); err != nil {
			return err
		}
	}
	if err = fn(&Tx{d}); err != nil {
		return err
	}
	_, err = d.run("COMMIT")
	committed = err == nil
	return err
}
func (d *DB) Query(q string, args ...any) (Rows, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.run(q, args...)
}
func (t *Tx) Query(q string, args ...any) (Rows, error) { return t.d.run(q, args...) }
func (t *Tx) Exec(q string, args ...any) error          { _, e := t.d.run(q, args...); return e }
func (d *DB) run(q string, args ...any) (Rows, error) {
	c := C.CString(q)
	defer C.free(unsafe.Pointer(c))
	if d.pg != nil {
		var ptr **C.char
		var arr []*C.char
		if len(args) > 0 {
			mem := C.malloc(C.size_t(len(args)) * C.size_t(unsafe.Sizeof(uintptr(0))))
			if mem == nil {
				return nil, errors.New("allocation failed")
			}
			defer C.free(mem)
			ptr = (**C.char)(mem)
			arr = unsafe.Slice(ptr, len(args))
			for i, a := range args {
				if a == nil {
					arr[i] = nil
					continue
				}
				arr[i] = C.CString(fmt.Sprint(a))
				defer C.free(unsafe.Pointer(arr[i]))
			}
		}
		r := C.exec_params(d.pg, c, C.int(len(args)), ptr)
		if r == nil {
			return nil, errors.New(C.GoString(C.PQerrorMessage(d.pg)))
		}
		defer C.PQclear(r)
		status := C.PQresultStatus(r)
		if status != C.PGRES_TUPLES_OK && status != C.PGRES_COMMAND_OK {
			return nil, errors.New(C.GoString(C.PQresultErrorMessage(r)))
		}
		out := Rows{}
		for i := C.int(0); i < C.PQntuples(r); i++ {
			row := []string{}
			for j := C.int(0); j < C.PQnfields(r); j++ {
				row = append(row, C.GoString(C.PQgetvalue(r, i, j)))
			}
			out = append(out, row)
		}
		return out, nil
	}
	if d.sqlite == nil {
		return nil, errors.New("database closed")
	}
	var st *C.sqlite3_stmt
	if C.sqlite3_prepare_v2(d.sqlite, c, -1, &st, nil) != C.SQLITE_OK {
		return nil, errors.New(C.GoString(C.sqlite3_errmsg(d.sqlite)))
	}
	defer C.sqlite3_finalize(st)
	if int(C.sqlite3_bind_parameter_count(st)) != len(args) {
		return nil, errors.New("wrong parameter count")
	}
	for i, a := range args {
		var rc C.int
		switch v := a.(type) {
		case nil:
			rc = C.sqlite3_bind_null(st, C.int(i+1))
		case int:
			rc = C.sqlite3_bind_int64(st, C.int(i+1), C.sqlite3_int64(v))
		case int64:
			rc = C.sqlite3_bind_int64(st, C.int(i+1), C.sqlite3_int64(v))
		default:
			s := C.CString(fmt.Sprint(a))
			rc = C.bind_text(st, C.int(i+1), s)
			C.free(unsafe.Pointer(s))
		}
		if rc != C.SQLITE_OK {
			return nil, errors.New(C.GoString(C.sqlite3_errmsg(d.sqlite)))
		}
	}
	out := Rows{}
	for {
		rc := C.sqlite3_step(st)
		if rc == C.SQLITE_DONE {
			return out, nil
		}
		if rc != C.SQLITE_ROW {
			return nil, errors.New(C.GoString(C.sqlite3_errmsg(d.sqlite)))
		}
		row := []string{}
		for j := C.int(0); j < C.sqlite3_column_count(st); j++ {
			p := C.sqlite3_column_text(st, j)
			if p == nil {
				row = append(row, "")
			} else {
				row = append(row, C.GoString((*C.char)(unsafe.Pointer(p))))
			}
		}
		out = append(out, row)
	}
}
