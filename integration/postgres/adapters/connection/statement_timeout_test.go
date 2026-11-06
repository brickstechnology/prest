package connection_test

import (
	"errors"
	"testing"
	"time"

	"github.com/prest/prest/v2/adapters/postgres"
	"github.com/prest/prest/v2/integration/helpers"
)

// TestStatementTimeout opens a pooled connection with pg.statement_timeout set
// and checks that Postgres, not the client, cancels a long statement.
func TestStatementTimeout(t *testing.T) {
	cfg := *helpers.LoadTestConfig(t)
	cfg.Adapter = nil

	// pg.statement_timeout is 1 second and the statement sleeps for 3.
	// Expected: Postgres cancels it with SQLSTATE 57014 (query_canceled) after about 1s.
	// Why: the timeout is sent as a startup parameter, so every pooled connection enforces it.
	cfg.PGStatementTimeout = 1
	pg := postgres.New(&cfg)
	if err := postgres.Connect(pg); err != nil {
		t.Fatalf("expected the adapter to connect, but got: %v", err)
	}
	t.Cleanup(func() { postgres.Close(pg) })
	db, err := postgres.DB(pg)
	if err != nil {
		t.Fatalf("expected a pooled connection, but got: %v", err)
	}

	start := time.Now()
	_, err = db.Exec(`SELECT pg_sleep(3)`)
	elapsed := time.Since(start)

	var pgErr interface{ SQLState() string }
	if !errors.As(err, &pgErr) || pgErr.SQLState() != "57014" {
		t.Fatalf("expected SQLSTATE 57014, got: %v", err)
	}
	if elapsed >= 2500*time.Millisecond {
		t.Fatalf("expected the statement to be cancelled well before 3s, took %v", elapsed)
	}

	// The same pool, after the cancelled statement.
	// Expected: a fast statement still succeeds, so the cancel did not poison the connection.
	var one int
	if err := db.QueryRow(`SELECT 1`).Scan(&one); err != nil || one != 1 {
		t.Fatalf("expected SELECT 1 to succeed after a timeout, got %d, %v", one, err)
	}
}

// TestStatementTimeoutDisabled shows the default (0) leaves statements alone.
func TestStatementTimeoutDisabled(t *testing.T) {
	cfg := *helpers.LoadTestConfig(t)
	cfg.Adapter = nil

	// pg.statement_timeout is 0 (off) and the statement sleeps for 1.2s.
	// Expected: it completes without error.
	// Why: 0 must mean "no limit", not "cancel immediately".
	cfg.PGStatementTimeout = 0
	pg := postgres.New(&cfg)
	if err := postgres.Connect(pg); err != nil {
		t.Fatalf("expected the adapter to connect, but got: %v", err)
	}
	t.Cleanup(func() { postgres.Close(pg) })
	db, err := postgres.DB(pg)
	if err != nil {
		t.Fatalf("expected a pooled connection, but got: %v", err)
	}
	if _, err := db.Exec(`SELECT pg_sleep(1.2)`); err != nil {
		t.Fatalf("expected no timeout when pg.statement_timeout is 0, got: %v", err)
	}
}
