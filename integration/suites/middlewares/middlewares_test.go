package middlewares_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/prest/prest/v2/integration/helpers"
	"github.com/prest/prest/v2/integration/testutils"
	"github.com/stretchr/testify/require"
)

// maxQueryLength is PREST_HTTP_MAX_QUERY_LENGTH on the default prestd service
// in integration/postgres/docker-compose.yml.
const maxQueryLength = 8192

// paddedLimitQuery returns a raw query string of exactly size bytes that is
// still a valid read: _page_size with leading zeros, which parses as 1.
func paddedLimitQuery(size int) string {
	const prefix = "_page_size="
	return prefix + strings.Repeat("0", size-len(prefix)-1) + "1"
}

func TestLimitQueryLength(t *testing.T) {
	base := helpers.ServerURL(t)
	table := base + "/prest-test/public/test"

	// What: a normal read with a short query string.
	// Expected: 200, the cap does not touch ordinary requests.
	testutils.DoRequest(
		t, table+"?_page_size=1",
		nil, "GET", http.StatusOK, "LimitQueryLengthNormalRead")

	// What: a query string of exactly maxQueryLength bytes.
	// Expected: not rejected; the read succeeds with 200.
	// Why: the cap is inclusive, only longer queries are refused.
	atCap := paddedLimitQuery(maxQueryLength)
	require.Len(t, atCap, maxQueryLength)
	testutils.DoRequest(
		t, table+"?"+atCap,
		nil, "GET", http.StatusOK, "LimitQueryLengthAtCap")

	// What: a query string one byte over maxQueryLength.
	// Expected: 414 with the JSON error naming the cap.
	overCap := paddedLimitQuery(maxQueryLength + 1)
	require.Len(t, overCap, maxQueryLength+1)
	testutils.DoRequest(
		t, table+"?"+overCap,
		nil, "GET", http.StatusRequestURITooLong, "LimitQueryLengthOverCap",
		`"query string too long"`)

	// What: an over-cap query string that carries a recognisable marker.
	// Expected: 414 and a body that does not contain the query.
	// Why: the error must not echo attacker-controlled input back.
	const marker = "echo-marker-7f3a"
	echoQuery := "_where=" + marker + strings.Repeat("a", maxQueryLength)
	resp, err := http.Get(table + "?" + echoQuery)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusRequestURITooLong, resp.StatusCode)
	require.NotContains(t, string(body), marker)
}
