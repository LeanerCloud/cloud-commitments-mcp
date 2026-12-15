package tools

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsec "github.com/aws/aws-sdk-go-v2/service/elasticache"
	ectypes "github.com/aws/aws-sdk-go-v2/service/elasticache/types"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/LeanerCloud/cloud-commitments-go/pkg/common"
	"github.com/LeanerCloud/cloud-commitments-go/pkg/provider"
	"github.com/LeanerCloud/cloud-commitments-go/providers/aws/services/elasticache"
)

// fakeElastiCacheAPI serves one offering and counts purchases.
type fakeElastiCacheAPI struct {
	offering      ectypes.ReservedCacheNodesOffering
	describeCalls int
	purchaseCalls int
}

func (f *fakeElastiCacheAPI) DescribeReservedCacheNodesOfferings(context.Context, *awsec.DescribeReservedCacheNodesOfferingsInput, ...func(*awsec.Options)) (*awsec.DescribeReservedCacheNodesOfferingsOutput, error) {
	f.describeCalls++
	return &awsec.DescribeReservedCacheNodesOfferingsOutput{ReservedCacheNodesOfferings: []ectypes.ReservedCacheNodesOffering{f.offering}}, nil
}

func (f *fakeElastiCacheAPI) PurchaseReservedCacheNodesOffering(_ context.Context, in *awsec.PurchaseReservedCacheNodesOfferingInput, _ ...func(*awsec.Options)) (*awsec.PurchaseReservedCacheNodesOfferingOutput, error) {
	f.purchaseCalls++
	return &awsec.PurchaseReservedCacheNodesOfferingOutput{ReservedCacheNode: &ectypes.ReservedCacheNode{
		ReservedCacheNodeId: in.ReservedCacheNodeId,
		CacheNodeCount:      in.CacheNodeCount,
		FixedPrice:          f.offering.FixedPrice,
	}}, nil
}

func (f *fakeElastiCacheAPI) DescribeReservedCacheNodes(context.Context, *awsec.DescribeReservedCacheNodesInput, ...func(*awsec.Options)) (*awsec.DescribeReservedCacheNodesOutput, error) {
	return &awsec.DescribeReservedCacheNodesOutput{}, nil
}

type elastiCacheFakeProvider struct {
	provider.Provider
	api *fakeElastiCacheAPI
}

func (p elastiCacheFakeProvider) GetServiceClient(context.Context, common.ServiceType, string) (provider.ServiceClient, error) {
	c := elasticache.NewClient(aws.Config{Region: "us-east-1"})
	c.SetElastiCacheAPI(p.api)
	return c, nil
}

func (p elastiCacheFakeProvider) GetRecommendationsClient(context.Context) (provider.RecommendationsClient, error) {
	recs := make([]common.Recommendation, 0, 3)
	for _, pay := range []common.PaymentOption{"no-upfront", "partial-upfront", "all-upfront"} {
		recs = append(recs, common.Recommendation{
			Provider: common.ProviderAWS, Service: common.ServiceElastiCache, Region: "us-east-1",
			ResourceType: "cache.r6g.large", Count: 3, Term: "1yr", PaymentOption: pay,
			Details: &common.CacheDetails{Engine: "redis", NodeType: "cache.r6g.large"},
		})
	}
	return &fakeRecommendationsClient{recs: recs}, nil
}

// elastiCacheToolWithFake wires the tool to a real elasticache.Client over api.
func elastiCacheToolWithFake(api *fakeElastiCacheAPI) *awsElastiCacheRIPurchaseTool {
	return &awsElastiCacheRIPurchaseTool{createProvider: func(string, *provider.Config) (provider.Provider, error) {
		return elastiCacheFakeProvider{api: api}, nil
	}}
}

// elastiCacheFakeOffering is a one-year offering of the given type whose
// per-node FixedPrice is price.
func elastiCacheFakeOffering(offeringType string, price float64) *fakeElastiCacheAPI {
	o := ectypes.ReservedCacheNodesOffering{
		ReservedCacheNodesOfferingId: aws.String("off-1"),
		CacheNodeType:                aws.String("cache.r6g.large"),
		ProductDescription:           aws.String("redis"),
		Duration:                     aws.Int32(31536000),
		OfferingType:                 aws.String(offeringType),
		FixedPrice:                   aws.Float64(price),
	}
	if offeringType != "All Upfront" {
		o.RecurringCharges = []ectypes.RecurringCharge{{RecurringChargeAmount: aws.Float64(0.05), RecurringChargeFrequency: aws.String("Hourly")}}
	}
	return &fakeElastiCacheAPI{offering: o}
}

func confirmedElastiCache(payment PaymentOption, nonce string, upfront *float64, currency string) elasticacheRIPurchaseArgs {
	args := validElastiCacheArgs()
	args.PaymentOption, args.IdempotencyNonce, args.Count = string(payment), nonce, 1
	args.DryRun, args.Confirm = boolPtr(false), boolPtr(true)
	args.ApprovedUpfront, args.ApprovedCurrency = upfront, currency
	return args
}

// A confirmed partial- or all-upfront purchase without the dry run's figure
// is refused before the provider is resolved.
func TestElastiCacheUpfrontPurchaseWithoutFigureIsRefused(t *testing.T) {
	t.Setenv(EnvAuditLog, filepath.Join(t.TempDir(), "audit.jsonl"))
	for _, payment := range []PaymentOption{PaymentOptionPartialUpfront, PaymentOptionAllUpfront} {
		for name, tc := range map[string]struct {
			upfront  *float64
			currency string
		}{
			"both missing":     {nil, ""},
			"upfront missing":  {nil, "USD"},
			"currency missing": {floatPtr(1000), ""},
		} {
			t.Run(string(payment)+"/"+name, func(t *testing.T) {
				api := elastiCacheFakeOffering("All Upfront", 1000)
				_, _, err := elastiCacheToolWithFake(api).handle(context.Background(), nil,
					confirmedElastiCache(payment, "none-"+string(payment)+name, tc.upfront, tc.currency))
				require.Error(t, err)
				assert.Contains(t, err.Error(), "needs approved_upfront and approved_currency")
				assert.Zero(t, api.describeCalls+api.purchaseCalls)
			})
		}
	}
}

// The real client's check: approved 1000 allows an offering up to 1050.00
// (+5%); 1050.01 is refused before any purchase call.
func TestElastiCacheUpfrontGuardBoundaryOnRealClient(t *testing.T) {
	for payment, offeringType := range map[PaymentOption]string{
		PaymentOptionAllUpfront:     "All Upfront",
		PaymentOptionPartialUpfront: "Partial Upfront",
	} {
		for _, tc := range []struct {
			name  string
			price float64
			buys  bool
		}{
			{"at approved", 1000, true},
			{"at tolerance edge", 1050.00, true},
			{"just above tolerance", 1050.01, false},
		} {
			t.Run(string(payment)+"/"+tc.name, func(t *testing.T) {
				t.Setenv(EnvAuditLog, filepath.Join(t.TempDir(), "audit.jsonl"))
				api := elastiCacheFakeOffering(offeringType, tc.price)
				_, resp, err := elastiCacheToolWithFake(api).handle(context.Background(), nil,
					confirmedElastiCache(payment, "guard-"+string(payment)+tc.name, floatPtr(1000), "USD"))
				if tc.buys {
					require.NoError(t, err)
					assert.True(t, resp.Success)
					assert.Equal(t, 1, api.purchaseCalls)
					return
				}
				require.Error(t, err)
				assert.Contains(t, err.Error(), "exceeds the approved upfront")
				assert.Zero(t, api.purchaseCalls, "a refused guard must never reach Purchase")
			})
		}
	}
}

// The dry run prices the offering through the real client: FixedPrice x count.
func TestElastiCacheUpfrontDryRunQuotesOffering(t *testing.T) {
	t.Setenv(EnvAuditLog, filepath.Join(t.TempDir(), "audit.jsonl"))
	api := elastiCacheFakeOffering("All Upfront", 525.5)
	args := validElastiCacheArgs()
	args.Count = 2
	args.PaymentOption = string(PaymentOptionAllUpfront)
	_, resp, err := elastiCacheToolWithFake(api).handle(context.Background(), nil, args)
	require.NoError(t, err)
	require.NotNil(t, resp.ApprovedUpfront)
	assert.InDelta(t, 1051.0, *resp.ApprovedUpfront, 1e-9)
	assert.Equal(t, "USD", resp.ApprovedCurrency)
	assert.Zero(t, api.purchaseCalls)
}

// No-upfront needs no figure, quotes nothing, and rejects one if supplied.
func TestElastiCacheNoUpfrontIsUnaffected(t *testing.T) {
	t.Setenv(EnvAuditLog, filepath.Join(t.TempDir(), "audit.jsonl"))
	api := elastiCacheFakeOffering("No Upfront", 0)
	args := validElastiCacheArgs()
	args.PaymentOption = string(PaymentOptionNoUpfront)
	_, resp, err := elastiCacheToolWithFake(api).handle(context.Background(), nil, args)
	require.NoError(t, err)
	assert.Nil(t, resp.ApprovedUpfront)
	assert.Zero(t, api.describeCalls, "a no-upfront dry run never contacts AWS")

	_, _, err = elastiCacheToolWithFake(api).handle(context.Background(), nil,
		confirmedElastiCache(PaymentOptionNoUpfront, "nu-fig", floatPtr(10), "USD"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "apply only to")
	assert.Zero(t, api.purchaseCalls)

	_, resp, err = elastiCacheToolWithFake(api).handle(context.Background(), nil,
		confirmedElastiCache(PaymentOptionNoUpfront, "nu-buy", nil, ""))
	require.NoError(t, err)
	assert.True(t, resp.Success)
	assert.Equal(t, 1, api.purchaseCalls)
}

// The schema advertises the approved figure fields, with USD as the only currency.
func TestElastiCacheSchemaAdvertisesApprovedFigures(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server := mcp.NewServer(&mcp.Implementation{Name: "test-server"}, nil)
	require.NoError(t, elastiCacheToolWithFake(&fakeElastiCacheAPI{}).Register(server))
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	require.NoError(t, err)
	defer serverSession.Close()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test-client"}, nil).Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	defer session.Close()

	listed, err := session.ListTools(ctx, nil)
	require.NoError(t, err)
	require.Len(t, listed.Tools, 1)
	raw, err := json.Marshal(listed.Tools[0].InputSchema)
	require.NoError(t, err)
	var parsed struct {
		Properties map[string]struct {
			Enum []any `json:"enum"`
		} `json:"properties"`
	}
	require.NoError(t, json.Unmarshal(raw, &parsed))
	assert.Contains(t, parsed.Properties, "approved_upfront")
	assert.Equal(t, []any{"USD"}, parsed.Properties["approved_currency"].Enum)
}

// Preview then confirm with several nodes: the approved figure is the total
// (FixedPrice x count), not the per-node price.
func TestElastiCacheUpfrontPreviewThenConfirmWithManyNodes(t *testing.T) {
	t.Setenv(EnvAuditLog, filepath.Join(t.TempDir(), "audit.jsonl"))
	api := elastiCacheFakeOffering("Partial Upfront", 333.33)
	preview := validElastiCacheArgs()
	preview.PaymentOption, preview.Count = string(PaymentOptionPartialUpfront), 3
	_, quoted, err := elastiCacheToolWithFake(api).handle(context.Background(), nil, preview)
	require.NoError(t, err)
	require.NotNil(t, quoted.ApprovedUpfront)
	assert.InDelta(t, 999.99, *quoted.ApprovedUpfront, 1e-9)

	confirm := func(figure float64) error {
		args := confirmedElastiCache(PaymentOptionPartialUpfront, "many-nodes", floatPtr(figure), quoted.ApprovedCurrency)
		args.Count = 3
		_, _, callErr := elastiCacheToolWithFake(api).handle(context.Background(), nil, args)
		return callErr
	}
	require.Error(t, confirm(333.33), "the per-node price is not the approved total")
	assert.Zero(t, api.purchaseCalls)
	require.NoError(t, confirm(*quoted.ApprovedUpfront))
	assert.Equal(t, 1, api.purchaseCalls)
}
