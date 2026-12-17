package tools

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/LeanerCloud/cloud-commitments-go/pkg/insurance/insurancetest"
)

// coreFetchedAt is the fetched_at the core goldens are pinned to.
const coreFetchedAt = "2026-01-02T03:04:05Z"

// normalizeFetchedAt asserts the tool's fetched_at is RFC3339 in UTC, then
// overwrites it with the core value so it can be compared with a golden.
func normalizeFetchedAt(t *testing.T, m map[string]any) {
	t.Helper()
	s, ok := m["fetched_at"].(string)
	require.True(t, ok, "fetched_at missing or not a string")
	ts, err := time.Parse(time.RFC3339, s)
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(s, "Z") && ts.Location() == time.UTC, "fetched_at %q is not UTC", s)
	require.WithinDuration(t, time.Now(), ts, time.Minute, "fetched_at %q is stale", s)
	m["fetched_at"] = coreFetchedAt
}

// assertMatchesCoreGolden compares got (fetched_at normalized) with a core golden.
func assertMatchesCoreGolden(t *testing.T, golden []byte, got map[string]any) {
	t.Helper()
	normalizeFetchedAt(t, got)
	gotJSON, err := json.Marshal(got)
	require.NoError(t, err)
	assert.JSONEq(t, string(golden), string(gotJSON))
}

func TestCoreParityFixturesDoNotContainCredentials(t *testing.T) {
	for _, b := range [][]byte{insurancetest.ComparisonWire, insurancetest.PlanWire, insurancetest.LineItemsWire, insurancetest.CatalogSKUsEC2, insurancetest.CatalogOfferComparisonEC2} {
		assert.NotContains(t, string(b), testArcheraKey)
	}
}

func TestNormalizeFetchedAtRejectsNonUTC(t *testing.T) {
	now := time.Now()
	for _, bad := range []string{
		"2001-01-01T00:00:00Z",
		now.In(time.FixedZone("x", 7200)).Format(time.RFC3339),
		now.In(time.FixedZone("z", 0)).Format("2006-01-02T15:04:05+00:00"),
		"not-a-time",
		"",
	} {
		inner := &testing.T{}
		done := make(chan struct{})
		go func() {
			defer close(done)
			normalizeFetchedAt(inner, map[string]any{"fetched_at": bad})
		}()
		<-done
		assert.True(t, inner.Failed(), bad)
	}
}

func TestArcheraComparisonMatchesCoreGolden(t *testing.T) {
	setArcheraEnv(t)
	rt := okTransport(insurancetest.ComparisonWire)
	rt.planBody = insurancetest.PlanWire
	res, _, err := callArchera(t, rt, nil)
	require.NoError(t, err)
	got := structured(t, res)
	require.Equal(t, true, got["is_calculating"])
	assertMatchesCoreGolden(t, insurancetest.ComparisonWithPlanGolden, got)
}

func TestArcheraRecommendationQuoteComparisonMatchesCoreGolden(t *testing.T) {
	setArcheraEnv(t)
	rt := &recordingTransport{respond: func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/comparison"):
			return okTransport(insurancetest.ComparisonWire).RoundTrip(r)
		case strings.HasSuffix(r.URL.Path, "/commitment-plans/"+testArcheraPlan):
			return okTransport(insurancetest.PlanWire).RoundTrip(r)
		}
		items := okTransport(insurancetest.LineItemsWire)
		items.header = http.Header{"X-Pagination": {`{"total":1,"total_pages":1,"page":1,"first_page":1,"last_page":1}`}}
		return items.RoundTrip(r)
	}}
	args := map[string]any{
		"recommendation_id": "9aadf00d-ffff-4aba-8ada-abcdefabcdef", "source_account_id": "Source-account-a",
		"offering_id": "offering-a", "plan_type": "EC2Instance", "region": "us-east-1", "instance_family": "m5",
		"term": "1yr", "payment": "no_upfront", "hourly_commitment": "1.25",
	}
	out, errText, _ := callQuote(t, rt, args)
	require.Empty(t, errText)
	assert.Equal(t, "quote", out["status"])
	assert.NotEmpty(t, out["non_gating_disclosure"])
	assert.NotEmpty(t, out["sponsorship_disclosure"])
	cmp, ok := out["comparison"].(map[string]any)
	require.True(t, ok)
	assertMatchesCoreGolden(t, insurancetest.RecommendationQuoteGolden, cmp)
}

func TestArcheraCatalogQuoteMatchesCoreGolden(t *testing.T) {
	t.Setenv(EnvArcheraBetaCatalog, "true")
	t.Setenv(EnvArcheraAPIKey, testArcheraKey)
	t.Setenv(EnvArcheraOrgID, testCatalogOrg)
	t.Setenv(EnvArcheraPlanID, "")
	_, hc := newCatalogTestClient(t, string(insurancetest.CatalogSKUsEC2), string(insurancetest.CatalogOfferComparisonEC2))
	out, errText, _ := callCatalogQuote(t, hc, catalogQuoteArgs())
	require.Empty(t, errText)
	assert.Equal(t, "quote", out["status"])
	assert.Contains(t, out["spec_derived_notice"], "#798")
	quote, ok := out["quote"].(map[string]any)
	require.True(t, ok)
	assertMatchesCoreGolden(t, insurancetest.CatalogQuoteGolden, quote)
}
