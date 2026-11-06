package controllers_test

import (
	"net/http"
	"testing"

	"github.com/prest/prest/v2/adapters/postgres"
	"github.com/prest/prest/v2/integration/helpers"
	"github.com/prest/prest/v2/integration/testutils"
)

// TestStatementTimeoutHTTP drives the statement-timeout answer through a
// deployed prestd. The prestd-samehost service runs with
// PREST_PG_STATEMENT_TIMEOUT=1 (see integration/postgres/docker-compose.yml);
// no other suite sends it a slow statement.
func TestStatementTimeoutHTTP(t *testing.T) {
	base := helpers.SameHostServerURL(t)

	// A view that takes 3 seconds to read, created for this test only.
	// Why: nothing in the shared schema is slow, and the table route is the
	// one that maps a cancelled statement to its HTTP status.
	db, err := postgres.DB(helpers.LoadTestConfig(t).Adapter)
	if err != nil {
		t.Fatalf("expected a test database connection, but got: %v", err)
	}
	if _, err := db.Exec(`CREATE OR REPLACE VIEW public.statement_timeout_probe AS SELECT 1 AS id FROM pg_sleep(3)`); err != nil {
		t.Fatalf("expected the probe view to be created, but got: %v", err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec(`DROP VIEW IF EXISTS public.statement_timeout_probe`); err != nil {
			t.Errorf("expected the probe view to be dropped, but got: %v", err)
		}
	})

	// Read a fast table through the same service.
	// Expected: 200, so the service is up and the 1s limit does not touch quick statements.
	testutils.DoRequest(t, base+"/main/public/test",
		nil, http.MethodGet, http.StatusOK, "StatementTimeoutFastRead")

	// Read the 3-second view; pg.statement_timeout on this service is 1 second.
	// Expected: 504 with the fixed body {"error":"statement timeout"}.
	// Why: Postgres cancels the statement (SQLSTATE 57014) and the controller
	// answers 504 instead of a 400 that carries driver text.
	testutils.DoRequest(t, base+"/main/public/statement_timeout_probe",
		nil, http.MethodGet, http.StatusGatewayTimeout, "StatementTimeoutSlowRead",
		`{"error":"statement timeout"}`)
}
