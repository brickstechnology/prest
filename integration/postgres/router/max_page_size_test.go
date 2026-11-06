package router_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/prest/prest/v2/integration/helpers"
	"github.com/prest/prest/v2/integration/testutils"
)

// The prestd-samehost service runs with PREST_PG_MAX_PAGE_SIZE=3. The main
// alias serves prest-test, where test_group_by_table is a read-only fixture
// holding 4 rows (testdata/schema.sql), one more than the ceiling.
func TestMaxPageSize_CapsRowsPerRead(t *testing.T) {
	base := helpers.SameHostServerURL(t)
	const table = "/main/public/test_group_by_table"

	cases := []struct {
		description string
		query       string
		wantRows    int
	}{
		{
			"_page_size above the ceiling is capped to 3 rows, not the 100 asked for",
			"?_page=1&_page_size=100", 3,
		},
		{
			"a read with no _page is served page 1 at the ceiling instead of all 4 rows",
			"", 3,
		},
		{
			"_page_size alone (no _page) is still capped to the ceiling",
			"?_page_size=100", 3,
		},
		{
			"_page_size below the ceiling is honoured unchanged",
			"?_page=1&_page_size=2", 2,
		},
		{
			"the capped page 2 holds the row left over after the 3-row first page",
			"?_page=2&_page_size=100", 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.description, func(t *testing.T) {
			// What: GET the 4-row fixture with the paging parameters of this case.
			// Expected outcome: 200 with exactly wantRows rows.
			// Why: pg.max_page_size bounds one read, whatever the caller asks for.
			var rows []map[string]any
			testutils.DoRequestJSON(t, base+table+tc.query,
				nil, http.MethodGet, http.StatusOK, "MaxPageSize", &rows)
			assert.Len(t, rows, tc.wantRows)
		})
	}
}
