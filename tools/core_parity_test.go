package tools

import (
	"encoding/json"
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
	for _, bad := range []string{"2026-01-02T03:04:05+02:00", "2026-01-02T03:04:05+00:00", "not-a-time", ""} {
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
