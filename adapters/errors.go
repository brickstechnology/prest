package adapters

import (
	"crypto/tls"
	"crypto/x509"
	"database/sql/driver"
	"errors"
	"net"
	"syscall"
)

// ErrRelationNotFound is returned when a statement targets a table or view
// that does not exist. MySQL error 1146 is wrapped with this sentinel.
// Postgres keeps its driver string ("pq: relation ... does not exist"); the
// CRUD handler treats both as HTTP 404.
var ErrRelationNotFound = errors.New("relation not found")

// ErrUnavailable marks a failure to reach the database (refused, reset, bad
// connection). Handlers answer 503 without the driver text.
var ErrUnavailable = errors.New("database unavailable")

// IsUnavailable reports connection-level failures from any engine: the
// sentinel, stdlib network errors (dial, DNS, dial timeouts), and
// driver.ErrBadConn, and TLS handshake failures (their text names the host the
// certificate was checked against). A bare context.DeadlineExceeded is not included: it is a
// slow statement, not an unreachable database.
func IsUnavailable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrUnavailable) || errors.Is(err, driver.ErrBadConn) || errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	var op *net.OpError
	if errors.As(err, &op) {
		return true
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return true
	}
	return isTLSError(err)
}

func isTLSError(err error) bool {
	var verify *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var hostname x509.HostnameError
	var authority x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	return errors.As(err, &verify) || errors.As(err, &record) ||
		errors.As(err, &hostname) || errors.As(err, &authority) || errors.As(err, &invalid)
}
