package controllers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"

	"github.com/prest/prest/v2/adapters"
	"github.com/prest/prest/v2/internal/logsafe"
)

var (
	ErrUserNotFound            = errors.New(unf)
	ErrUnknownEncryptAlgorithm = errors.New("unknown encrypt algorithm")
	ErrAuthDialectMissing      = errors.New("auth: no SQL dialect configured")
	jsonErrorMsg               = `{"error":"%s"}`
)

const (
	unf = "user not found"
	// unavailableMsg replaces driver text on connection failures, which
	// carries the database host:port.
	unavailableMsg = "database unavailable"
	// internalMsg replaces the text of a failure inside the server or the
	// database that the caller cannot act on and should not read.
	internalMsg = "internal server error"
)

// jsonError writes message as a JSON error body.
//
// The message is escaped rather than interpolated raw: a message containing a
// double quote — or any control character — would otherwise emit a body that is
// not valid JSON, which clients cannot parse to discover what went wrong.
func jsonError(writer http.ResponseWriter, message string, status int) {
	encoded, err := json.Marshal(message)
	if err != nil {
		// Marshalling a string is not expected to fail; fall back to a fixed,
		// certainly-valid body rather than emitting an unchecked one.
		http.Error(writer, fmt.Sprintf(jsonErrorMsg, "request failed"), status)
		return
	}
	http.Error(writer, fmt.Sprintf(`{"error":%s}`, encoded), status)
}

// statusFor is the one place that decides what a client is told about a
// failed statement: an HTTP status and a public message.
//
// Driver text that names the server (host, port, user, file path) never
// reaches the body. Postgres errors are sorted by SQLSTATE class: a class
// that says the database cannot serve pREST (08 connection, 28 login refused,
// 3D catalog missing, 53 resources, 57 operator, except 57014) is 503 with
// unavailableMsg, as a dial failure already is; 58 system, F0 config and XX
// internal are 500 with internalMsg. Every other class (22 data, 23 constraint,
// 42 syntax or access, 57014 cancelled, ...) describes the caller's own
// statement and keeps its text. database/sql's own errors and file errors are
// internal too. Errors from pREST itself or from another engine keep today's
// mapping: a missing relation is 404, anything else 400 with the text.
func statusFor(err error, schema, table string) (int, string) {
	switch {
	case err == nil:
		return http.StatusOK, ""
	case adapters.IsUnavailable(err):
		return http.StatusServiceUnavailable, unavailableMsg
	}
	if class, ok := sqlStateClass(err); ok {
		switch class {
		case "08", "28", "3D", "53", "57":
			return http.StatusServiceUnavailable, unavailableMsg
		case "58", "F0", "XX":
			return http.StatusInternalServerError, internalMsg
		}
	}
	if isInternalError(err) {
		return http.StatusInternalServerError, internalMsg
	}
	if isRelationNotFound(err, schema, table) {
		return http.StatusNotFound, err.Error()
	}
	return http.StatusBadRequest, err.Error()
}

// sqlStateClass returns the two-character SQLSTATE class of a driver error
// that reports one (lib/pq's *pq.Error does). 57014, a cancelled statement,
// reports no class here: it is the caller's statement running long, not the
// database refusing to serve, so it keeps its text.
func sqlStateClass(err error) (string, bool) {
	var coded interface{ SQLState() string }
	if !errors.As(err, &coded) {
		return "", false
	}
	code := coded.SQLState()
	if len(code) != 5 || code == sqlStateQueryCanceled {
		return "", false
	}
	return code[:2], true
}

const sqlStateQueryCanceled = "57014"

// isInternalError reports errors whose text is the Go runtime's or the server's
// rather than the database's account of the caller's statement: database/sql
// state ("sql: database is closed"), file system errors (they carry paths) and
// JSON encoding of a result. sql.ErrNoRows is a lookup that found nothing,
// not an internal failure.
func isInternalError(err error) bool {
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	if errors.Is(err, sql.ErrConnDone) || errors.Is(err, sql.ErrTxDone) {
		return true
	}
	var pathErr *fs.PathError
	var marshalerErr *json.MarshalerError
	var unsupportedType *json.UnsupportedTypeError
	var unsupportedValue *json.UnsupportedValueError
	if errors.As(err, &pathErr) || errors.As(err, &marshalerErr) ||
		errors.As(err, &unsupportedType) || errors.As(err, &unsupportedValue) {
		return true
	}
	root := err
	for next := errors.Unwrap(root); next != nil; next = errors.Unwrap(root) {
		root = next
	}
	return strings.HasPrefix(root.Error(), "sql: ")
}

// publicError returns the status and client-safe message for err, logging the
// redacted cause when the message replaces it.
func publicError(err error) (status int, msg string) {
	status, msg = statusFor(err, "", "")
	if status >= http.StatusInternalServerError {
		slog.Error(msg, "err", logsafe.Error(err))
	}
	return status, msg
}

// writeStatementError answers a failed statement using statusFor. The
// prefixes keep each endpoint's existing 404/400 messages; a 5xx never carries
// one and logs the redacted cause instead.
func writeStatementError(w http.ResponseWriter, err error, schema, table, notFoundPrefix, badRequestPrefix string) {
	status, msg := statusFor(err, schema, table)
	switch {
	case status >= http.StatusInternalServerError:
		slog.Error(msg, "err", logsafe.Error(err))
	case status == http.StatusNotFound:
		msg = notFoundPrefix + msg
	default:
		msg = badRequestPrefix + msg
	}
	jsonError(w, msg, status)
}

// writeInternalError answers 500 for a failure of the server's own (signing a
// token, encoding a body) without its text, logging the redacted cause.
func writeInternalError(w http.ResponseWriter, err error) {
	slog.Error(internalMsg, "err", logsafe.Error(err))
	jsonError(w, internalMsg, http.StatusInternalServerError)
}
