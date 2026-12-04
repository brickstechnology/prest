package controllers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"

	"github.com/prest/prest/v2/adapters"
	"github.com/stretchr/testify/require"
)

func TestJsonError(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	jsonError(rec, "something failed", http.StatusTeapot)

	require.Equal(t, http.StatusTeapot, rec.Code)
	require.Equal(t, `{"error":"something failed"}`+"\n", rec.Body.String())
}

// A message carrying a double quote used to be interpolated straight into the
// body, producing JSON a client cannot parse. Escaping keeps the body valid
// whatever the message contains.
func TestJSONError_EscapesMessage(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	jsonError(rec, `invalid value for parameter "slug"`, http.StatusBadRequest)

	require.Equal(t, http.StatusBadRequest, rec.Code)

	var body struct {
		Error string `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), "body must be valid JSON")
	require.Equal(t, `invalid value for parameter "slug"`, body.Error)
}

// dialError is what database/sql surfaces when the server refuses a
// connection; its text carries host:port, which must not reach clients.
func dialError() error {
	return &net.OpError{Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.ParseIP("10.0.0.5"), Port: 5432}, Err: syscall.ECONNREFUSED}
}

func requireNoAddressLeak(t *testing.T, body string) {
	t.Helper()
	for _, s := range []string{"10.0.0.5", "5432", "dial"} {
		require.NotContains(t, body, s)
	}
}

// publicError hides connection details and gives the outage its status; other errors pass through.
func TestPublicError(t *testing.T) {
	t.Parallel()

	status, msg := publicError(fmt.Errorf("select: %w", dialError()))
	require.Equal(t, http.StatusServiceUnavailable, status)
	require.Equal(t, "database unavailable", msg)

	status, msg = publicError(errors.New("bad column"))
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "bad column", msg)
}

// sqlStateError is a test double for a driver error that reports its
// SQLSTATE. statusFor reads the code through interface{ SQLState() string },
// so the double exercises the same path a lib/pq or pgx error does without
// importing a driver into a driving adapter.
type sqlStateError struct {
	code    string
	message string
}

func (e *sqlStateError) Error() string    { return "pq: " + e.message }
func (e *sqlStateError) SQLState() string { return e.code }

// sensitiveDriverError is a driver error whose text carries what a client must not
// read: the database's host, port, user, name and a server file path.
func sensitiveDriverError(code string) error {
	return fmt.Errorf("query: %w", &sqlStateError{
		code: code,
		message: `password authentication failed for user "prest_admin"; ` +
			`no pg_hba.conf entry for host "10.0.0.5", user "prest_admin", database "tenant_42"; ` +
			`could not open file "/var/lib/postgresql/data/base/16384": 10.0.0.5:5432`,
	})
}

func requireNoSensitiveInfo(t *testing.T, name, body string) {
	t.Helper()
	for _, s := range []string{"10.0.0.5", "5432", "prest_admin", "tenant_42", "/var/lib", "pg_hba", "dial"} {
		require.NotContains(t, body, s, name)
	}
}

// statusFor sorts Postgres errors by SQLSTATE class: a class saying the
// database cannot serve pREST, or failed inside, answers a fixed message and a
// 5xx; a class describing the caller's statement keeps its text and its 4xx.
func TestStatusFor_SQLStateClass(t *testing.T) {
	t.Parallel()

	// keep: the body is the driver's own text, which names only what the
	// caller sent.
	const keep = ""
	for _, tc := range []struct {
		name   string
		err    error
		status int
		msg    string
	}{
		{"08 connection exception", sensitiveDriverError("08006"), http.StatusServiceUnavailable, unavailableMsg},
		{"28P01 login refused is not 400", sensitiveDriverError("28P01"), http.StatusServiceUnavailable, unavailableMsg},
		{"28000 no pg_hba entry", sensitiveDriverError("28000"), http.StatusServiceUnavailable, unavailableMsg},
		{"3D000 database does not exist", sensitiveDriverError("3D000"), http.StatusServiceUnavailable, unavailableMsg},
		{"53300 too many connections", sensitiveDriverError("53300"), http.StatusServiceUnavailable, unavailableMsg},
		{"57P01 admin shutdown", sensitiveDriverError("57P01"), http.StatusServiceUnavailable, unavailableMsg},
		{"58P01 undefined file", sensitiveDriverError("58P01"), http.StatusInternalServerError, internalMsg},
		{"XX000 internal error", sensitiveDriverError("XX000"), http.StatusInternalServerError, internalMsg},
		{"F0000 config file error", sensitiveDriverError("F0000"), http.StatusInternalServerError, internalMsg},
		// 57014 keeps its existing mapping; its status is another change's.
		{"57014 query canceled", &sqlStateError{code: "57014", message: "canceling statement due to statement timeout"},
			http.StatusBadRequest, keep},
		{"42P01 undefined table", &sqlStateError{code: "42P01", message: `relation "public.users" does not exist`},
			http.StatusNotFound, keep},
		{"42703 undefined column", &sqlStateError{code: "42703", message: `column "nope" does not exist`},
			http.StatusBadRequest, keep},
		{"42501 insufficient privilege", &sqlStateError{code: "42501", message: "permission denied for table users"},
			http.StatusBadRequest, keep},
		{"22P02 invalid text representation", &sqlStateError{code: "22P02", message: `invalid input syntax for type integer: "x"`},
			http.StatusBadRequest, keep},
		{"23505 unique violation", &sqlStateError{code: "23505", message: `duplicate key value violates unique constraint "users_pkey"`},
			http.StatusBadRequest, keep},
	} {
		want := tc.msg
		if want == keep {
			want = tc.err.Error()
		}
		status, msg := statusFor(tc.err, "public", "users")
		require.Equal(t, tc.status, status, tc.name)
		require.Equal(t, want, msg, tc.name)
		if status >= http.StatusInternalServerError {
			rec := httptest.NewRecorder()
			writeStatementError(rec, tc.err, "public", "users", "nf: ", "br: ")
			require.Equal(t, tc.status, rec.Code, tc.name)
			requireNoSensitiveInfo(t, tc.name, rec.Body.String())
		}
	}
}

// Go's own errors (database/sql state, file paths, JSON encoding) are not the
// database describing the caller's statement, so their text is replaced.
func TestStatusFor_InternalError(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		err  error
	}{
		{"database closed", fmt.Errorf("query: %w", errors.New("sql: database is closed"))},
		{"conn done", fmt.Errorf("query: %w", sql.ErrConnDone)},
		{"path error", fmt.Errorf("stat queries path: %w", &fs.PathError{Op: "stat", Path: "/var/lib/prest/queries", Err: fs.ErrNotExist})},
		{"json", fmt.Errorf("encode: %w", &json.UnsupportedValueError{Str: "NaN"})},
	} {
		status, msg := statusFor(tc.err, "public", "users")
		require.Equal(t, http.StatusInternalServerError, status, tc.name)
		require.Equal(t, internalMsg, msg, tc.name)
		requireNoSensitiveInfo(t, tc.name, msg)
	}

	// A lookup that found nothing is not internal.
	status, _ := statusFor(fmt.Errorf("query not found: %w", sql.ErrNoRows), "", "")
	require.Equal(t, http.StatusBadRequest, status)
}

func TestStatusFor(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		err    error
		status int
		msg    string
	}{
		{"nil", nil, http.StatusOK, ""},
		{"sentinel unavailable", adapters.ErrUnavailable, http.StatusServiceUnavailable, "database unavailable"},
		{"wrapped unavailable", fmt.Errorf("query: %w", adapters.ErrUnavailable), http.StatusServiceUnavailable, "database unavailable"},
		{"net op error", dialError(), http.StatusServiceUnavailable, "database unavailable"},
		{"relation sentinel", fmt.Errorf("x: %w", adapters.ErrRelationNotFound), http.StatusNotFound, "x: relation not found"},
		{"pq relation", errors.New(`pq: relation "public.users" does not exist`), http.StatusNotFound, `pq: relation "public.users" does not exist`},
		{"plain", errors.New("syntax error"), http.StatusBadRequest, "syntax error"},
	} {
		status, msg := statusFor(tc.err, "public", "users")
		require.Equal(t, tc.status, status, tc.name)
		require.Equal(t, tc.msg, msg, tc.name)
	}
}
