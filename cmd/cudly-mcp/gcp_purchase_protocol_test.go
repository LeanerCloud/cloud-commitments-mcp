package main

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/googleapis/gax-go/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/iterator"

	"github.com/LeanerCloud/cloud-commitments-go/pkg/common"
	"github.com/LeanerCloud/cloud-commitments-go/pkg/provider"
	gcpprovider "github.com/LeanerCloud/cloud-commitments-go/providers/gcp"
	"github.com/LeanerCloud/cloud-commitments-go/providers/gcp/services/computeengine"

	cudlymcp "github.com/LeanerCloud/cloud-commitments-mcp"
	"github.com/LeanerCloud/cloud-commitments-mcp/tools"

	gosdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// fakeComputeEngineCommitmentsService implements computeengine.CommitmentsService
// (the exported library seam for tests; the library's own MockCommitmentsService
// is test-only) so the library's real computeengine client can complete a
// purchase without GCP credentials or network.
type fakeComputeEngineCommitmentsService struct {
	insertCalls atomic.Int32
}

func (f *fakeComputeEngineCommitmentsService) List(_ context.Context, _ *computepb.ListRegionCommitmentsRequest) computeengine.CommitmentsIterator {
	return &fakeComputeEngineCommitmentsIterator{}
}

func (f *fakeComputeEngineCommitmentsService) Insert(_ context.Context, _ *computepb.InsertRegionCommitmentRequest) (computeengine.CommitmentsOperation, error) {
	f.insertCalls.Add(1)
	return &fakeComputeEngineCommitmentsOperation{}, nil
}

func (f *fakeComputeEngineCommitmentsService) Get(_ context.Context, _ *computepb.GetRegionCommitmentRequest) (*computepb.Commitment, error) {
	return nil, errors.New("fakeComputeEngineCommitmentsService: unexpected Get call")
}

func (f *fakeComputeEngineCommitmentsService) Close() error { return nil }

type fakeComputeEngineCommitmentsIterator struct{}

func (it *fakeComputeEngineCommitmentsIterator) Next() (*computepb.Commitment, error) {
	return nil, iterator.Done
}

type fakeComputeEngineCommitmentsOperation struct{}

func (o *fakeComputeEngineCommitmentsOperation) Wait(_ context.Context, _ ...gax.CallOption) error {
	return nil
}

// fakeGCPProvider implements provider.Provider just far enough to hand the
// purchase flow the library's real computeengine client (with the fake
// commitments service injected); every other method fails loudly so a
// regression that reaches further into the provider surface is visible.
type fakeGCPProvider struct {
	cfg                *provider.Config
	commitmentsService *fakeComputeEngineCommitmentsService
}

func (p *fakeGCPProvider) Name() string        { return "gcp" }
func (p *fakeGCPProvider) DisplayName() string { return "Google Cloud Platform" }
func (p *fakeGCPProvider) IsConfigured() bool  { return true }

func (p *fakeGCPProvider) GetCredentials() (provider.Credentials, error) {
	return nil, errors.New("fakeGCPProvider: GetCredentials not implemented")
}

func (p *fakeGCPProvider) ValidateCredentials(_ context.Context) error {
	return errors.New("fakeGCPProvider: ValidateCredentials not implemented")
}

func (p *fakeGCPProvider) GetAccounts(_ context.Context) ([]common.Account, error) {
	return nil, errors.New("fakeGCPProvider: GetAccounts not implemented")
}

func (p *fakeGCPProvider) GetRegions(_ context.Context) ([]common.Region, error) {
	return nil, errors.New("fakeGCPProvider: GetRegions not implemented")
}

func (p *fakeGCPProvider) GetDefaultRegion() string { return "us-central1" }

func (p *fakeGCPProvider) GetSupportedServices() []common.ServiceType {
	return []common.ServiceType{common.ServiceCompute}
}

func (p *fakeGCPProvider) GetServiceClient(ctx context.Context, service common.ServiceType, region string) (provider.ServiceClient, error) {
	if service != common.ServiceCompute {
		return nil, errors.New("fakeGCPProvider: only compute is implemented")
	}
	client, err := computeengine.NewClient(p.cfg.GCPProjectID, region)
	if err != nil {
		return nil, err
	}
	client.SetCommitmentsService(p.commitmentsService)
	return &pricedComputeEngineClient{Client: client}, nil
}

// pricedComputeEngineClient stubs the Billing API lookup the USD cap makes,
// so no test reaches the network. TotalCost is the whole commitment.
type pricedComputeEngineClient struct {
	*computeengine.Client
}

var _ provider.OfferingPricer = (*pricedComputeEngineClient)(nil)

func (c *pricedComputeEngineClient) GetOfferingDetails(_ context.Context, _ common.Recommendation) (*common.OfferingDetails, error) {
	return &common.OfferingDetails{TotalCost: 1000, Currency: "USD"}, nil
}

func (p *fakeGCPProvider) GetRecommendationsClient(_ context.Context) (provider.RecommendationsClient, error) {
	return &fakeGCPRecommendationsClient{}, nil
}

type fakeGCPRecommendationsClient struct{}

func (f *fakeGCPRecommendationsClient) GetRecommendations(_ context.Context, _ *common.RecommendationParams) ([]common.Recommendation, error) {
	return []common.Recommendation{{
		Provider:       common.ProviderGCP,
		Service:        common.ServiceCompute,
		Region:         "us-central1",
		ResourceType:   "n2-standard-4",
		Count:          4,
		CommitmentType: common.CommitmentCUD,
		Term:           "1yr",
		PaymentOption:  "monthly",
	}}, nil
}

func (f *fakeGCPRecommendationsClient) GetRecommendationsForService(_ context.Context, _ common.ServiceType) ([]common.Recommendation, error) {
	return nil, nil
}

func (f *fakeGCPRecommendationsClient) GetAllRecommendations(_ context.Context) ([]common.Recommendation, error) {
	return nil, nil
}

// connectFakeGCP registers the fake gcp provider and returns a connected
// in-memory MCP session; everything is torn down with the test.
func connectFakeGCP(t *testing.T, service *fakeComputeEngineCommitmentsService) (*gosdk.ClientSession, context.Context) {
	t.Helper()
	provider.GetRegistry().Unregister("gcp")
	err := provider.RegisterProvider("gcp", func(cfg *provider.Config) (provider.Provider, error) {
		return &fakeGCPProvider{cfg: cfg, commitmentsService: service}, nil
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		provider.GetRegistry().Unregister("gcp")
		if regErr := provider.RegisterProvider("gcp", func(cfg *provider.Config) (provider.Provider, error) {
			return gcpprovider.NewProvider(cfg)
		}); regErr != nil {
			t.Errorf("restore real gcp provider factory: %v", regErr)
		}
	})

	server, err := cudlymcp.NewServer("test-gcp-purchase")
	require.NoError(t, err)

	clientTransport, serverTransport := gosdk.NewInMemoryTransports()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)

	go func() {
		_ = server.Run(ctx, serverTransport)
	}()

	client := gosdk.NewClient(&gosdk.Implementation{Name: "test-client"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })

	return session, ctx
}

// TestGCPComputeEngineCUDPurchaseStructuredCost is the protocol-level
// acceptance guard for issue #35: a REAL (dry_run=false, confirm=true,
// operator-authorized) cudly_gcp_computeengine_cud_purchase driven over the
// MCP transport must succeed end-to-end and report an explicit zero cost in
// its structured output. It follows the in-process pattern of
// TestRealPurchasePastProviderRegistration (NewServer + in-memory transports
// + CallTool), but injects a fake gcp provider factory into the global
// registry so the call goes through the library's real computeengine client
// against a fake CommitmentsService instead of GCP.
//
// Deliberately NOT claimed pin-sensitive: on the MCP path
// gcpComputeEngineRecommendationFromArgs never sets CommitmentCost, so old
// and new library pins both yield "cost":0 here. The pin-sensitive cost proof
// lives at the library boundary (tools/gcp_computeengine_cud_safeguards_test.go).
func TestGCPComputeEngineCUDPurchaseStructuredCost(t *testing.T) {
	t.Setenv(tools.EnvEnableRealPurchases, "1")
	t.Setenv(tools.EnvMaxCount, "1000")
	t.Setenv(tools.EnvMaxHourlyCommitment, "1000")
	t.Setenv(tools.EnvMaxMemoryGB, "1000")
	t.Setenv(tools.EnvMaxCommitmentUSD, "1000000000")
	t.Setenv(tools.EnvBudgetUSD, "1000000000000")
	service := &fakeComputeEngineCommitmentsService{}

	session, ctx := connectFakeGCP(t, service)

	// Assert registration through the protocol, not just the registry: the
	// tool must be listed by the server this test drives.
	toolsResult, err := session.ListTools(ctx, nil)
	require.NoError(t, err)
	found := false
	for _, tool := range toolsResult.Tools {
		if tool.Name == "cudly_gcp_computeengine_cud_purchase" {
			found = true
			break
		}
	}
	require.True(t, found, "cudly_gcp_computeengine_cud_purchase must be registered on the server")

	result, err := session.CallTool(ctx, &gosdk.CallToolParams{
		Name: "cudly_gcp_computeengine_cud_purchase",
		Arguments: map[string]any{
			"region":         "us-central1",
			"machine_type":   "n2-standard-4",
			"vcpu_count":     4,
			"memory_gb":      16,
			"term_years":     1,
			"gcp_project_id": "test-project",
			"dry_run":        false,
			"confirm":        true,
		},
	})
	require.NoError(t, err, "CallTool itself must not return a transport-level error")
	require.False(t, result.IsError, "a successful fake-backed purchase must not surface as a tool error: %+v", result.Content)
	require.Equal(t, int32(1), service.insertCalls.Load())

	require.NotNil(t, result.StructuredContent, "structured output must be present")
	encoded, err := json.Marshal(result.StructuredContent)
	require.NoError(t, err)
	var structured map[string]any
	require.NoError(t, json.Unmarshal(encoded, &structured))

	assert.Equal(t, true, structured["success"], "purchase must report success, got %s", encoded)
	assert.Equal(t, false, structured["dry_run"], "this was a real purchase, got %s", encoded)
	// PurchaseResponse.Cost is a *float64 with omitempty: a known zero
	// upfront charge must survive as an explicit "cost":0.
	cost, present := structured["cost"]
	require.True(t, present, "structured output must carry an explicit cost field, got %s", encoded)
	assert.Equal(t, 0.0, cost, "a Compute Engine CUD has no upfront charge, got %s", encoded)
}

// Over the USD cap the call is refused before any Insert.
func TestGCPComputeEngineCUDPurchaseOverUSDCapRefused(t *testing.T) {
	t.Setenv(tools.EnvEnableRealPurchases, "1")
	t.Setenv(tools.EnvMaxCount, "1000")
	t.Setenv(tools.EnvMaxHourlyCommitment, "1000")
	t.Setenv(tools.EnvMaxMemoryGB, "1000")
	t.Setenv(tools.EnvMaxCommitmentUSD, "999")
	t.Setenv(tools.EnvBudgetUSD, "1000000000000")
	service := &fakeComputeEngineCommitmentsService{}
	session, ctx := connectFakeGCP(t, service)

	result, err := session.CallTool(ctx, &gosdk.CallToolParams{
		Name: "cudly_gcp_computeengine_cud_purchase",
		Arguments: map[string]any{
			"region": "us-central1", "machine_type": "n2-standard-4", "vcpu_count": 4,
			"memory_gb": 16, "term_years": 1, "gcp_project_id": "test-project",
			"dry_run": false, "confirm": true,
		},
	})
	require.NoError(t, err)
	require.True(t, result.IsError)
	text, ok := result.Content[0].(*gosdk.TextContent)
	require.True(t, ok)
	assert.Contains(t, text.Text, tools.EnvMaxCommitmentUSD)
	require.Equal(t, int32(0), service.insertCalls.Load())
}
