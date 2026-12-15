package tools

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/LeanerCloud/cloud-commitments-go/pkg/common"
	"github.com/LeanerCloud/cloud-commitments-go/pkg/provider"
)

func validEC2Args() ec2RIPurchaseArgs {
	return ec2RIPurchaseArgs{
		AWSProfile:    "test-profile",
		Region:        "us-east-1",
		InstanceType:  "m5.large",
		Count:         3,
		TermYears:     3,
		PaymentOption: "no-upfront",
	}
}

func TestEC2RecommendationFromArgsDefaults(t *testing.T) {
	t.Parallel()
	rec, region, dryRun, confirm, err := ec2RecommendationFromArgs(validEC2Args())
	require.NoError(t, err)
	assert.Equal(t, "us-east-1", region)
	assert.True(t, dryRun, "dry_run must default to true")
	assert.False(t, confirm, "confirm must default to false")
	assert.Equal(t, common.ProviderAWS, rec.Provider)
	assert.Equal(t, common.ServiceEC2, rec.Service)
	assert.Equal(t, "m5.large", rec.ResourceType)
	assert.Equal(t, 3, rec.Count)
	assert.Equal(t, common.Term("3yr"), rec.Term)
	assert.Equal(t, common.PaymentOption("no-upfront"), rec.PaymentOption)
	details, ok := rec.Details.(*common.ComputeDetails)
	require.True(t, ok, "Details must be *common.ComputeDetails")
	assert.Equal(t, "Linux/UNIX", details.Platform)
	assert.Equal(t, "default", details.Tenancy)
	assert.Equal(t, "region", details.Scope)
}

func TestEC2RecommendationFromArgsExplicitFlags(t *testing.T) {
	t.Parallel()
	args := validEC2Args()
	args.DryRun = boolPtr(false)
	args.Confirm = boolPtr(true)
	args.Platform = "Windows"
	args.Tenancy = "dedicated"
	args.Scope = "availability-zone"

	rec, _, dryRun, confirm, err := ec2RecommendationFromArgs(args)
	require.NoError(t, err)
	assert.False(t, dryRun)
	assert.True(t, confirm)
	details, ok := rec.Details.(*common.ComputeDetails)
	require.True(t, ok)
	assert.Equal(t, "Windows", details.Platform)
	assert.Equal(t, "dedicated", details.Tenancy)
	assert.Equal(t, "availability-zone", details.Scope)
}

// TestEC2RecommendationFromArgsTrimsSurroundingWhitespace is the regression
// guard for the CodeRabbit finding: requireNonBlank rejected an all-whitespace
// value but let a value with surrounding whitespace (e.g. " us-east-1 ")
// through unchanged, which then flowed into rec.Region/rec.ResourceType and
// (via the returned region) into resolveClient's ProviderConfig.Region and
// GetServiceClient call. Both the region returned to the caller and every
// identifier field on rec must be the trimmed form.
func TestEC2RecommendationFromArgsTrimsSurroundingWhitespace(t *testing.T) {
	t.Parallel()
	args := validEC2Args()
	args.Region = " us-east-1 "
	args.InstanceType = " m5.large "

	rec, region, _, _, err := ec2RecommendationFromArgs(args)
	require.NoError(t, err)
	assert.Equal(t, "us-east-1", region, "returned region must be trimmed")
	assert.Equal(t, "us-east-1", rec.Region, "rec.Region must be trimmed")
	assert.Equal(t, "m5.large", rec.ResourceType, "rec.ResourceType must be trimmed")
	details, ok := rec.Details.(*common.ComputeDetails)
	require.True(t, ok)
	assert.Equal(t, "m5.large", details.InstanceType, "Details.InstanceType must be trimmed")
}

func TestEC2RecommendationFromArgsMissingRequiredFields(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		mutate func(*ec2RIPurchaseArgs)
		errSub string
	}{
		{"missing region", func(a *ec2RIPurchaseArgs) { a.Region = "" }, "region is required"},
		{"whitespace-only region", func(a *ec2RIPurchaseArgs) { a.Region = "   " }, "region is required"},
		{"missing instance_type", func(a *ec2RIPurchaseArgs) { a.InstanceType = "" }, "instance_type is required"},
		{"whitespace-only instance_type", func(a *ec2RIPurchaseArgs) { a.InstanceType = "\t " }, "instance_type is required"},
		{"zero count", func(a *ec2RIPurchaseArgs) { a.Count = 0 }, "count must be"},
		{"negative count", func(a *ec2RIPurchaseArgs) { a.Count = -1 }, "count must be"},
		{"invalid term", func(a *ec2RIPurchaseArgs) { a.TermYears = 2 }, "invalid term_years"},
		{"invalid payment option", func(a *ec2RIPurchaseArgs) { a.PaymentOption = "bogus" }, "invalid payment_option"},
		{"invalid platform", func(a *ec2RIPurchaseArgs) { a.Platform = "MacOS" }, "invalid platform"},
		{"invalid tenancy", func(a *ec2RIPurchaseArgs) { a.Tenancy = "host" }, "invalid tenancy"},
		{"invalid scope", func(a *ec2RIPurchaseArgs) { a.Scope = "zonal" }, "invalid scope"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := validEC2Args()
			tc.mutate(&args)
			_, _, _, _, err := ec2RecommendationFromArgs(args)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.errSub)
		})
	}
}

// TestAWSEC2RIPurchaseHandleConfirmFalseRefuses proves the end-to-end tool
// handler refuses a dry_run=false, confirm=false call with a structured
// error, never touching the provider.
func TestAWSEC2RIPurchaseHandleConfirmFalseRefuses(t *testing.T) {
	t.Parallel()
	resolveCalled := false
	tool := &awsEC2RIPurchaseTool{
		createProvider: func(_ string, _ *provider.Config) (provider.Provider, error) {
			resolveCalled = true
			return nil, nil
		},
	}
	args := validEC2Args()
	args.DryRun = boolPtr(false)
	args.Confirm = boolPtr(false)

	_, _, err := tool.handle(context.Background(), nil, args)
	require.Error(t, err)
	assert.False(t, resolveCalled)
	assert.Contains(t, err.Error(), "confirm=true")
}

// TestAWSEC2RIPurchaseHandleDryRunNeverCallsProvider proves the default
// dry_run=true path never resolves a provider, even with confirm=true.
func TestAWSEC2RIPurchaseHandleDryRunNeverCallsProvider(t *testing.T) {
	t.Parallel()
	resolveCalled := false
	tool := &awsEC2RIPurchaseTool{
		createProvider: func(_ string, _ *provider.Config) (provider.Provider, error) {
			resolveCalled = true
			return nil, nil
		},
	}
	args := validEC2Args()
	args.Confirm = boolPtr(true) // dry_run stays at its true default

	_, resp, err := tool.handle(context.Background(), nil, args)
	require.NoError(t, err)
	assert.False(t, resolveCalled)
	assert.True(t, resp.DryRun)
	assert.True(t, resp.Success)
}

// TestAWSEC2RIPurchaseHandleInvalidArgsNeverCallsProvider proves a boundary
// validation failure (bad enum) short-circuits before any provider call.
func TestAWSEC2RIPurchaseHandleInvalidArgsNeverCallsProvider(t *testing.T) {
	t.Parallel()
	resolveCalled := false
	tool := &awsEC2RIPurchaseTool{
		createProvider: func(_ string, _ *provider.Config) (provider.Provider, error) {
			resolveCalled = true
			return nil, nil
		},
	}
	args := validEC2Args()
	args.TermYears = 5 // invalid

	_, _, err := tool.handle(context.Background(), nil, args)
	require.Error(t, err)
	assert.False(t, resolveCalled)
	assert.Contains(t, err.Error(), "invalid term_years")
}

// TestAWSEC2RIPurchaseHandleRealPurchaseResolvesEC2Client proves a
// confirmed real purchase resolves the AWS EC2 service client for the
// requested region.
func TestAWSEC2RIPurchaseHandleRealPurchaseResolvesEC2Client(t *testing.T) {
	t.Parallel()
	fake := &fakeServiceClient{purchaseResult: common.PurchaseResult{Success: true, CommitmentID: "ri-abc"}}
	var gotService common.ServiceType
	var gotRegion string
	fp := &fakeProvider{
		name:      "aws",
		recClient: ec2MatchingRecClient(),
	}
	tool := &awsEC2RIPurchaseTool{
		createProvider: func(_ string, _ *provider.Config) (provider.Provider, error) {
			return &recordingProvider{fakeProvider: fp, client: fake, gotService: &gotService, gotRegion: &gotRegion}, nil
		},
	}
	args := validEC2Args()
	args.DryRun = boolPtr(false)
	args.Confirm = boolPtr(true)

	_, resp, err := tool.handle(context.Background(), nil, args)
	require.NoError(t, err)
	assert.True(t, resp.Success)
	assert.Equal(t, "ri-abc", resp.CommitmentID)
	assert.Equal(t, common.ServiceEC2, gotService)
	assert.Equal(t, "us-east-1", gotRegion)
	assert.Equal(t, 1, fake.purchaseCalls)
	assert.Equal(t, common.PurchaseSourceMCP, fake.lastOpts.Source)
}

func TestAWSEC2RIPurchaseCostJSON(t *testing.T) {
	t.Parallel()
	zero, positive := 0.0, 600.0
	cases := []struct {
		cost *float64
		name string
	}{
		{name: "unknown", cost: nil},
		{name: "zero", cost: &zero},
		{name: "positive", cost: &positive},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeServiceClient{purchaseResult: common.PurchaseResult{Success: true, Cost: tc.cost}}
			var gotService common.ServiceType
			var gotRegion string
			tool := &awsEC2RIPurchaseTool{
				createProvider: func(_ string, _ *provider.Config) (provider.Provider, error) {
					return &recordingProvider{
						fakeProvider: &fakeProvider{name: "aws", recClient: ec2MatchingRecClient()}, client: fake,
						gotService: &gotService, gotRegion: &gotRegion,
					}, nil
				},
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			server := mcp.NewServer(&mcp.Implementation{Name: "test-server"}, nil)
			require.NoError(t, tool.Register(server))
			clientTransport, serverTransport := mcp.NewInMemoryTransports()
			serverSession, err := server.Connect(ctx, serverTransport, nil)
			require.NoError(t, err)
			defer serverSession.Close()
			client := mcp.NewClient(&mcp.Implementation{Name: "test-client"}, nil)
			session, err := client.Connect(ctx, clientTransport, nil)
			require.NoError(t, err)
			defer session.Close()
			args := validEC2Args()
			args.DryRun, args.Confirm = boolPtr(false), boolPtr(true)
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: awsEC2RIPurchaseName, Arguments: args})
			require.NoError(t, err)
			require.False(t, result.IsError)
			structured, err := json.Marshal(result.StructuredContent)
			require.NoError(t, err)
			var fields map[string]any
			require.NoError(t, json.Unmarshal(structured, &fields))
			assert.Equal(t, true, fields["success"])
			assert.Equal(t, false, fields["dry_run"])
			assert.Equal(t, 1, fake.purchaseCalls)
			if tc.cost == nil {
				assert.NotContains(t, fields, "cost")
			} else {
				require.Contains(t, fields, "cost")
				assert.Equal(t, *tc.cost, fields["cost"])
			}
			assert.NotContains(t, fields, "on_demand_cost")
			assert.NotContains(t, fields, "estimated_savings")
			assert.NotContains(t, fields, "savings_percentage")
		})
	}
}

// recordingProvider wraps fakeProvider to capture the service/region passed
// to GetServiceClient and always return a fixed ServiceClient.
type recordingProvider struct {
	*fakeProvider
	client     provider.ServiceClient
	gotService *common.ServiceType
	gotRegion  *string
}

func (r *recordingProvider) GetServiceClient(_ context.Context, service common.ServiceType, region string) (provider.ServiceClient, error) {
	*r.gotService = service
	*r.gotRegion = region
	return r.client, nil
}

func TestAWSEC2RIPurchaseRegisteredSchemaHasOfferingClass(t *testing.T) {
	t.Parallel()
	srv := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	require.NoError(t, NewAWSEC2RIPurchaseTool().Register(srv))
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := srv.Connect(ctx, st, nil)
	require.NoError(t, err)
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil).Connect(ctx, ct, nil)
	require.NoError(t, err)
	defer cs.Close()
	list, err := cs.ListTools(ctx, nil)
	require.NoError(t, err)
	require.Len(t, list.Tools, 1)
	raw, err := json.Marshal(list.Tools[0].InputSchema)
	require.NoError(t, err)
	var schema map[string]any
	require.NoError(t, json.Unmarshal(raw, &schema))
	oc, ok := schema["properties"].(map[string]any)["offering_class"].(map[string]any)
	require.True(t, ok, "offering_class must be in the registered tool schema")
	assert.ElementsMatch(t, []any{"standard", "convertible"}, oc["enum"])
	assert.Equal(t, "convertible", oc["default"])
	if req, ok := schema["required"].([]any); ok {
		assert.NotContains(t, req, "offering_class")
	}
	assert.Contains(t, list.Tools[0].Description, "offering_class")
}

func TestAWSEC2RIPurchaseOfferingClassPassThrough(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ in, want string }{
		{"", "convertible"},
		{"convertible", "convertible"},
		{"standard", "standard"},
	} {
		t.Run("real_"+tc.want+"_from_"+tc.in, func(t *testing.T) {
			t.Parallel()
			fake := newClassPricedClient()
			var gotService common.ServiceType
			var gotRegion string
			tool := &awsEC2RIPurchaseTool{
				createProvider: func(_ string, _ *provider.Config) (provider.Provider, error) {
					return &recordingProvider{fakeProvider: &fakeProvider{name: "aws", recClient: ec2MatchingRecClient()}, client: fake, gotService: &gotService, gotRegion: &gotRegion}, nil
				},
			}
			args := validEC2Args()
			args.OfferingClass = tc.in
			args.DryRun = boolPtr(false)
			args.Confirm = boolPtr(true)
			_, resp, err := tool.handle(context.Background(), nil, args)
			require.NoError(t, err)
			assert.Equal(t, tc.want, fake.lastOpts.OfferingClass)
			assert.Equal(t, tc.want, resp.OfferingClass)
		})
	}
}

func TestAWSEC2RIPurchasePreviewShowsOfferingClass(t *testing.T) {
	t.Parallel()
	tool := &awsEC2RIPurchaseTool{createProvider: func(string, *provider.Config) (provider.Provider, error) {
		t.Fatal("dry run must not resolve a provider")
		return nil, nil
	}}
	args := validEC2Args()
	args.OfferingClass = "standard"
	_, resp, err := tool.handle(context.Background(), nil, args)
	require.NoError(t, err)
	assert.True(t, resp.DryRun)
	assert.Equal(t, "standard", resp.OfferingClass)
}

func TestAWSEC2RIPurchaseRejectsUnknownOfferingClass(t *testing.T) {
	t.Parallel()
	tool := &awsEC2RIPurchaseTool{createProvider: func(string, *provider.Config) (provider.Provider, error) {
		t.Fatal("invalid args must not resolve a provider")
		return nil, nil
	}}
	args := validEC2Args()
	args.OfferingClass = "Standard-ish"
	_, _, err := tool.handle(context.Background(), nil, args)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "offering_class")
}

func TestIdempotencyKeyFoldsInOfferingClass(t *testing.T) {
	t.Parallel()
	rec, region, _, _, err := ec2RecommendationFromArgs(validEC2Args())
	require.NoError(t, err)
	assert.NotEqual(t, idempotencyKeyFor(region, rec, "", "", "standard"), idempotencyKeyFor(region, rec, "", "", "convertible"))
}

// TestIdempotencyKeyGoldenCompatibility pins the exact key strings main
// derived before offering_class existed. The EC2 client dedupes only by this
// token, so a retry spanning an upgrade must derive the same one.
func TestIdempotencyKeyGoldenCompatibility(t *testing.T) {
	t.Parallel()
	rec, region, _, _, err := ec2RecommendationFromArgs(validEC2Args())
	require.NoError(t, err)
	const base = "mcp:aws:s:us-east-1:ec2:m5.large:3:3yr:no-upfront:instance_type=m5.large;platform=Linux/UNIX;tenancy=default;scope=region;vcpu=0;memory_gb=0:"
	assert.Equal(t, base, idempotencyKeyFor(region, rec, "s", "", ""))
	assert.Equal(t, base, idempotencyKeyFor(region, rec, "s", "", "convertible"))
	assert.Equal(t, "mcp:aws:s:us-east-1:ec2:m5.large:3:3yr:no-upfront:instance_type=m5.large;platform=Linux/UNIX;tenancy=default;scope=region;vcpu=0;memory_gb=0;offering_class=standard:",
		idempotencyKeyFor(region, rec, "s", "", "standard"))
	assert.Equal(t, base+"n1", idempotencyKeyFor(region, rec, "s", "n1", "convertible"))

	nonEC2 := testRecommendation()
	nonEC2.Service = common.ServiceRDS
	assert.Equal(t, "mcp:aws:s:us-east-1:rds:m5.large:3:3yr:no-upfront::", idempotencyKeyFor("us-east-1", nonEC2, "s", "", ""))
}

func TestAWSEC2RIPurchaseRejectsWrongCaseOfferingClass(t *testing.T) {
	t.Parallel()
	tool := &awsEC2RIPurchaseTool{createProvider: func(string, *provider.Config) (provider.Provider, error) {
		t.Fatal("wrong-case offering_class must be rejected before any provider call")
		return nil, nil
	}}
	args := validEC2Args()
	args.OfferingClass = "Standard"
	args.DryRun = boolPtr(false)
	args.Confirm = boolPtr(true)
	_, _, err := tool.handle(context.Background(), nil, args)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "offering_class")
}

// Not parallel: t.Setenv sets the audit log path.
func TestAWSEC2RIPurchaseAuditRecordCarriesOfferingClass(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	t.Setenv(EnvAuditLog, path)
	fake := newClassPricedClient()
	var gotService common.ServiceType
	var gotRegion string
	tool := &awsEC2RIPurchaseTool{
		createProvider: func(_ string, _ *provider.Config) (provider.Provider, error) {
			return &recordingProvider{fakeProvider: &fakeProvider{name: "aws", recClient: ec2MatchingRecClient()}, client: fake, gotService: &gotService, gotRegion: &gotRegion}, nil
		},
	}
	args := validEC2Args()
	args.OfferingClass = "standard"
	args.DryRun = boolPtr(false)
	args.Confirm = boolPtr(true)
	_, _, err := tool.handle(context.Background(), nil, args)
	require.NoError(t, err)

	lines := readAuditLines(t, path)
	require.Len(t, lines, 1)
	var rec struct {
		Raw map[string]string `json:"raw_recommendation"`
	}
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &rec))
	assert.Equal(t, "standard", rec.Raw["offering_class"])
}

func ec2MatchingRecClient() provider.RecommendationsClient {
	recs := make([]common.Recommendation, 0, 3)
	for _, pay := range []common.PaymentOption{"no-upfront", "partial-upfront", "all-upfront"} {
		recs = append(recs, common.Recommendation{
			Provider: common.ProviderAWS, Service: common.ServiceEC2, Region: "us-east-1",
			ResourceType: "m5.large", Count: 3, Term: "3yr", PaymentOption: pay,
			Details: &common.ComputeDetails{InstanceType: "m5.large", Platform: "Linux/UNIX", Tenancy: "default", Scope: "region"},
		})
	}
	return &fakeRecommendationsClient{recs: recs}
}
