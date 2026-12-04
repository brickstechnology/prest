package controllers_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/prest/prest/v2/integration/helpers"
	"github.com/prest/prest/v2/integration/testutils"
)

// missingDatabase is served by prestd (pg.allowed_databases in
// integration/postgres/docker-compose.yml) but does not exist on the Postgres
// host, so every request through it fails inside the database with SQLSTATE
// 3D000 (invalid_catalog_name).
const missingDatabase = "missing-db"

func TestPublicErrors_DatabaseErrorHidesSensitiveInfo(t *testing.T) {
	base := helpers.ServerURL(t)

	// What: read, list and write through a served database that does not exist.
	// Expected outcome: 503 whose body is exactly {"error":"database unavailable"}.
	// Why: the driver's text names the database, host, port and user; a client
	// can do nothing with them, and they map the deployment for an attacker.
	for _, tc := range []struct {
		description string
		method      string
		path        string
		body        any
	}{
		{"select rows from a table", http.MethodGet, "/" + missingDatabase + "/public/test", nil},
		{"list the tables of a schema", http.MethodGet, "/" + missingDatabase + "/public", nil},
		{"insert a row", http.MethodPost, "/" + missingDatabase + "/public/test", map[string]any{"name": "nope"}},
	} {
		t.Run(tc.description, func(t *testing.T) {
			var body map[string]any
			testutils.DoRequestJSON(t, base+tc.path, tc.body, tc.method,
				http.StatusServiceUnavailable, "PublicErrorsUnavailable", &body)

			assert.Equal(t, map[string]any{"error": "database unavailable"}, body)
			for _, internal := range []string{missingDatabase, "postgres", "5432", "3D000", "pq:"} {
				assert.NotContains(t, body["error"], internal)
			}
		})
	}
}

func TestPublicErrors_ClientErrorKeepsItsText(t *testing.T) {
	base := helpers.ServerURL(t)

	// What: filter an existing table by a column it does not have.
	// Expected outcome: 400 whose message names the unknown column.
	// Why: the mistake is the caller's, and the database's text tells them how
	// to fix it, so hiding internals must not hide this.
	var body map[string]any
	testutils.DoRequestJSON(t, base+"/prest-test/public/test?no_such_column=$eq.x", nil, http.MethodGet,
		http.StatusBadRequest, "PublicErrorsClientInput", &body)

	assert.Contains(t, body["error"], "no_such_column")
}
