package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/LeanerCloud/cloud-commitments-go/pkg/insurance"
)

const testCatalogOrg = "99999999-9999-4999-8999-999999999999"

type catalogStubServer struct {
	skusBody string
	cmpBody  string
	reqs     []*http.Request
	status   int
	mu       sync.Mutex
}

func (s *catalogStubServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.reqs = append(s.reqs, r.Clone(context.Background()))
	s.mu.Unlock()
	if s.status >= 400 {
		w.WriteHeader(s.status)
		_, _ = w.Write([]byte(`{"message":"VENDOR-INTERNAL ` + testArcheraKey + `"}`))
		return
	}
	if strings.HasSuffix(r.URL.Path, "/catalog/skus") {
		w.Header().Set("X-Pagination", `{"total":1,"total_pages":1,"page":1,"first_page":1,"last_page":1}`)
		_, _ = w.Write([]byte(s.skusBody))
		return
	}
	_, _ = w.Write([]byte(s.cmpBody))
}

func (s *catalogStubServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.reqs)
}

type archeraOriginRewriteTransport struct {
	t    *testing.T
	base http.RoundTripper
	dst  *url.URL
}

func (rt *archeraOriginRewriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	assert.Equal(rt.t, "https", r.URL.Scheme)
	assert.Equal(rt.t, "api.archera.ai", r.URL.Host)
	clone := r.Clone(r.Context())
	clone.URL.Scheme = rt.dst.Scheme
	clone.URL.Host = rt.dst.Host
	return rt.base.RoundTrip(clone)
}

func readCatalogFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	return string(b)
}

func newCatalogTestClient(t *testing.T, skusBody, cmpBody string) (*catalogStubServer, *http.Client) {
	t.Helper()
	stub := &catalogStubServer{skusBody: skusBody, cmpBody: cmpBody}
	srv := httptest.NewServer(stub)
	t.Cleanup(srv.Close)
	dst, err := url.Parse(srv.URL)
	require.NoError(t, err)
	base := srv.Client().Transport
	if base == nil {
		base = http.DefaultTransport
	}
	return stub, &http.Client{Transport: &archeraOriginRewriteTransport{t: t, base: base, dst: dst}}
}

func catalogQuoteArgs() map[string]any {
	return map[string]any{
		"region":         "us-east-1",
		"instance_type":  "m5.large",
		"count":          2,
		"term_years":     1,
		"payment_option": "no-upfront",
	}
}

func callCatalogQuote(t *testing.T, hc *http.Client, args map[string]any) (map[string]any, string, string) {
	t.Helper()
	res, protocol, err := callArcheraTool(context.Background(), t, &archeraCatalogQuoteTool{httpClient: hc}, archeraCatalogQuoteName, args)
	require.NoError(t, err)
	if res.IsError {
		return nil, resultText(res), protocol
	}
	b, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(b, &out))
	return out, "", protocol
}

func TestArcheraCatalogQuoteDisabledByDefaultMakesZeroHTTPCalls(t *testing.T) {
	setArcheraEnv(t)
	for _, val := range []string{"", "0", "false", "FALSE", "no"} {
		t.Run("gate="+val, func(t *testing.T) {
			t.Setenv(EnvArcheraBetaCatalog, val)
			stub, hc := newCatalogTestClient(t, "[]", "{}")
			_, errText, protocol := callCatalogQuote(t, hc, catalogQuoteArgs())
			assert.Contains(t, errText, "#798")
			assert.Contains(t, errText, "privacy sign-off")
			assert.Contains(t, errText, EnvArcheraBetaCatalog+"=true")
			assert.Zero(t, stub.count())
			assert.NotContains(t, protocol, testArcheraKey)
		})
	}
}

func TestArcheraCatalogQuoteSuccessWithSpecDerivedFixtures(t *testing.T) {
	t.Setenv(EnvArcheraBetaCatalog, "true")
	t.Setenv(EnvArcheraAPIKey, testArcheraKey)
	t.Setenv(EnvArcheraOrgID, testCatalogOrg)
	t.Setenv(EnvArcheraPlanID, "") // catalog quote does not require ARCHERA_PLAN_ID

	stub, hc := newCatalogTestClient(
		t,
		readCatalogFixture(t, "archera_catalog_skus_ec2.json"),
		readCatalogFixture(t, "archera_catalog_offer_comparison_ec2.json"),
	)
	out, errText, protocol := callCatalogQuote(t, hc, catalogQuoteArgs())
	require.Empty(t, errText)
	assert.Equal(t, "quote", out["status"])
	assert.Contains(t, out["spec_derived_notice"], "#798")
	assert.NotEmpty(t, out["non_gating_disclosure"])
	assert.NotEmpty(t, out["sponsorship_disclosure"])

	quote := out["quote"].(map[string]any)
	assert.Equal(t, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", quote["sku_id"])
	assert.EqualValues(t, 2, quote["quantity"])
	assert.Equal(t, true, quote["has_guaranteed"])
	assert.Len(t, quote["guaranteed_candidates"], 1)
	assert.Len(t, quote["native_candidates"], 1)
	assert.Equal(t, 2, stub.count())
	for _, r := range stub.reqs {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, testArcheraKey, r.Header.Get("x-api-key"))
		assert.Contains(t, r.URL.Path, "/beta/v1/org/"+testCatalogOrg+"/catalog/")
	}
	assert.NotContains(t, protocol, testArcheraKey)
	assert.NotContains(t, protocol, testCatalogOrg)
}

func TestArcheraCatalogQuoteFallbackAndPricingErrors(t *testing.T) {
	t.Setenv(EnvArcheraBetaCatalog, "true")
	t.Setenv(EnvArcheraAPIKey, testArcheraKey)
	t.Setenv(EnvArcheraOrgID, testArcheraOrg)

	t.Run("fallback shorter term", func(t *testing.T) {
		_, hc := newCatalogTestClient(
			t,
			readCatalogFixture(t, "archera_catalog_skus_ec2.json"),
			readCatalogFixture(t, "archera_catalog_offer_comparison_fallback.json"),
		)
		args := catalogQuoteArgs()
		args["count"] = 1
		args["term_years"] = 3
		out, errText, _ := callCatalogQuote(t, hc, args)
		require.Empty(t, errText)
		assert.Equal(t, "quote", out["status"])
		targets := out["quote"].(map[string]any)["targets"].([]any)
		require.Len(t, targets, 1)
		assert.Equal(t, "fallback_closest_shorter", targets[0].(map[string]any)["actual_term_reason"])
	})

	t.Run("pricing error SKU yields unavailable", func(t *testing.T) {
		skus := strings.ReplaceAll(
			readCatalogFixture(t, "archera_catalog_skus_ec2.json"),
			"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
			"22222222-2222-4222-8222-222222222222",
		)
		_, hc := newCatalogTestClient(t, skus, readCatalogFixture(t, "archera_catalog_offer_comparison_errors.json"))
		args := catalogQuoteArgs()
		args["count"] = 1
		out, errText, _ := callCatalogQuote(t, hc, args)
		require.Empty(t, errText)
		assert.Equal(t, "unavailable", out["status"])
		assert.Equal(t, "pricing_error", out["pricing_status"])
		assert.Nil(t, out["quote"])
	})
}

func TestArcheraCatalogQuoteGuardsAndErrors(t *testing.T) {
	t.Setenv(EnvArcheraBetaCatalog, "true")
	t.Setenv(EnvArcheraAPIKey, testArcheraKey)
	t.Setenv(EnvArcheraOrgID, testArcheraOrg)

	stub, hc := newCatalogTestClient(t, "[]", "{}")
	stub.status = http.StatusTooManyRequests
	_, errText, protocol := callCatalogQuote(t, hc, catalogQuoteArgs())
	assert.Contains(t, errText, "HTTP 429")
	assert.NotContains(t, errText, "VENDOR-INTERNAL")
	assert.NotContains(t, protocol, testArcheraKey)

	_, err := archeraCatalogQuoteResultFrom(&insurance.CatalogRecommendationQuote{
		Status: insurance.QuoteStatusQuote,
		Quote:  &insurance.CatalogRecommendationDTO{SKUID: "sku " + testArcheraKey},
	}, testArcheraKey)
	require.ErrorContains(t, err, "cannot be safely displayed")

	_, err = archeraCatalogQuoteResultFrom(&insurance.CatalogRecommendationQuote{
		Status: insurance.QuoteStatusQuote,
	}, testArcheraKey)
	require.ErrorContains(t, err, "inconsistent")

	t.Setenv(EnvArcheraAPIKey, "")
	_, errText, _ = callCatalogQuote(t, hc, catalogQuoteArgs())
	assert.Contains(t, errText, "archera is not configured")
	assert.Contains(t, errText, EnvArcheraAPIKey)
	assert.NotContains(t, errText, EnvArcheraPlanID)
}

func TestArcheraCatalogQuoteInvalidArgsSendNothing(t *testing.T) {
	t.Setenv(EnvArcheraBetaCatalog, "true")
	t.Setenv(EnvArcheraAPIKey, testArcheraKey)
	t.Setenv(EnvArcheraOrgID, testArcheraOrg)

	for name, bad := range map[string]map[string]any{
		"empty region":     {"region": "  "},
		"space instance":   {"instance_type": "m5 large"},
		"zero count":       {"count": 0},
		"bad term":         {"term_years": 2},
		"bad payment":      {"payment_option": "no_upfront"},
		"bad platform":     {"platform": "Solaris"},
		"bad tenancy":      {"tenancy": "host"},
		"control char":     {"region": "us-east-1\n"},
		"non-empty spaces": {"region": "us east"},
	} {
		t.Run(name, func(t *testing.T) {
			stub, hc := newCatalogTestClient(t, "[]", "{}")
			args := catalogQuoteArgs()
			for k, v := range bad {
				args[k] = v
			}
			res, _, err := callArcheraTool(context.Background(), t, &archeraCatalogQuoteTool{httpClient: hc}, archeraCatalogQuoteName, args)
			assert.True(t, err != nil || res.IsError)
			assert.Zero(t, stub.count())
		})
	}
}
