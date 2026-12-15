package tools

import (
	"context"
	"errors"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/LeanerCloud/cloud-commitments-go/pkg/common"
	"github.com/LeanerCloud/cloud-commitments-go/pkg/provider"
)

func TestMatchRecommendedCountAcrossProvidersAndDimensions(t *testing.T) {
	t.Parallel()

	t.Run("ec2 matches exact compute details and sums rows", func(t *testing.T) {
		t.Parallel()
		target := common.Recommendation{
			Provider: common.ProviderAWS, Service: common.ServiceEC2, Region: "us-east-1",
			ResourceType: "m5.large", Count: 5, Term: "3yr", PaymentOption: "no-upfront",
			Details: &common.ComputeDetails{Platform: "Linux/UNIX", Tenancy: "default", Scope: "region"},
		}
		recs := []common.Recommendation{
			// Matches real parser Scope ("Region") (2)
			{Provider: common.ProviderAWS, Service: common.ServiceEC2, Region: "us-east-1", ResourceType: "m5.large", Count: 2, Term: "3yr", PaymentOption: "no-upfront", Details: &common.ComputeDetails{Platform: "Linux/UNIX", Tenancy: "default", Scope: "Region"}},
			// Matches via ServiceCompute alias, legacy "shared" tenancy, and lowercase "region" scope (3)
			{Provider: common.ProviderAWS, Service: common.ServiceCompute, Region: "us-east-1", ResourceType: "m5.large", Count: 3, Term: "3yr", PaymentOption: "no-upfront", Details: &common.ComputeDetails{Platform: "Linux/UNIX", Tenancy: "shared", Scope: "region"}},
			// Platform mismatch
			{Provider: common.ProviderAWS, Service: common.ServiceEC2, Region: "us-east-1", ResourceType: "m5.large", Count: 10, Term: "3yr", PaymentOption: "no-upfront", Details: &common.ComputeDetails{Platform: "Windows", Tenancy: "default", Scope: "Region"}},
			// Tenancy mismatch
			{Provider: common.ProviderAWS, Service: common.ServiceEC2, Region: "us-east-1", ResourceType: "m5.large", Count: 10, Term: "3yr", PaymentOption: "no-upfront", Details: &common.ComputeDetails{Platform: "Linux/UNIX", Tenancy: "dedicated", Scope: "Region"}},
			// Scope mismatch ("Availability Zone" != "region")
			{Provider: common.ProviderAWS, Service: common.ServiceEC2, Region: "us-east-1", ResourceType: "m5.large", Count: 10, Term: "3yr", PaymentOption: "no-upfront", Details: &common.ComputeDetails{Platform: "Linux/UNIX", Tenancy: "default", Scope: "Availability Zone"}},
			// Missing details
			{Provider: common.ProviderAWS, Service: common.ServiceEC2, Region: "us-east-1", ResourceType: "m5.large", Count: 10, Term: "3yr", PaymentOption: "no-upfront"},
		}
		assert.Equal(t, 5, matchRecommendedCount(target, recs))

		azTarget := target
		azTarget.Details = &common.ComputeDetails{Platform: "Linux/UNIX", Tenancy: "default", Scope: "availability-zone"}
		assert.Equal(t, 10, matchRecommendedCount(azTarget, recs), "parser 'Availability Zone' must match MCP 'availability-zone'")
	})

	t.Run("rds normalizes Cost Explorer engine names and checks az_config", func(t *testing.T) {
		t.Parallel()
		target := common.Recommendation{
			Provider: common.ProviderAWS, Service: common.ServiceRDS, Region: "us-east-1",
			ResourceType: "db.r6g.large", Count: 2, Term: "3yr", PaymentOption: "no-upfront",
			Details: &common.DatabaseDetails{Engine: "postgres", AZConfig: "multi-az"},
		}
		recs := []common.Recommendation{
			{Provider: common.ProviderAWS, Service: common.ServiceRDS, Region: "us-east-1", ResourceType: "db.r6g.large", Count: 2, Term: "3yr", PaymentOption: "no-upfront", Details: &common.DatabaseDetails{Engine: "PostgreSQL", AZConfig: "multi-az"}},
			{Provider: common.ProviderAWS, Service: common.ServiceRDS, Region: "us-east-1", ResourceType: "db.r6g.large", Count: 9, Term: "3yr", PaymentOption: "no-upfront", Details: &common.DatabaseDetails{Engine: "PostgreSQL", AZConfig: "single-az"}},
			{Provider: common.ProviderAWS, Service: common.ServiceRDS, Region: "us-east-1", ResourceType: "db.r6g.large", Count: 9, Term: "3yr", PaymentOption: "no-upfront", Details: &common.DatabaseDetails{Engine: "mysql", AZConfig: "multi-az"}},
		}
		assert.Equal(t, 2, matchRecommendedCount(target, recs))
	})

	t.Run("elasticache checks engine", func(t *testing.T) {
		t.Parallel()
		target := common.Recommendation{
			Provider: common.ProviderAWS, Service: common.ServiceElastiCache, Region: "us-east-1",
			ResourceType: "cache.r6g.large", Count: 3, Term: "1yr", PaymentOption: "no-upfront",
			Details: &common.CacheDetails{Engine: "redis"},
		}
		recs := []common.Recommendation{
			{Provider: common.ProviderAWS, Service: common.ServiceElastiCache, Region: "us-east-1", ResourceType: "cache.r6g.large", Count: 3, Term: "1yr", PaymentOption: "no-upfront", Details: &common.CacheDetails{Engine: "Redis"}},
			{Provider: common.ProviderAWS, Service: common.ServiceElastiCache, Region: "us-east-1", ResourceType: "cache.r6g.large", Count: 9, Term: "1yr", PaymentOption: "no-upfront", Details: &common.CacheDetails{Engine: "memcached"}},
		}
		assert.Equal(t, 3, matchRecommendedCount(target, recs))
	})

	t.Run("azure maps upfront and monthly variants", func(t *testing.T) {
		t.Parallel()
		upfrontTarget := common.Recommendation{
			Provider: common.ProviderAzure, Service: common.ServiceCompute, Region: "eastus",
			ResourceType: "Standard_D2s_v3", Count: 2, Term: "3yr", PaymentOption: "all-upfront",
		}
		monthlyTarget := upfrontTarget
		monthlyTarget.PaymentOption = "no-upfront"
		recs := []common.Recommendation{
			{Provider: common.ProviderAzure, Service: common.ServiceCompute, Region: "eastus", ResourceType: "Standard_D2s_v3", Count: 4, Term: "3yr", PaymentOption: "upfront"},
			{Provider: common.ProviderAzure, Service: common.ServiceCompute, Region: "eastus", ResourceType: "Standard_D2s_v3", Count: 1, Term: "3yr", PaymentOption: "monthly"},
		}
		assert.Equal(t, 4, matchRecommendedCount(upfrontTarget, recs))
		assert.Equal(t, 1, matchRecommendedCount(monthlyTarget, recs))
	})

	t.Run("gcp matches region machine type and term without memory equality", func(t *testing.T) {
		t.Parallel()
		target := common.Recommendation{
			Provider: common.ProviderGCP, Service: common.ServiceCompute, Region: "us-central1",
			ResourceType: "n2-standard-4", Count: 4, Term: "1yr", PaymentOption: "monthly",
			Details: common.ComputeDetails{InstanceType: "n2-standard-4", MemoryGB: 16},
		}
		recs := []common.Recommendation{
			{Provider: common.ProviderGCP, Service: common.ServiceCompute, Region: "us-central1", ResourceType: "n2-standard-4", Count: 6, Term: "1yr", PaymentOption: "monthly", Details: common.ComputeDetails{MemoryGB: 32}},
			{Provider: common.ProviderGCP, Service: common.ServiceCompute, Region: "us-east1", ResourceType: "n2-standard-4", Count: 10, Term: "1yr", PaymentOption: "monthly"},
			{Provider: common.ProviderGCP, Service: common.ServiceCompute, Region: "us-central1", ResourceType: "n2-standard-4", Count: 10, Term: "3yr", PaymentOption: "monthly"},
		}
		assert.Equal(t, 6, matchRecommendedCount(target, recs))
	})
}

func TestQuantityGateLookupFailureFailsClosedWithoutBudgetConsume(t *testing.T) {
	resetBudget(t, "10000")
	t.Setenv(EnvAllowCountOverrideParam, "1")

	cases := []struct {
		name      string
		recClient provider.RecommendationsClient
		recErr    error
		wantSub   string
	}{
		{
			name:    "recommendations client error",
			recErr:  errors.New("ce throttled"),
			wantSub: "ce throttled",
		},
		{
			name:      "nil recommendations client",
			recClient: nil,
			wantSub:   "returned nil client",
		},
		{
			name:      "GetRecommendations error",
			recClient: &fakeRecommendationsClient{err: errors.New("api unreachable")},
			wantSub:   "api unreachable",
		},
		{
			name: "GCP partial failed region matches purchase region",
			recClient: &fakeRecommendationsClient{
				err: &fakeGCPPartial{failed: []string{"us-central1"}},
			},
			wantSub: "incomplete for region us-central1",
		},
		{
			name: "GCP partial skipped recommendations when unmatched",
			recClient: &fakeRecommendationsClient{
				err: &fakeGCPPartial{skipped: 2},
			},
			wantSub: "cannot verify live recommendation count",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeServiceClient{purchaseResult: common.PurchaseResult{Success: true}}
			tool := &gcpComputeEngineCUDPurchaseTool{
				createProvider: func(string, *provider.Config) (provider.Provider, error) {
					return &recordingProvider{
						fakeProvider: &fakeProvider{name: "gcp", recClient: tc.recClient, recErr: tc.recErr},
						client:       fake, gotService: new(common.ServiceType), gotRegion: new(string),
					}, nil
				},
			}
			args := validGCPCUDArgs()
			args.DryRun = boolPtr(false)
			args.Confirm = boolPtr(true)
			args.CountOverrideConfirmation = "buy 4 instead of 0"

			_, _, err := tool.handle(context.Background(), nil, args)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantSub)
			assert.Zero(t, fake.purchaseCalls)
			assert.Zero(t, processBudget.committedUSD(), "refusal must not consume budget")
		})
	}
}

func TestDryRunNeverLooksUpRecommendationsOrElicits(t *testing.T) {
	t.Parallel()
	resolveCalled := false
	tool := &awsEC2RIPurchaseTool{
		createProvider: func(string, *provider.Config) (provider.Provider, error) {
			resolveCalled = true
			return nil, errors.New("dry_run must not resolve provider")
		},
	}
	args := validEC2Args()
	args.Count = 99
	args.Confirm = boolPtr(true) // dry_run stays true by default

	_, resp, err := tool.handle(context.Background(), nil, args)
	require.NoError(t, err)
	assert.True(t, resp.DryRun)
	assert.False(t, resolveCalled)
}

func TestOptInFallbackParameterContract(t *testing.T) {
	runEC2 := func(t *testing.T, requested, recommended int, confirmation string) (*fakeServiceClient, error) {
		t.Helper()
		fake := &fakeServiceClient{purchaseResult: common.PurchaseResult{Success: true, CommitmentID: "ri-1"}}
		var recs []common.Recommendation
		if recommended > 0 {
			recs = []common.Recommendation{{
				Provider: common.ProviderAWS, Service: common.ServiceEC2, Region: "us-east-1",
				ResourceType: "m5.large", Count: recommended, Term: "3yr", PaymentOption: "no-upfront",
				Details: &common.ComputeDetails{Platform: "Linux/UNIX", Tenancy: "default", Scope: "Region"},
			}}
		}
		tool := &awsEC2RIPurchaseTool{
			createProvider: func(string, *provider.Config) (provider.Provider, error) {
				return &recordingProvider{
					fakeProvider: &fakeProvider{name: "aws", recClient: &fakeRecommendationsClient{recs: recs}},
					client:       fake, gotService: new(common.ServiceType), gotRegion: new(string),
				}, nil
			},
		}
		args := validEC2Args()
		args.Count = requested
		args.DryRun = boolPtr(false)
		args.Confirm = boolPtr(true)
		args.CountOverrideConfirmation = confirmation
		_, _, err := tool.handle(context.Background(), nil, args)
		return fake, err
	}

	t.Run("default off refuses even with matching phrase and names CLI and web UI", func(t *testing.T) {
		resetBudget(t, "10000")
		t.Setenv(EnvAllowCountOverrideParam, "")
		fake, err := runEC2(t, 5, 2, "buy 5 instead of 2")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "buy 5 instead of 2")
		assert.Contains(t, err.Error(), "--confirm-over-recommended")
		assert.Contains(t, err.Error(), "web UI")
		assert.Contains(t, err.Error(), EnvAllowCountOverrideParam)
		assert.Zero(t, fake.purchaseCalls)
		assert.Zero(t, processBudget.committedUSD())
	})

	t.Run("enabled allows exact match and recommended 0", func(t *testing.T) {
		resetBudget(t, "10000")
		t.Setenv(EnvAllowCountOverrideParam, "1")
		fake, err := runEC2(t, 5, 0, "buy 5 instead of 0")
		require.NoError(t, err)
		assert.Equal(t, 1, fake.purchaseCalls)
	})

	t.Run("enabled rejects missing or malformed phrase", func(t *testing.T) {
		resetBudget(t, "10000")
		t.Setenv(EnvAllowCountOverrideParam, "true")
		for _, bad := range []string{"", "Buy 5 instead of 2", "buy  5 instead of 2", "buy 5 instead of 0"} {
			fake, err := runEC2(t, 5, 2, bad)
			require.Error(t, err, "phrase %q must be refused", bad)
			assert.Contains(t, err.Error(), "buy 5 instead of 2")
			assert.Zero(t, fake.purchaseCalls)
		}
		assert.Zero(t, processBudget.committedUSD())
	})
}

func TestAllCountBasedToolsWireRecommendationGateAndSavingsPlanExempt(t *testing.T) {
	t.Parallel()
	failingCP := func(string, *provider.Config) (provider.Provider, error) {
		return &recordingProvider{
			fakeProvider: &fakeProvider{
				name:   "aws",
				recErr: errors.New("sentinel rec lookup reached"),
			},
			client:     &fakeServiceClient{purchaseResult: common.PurchaseResult{Success: true}},
			gotService: new(common.ServiceType), gotRegion: new(string),
		}, nil
	}

	assertRefused := func(name string, call func() error) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := call()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "sentinel rec lookup reached")
		})
	}

	assertRefused("ec2", func() error {
		a := validEC2Args()
		a.DryRun, a.Confirm = boolPtr(false), boolPtr(true)
		_, _, err := (&awsEC2RIPurchaseTool{createProvider: failingCP}).handle(context.Background(), nil, a)
		return err
	})
	assertRefused("rds", func() error {
		a := validRDSArgs()
		a.DryRun, a.Confirm = boolPtr(false), boolPtr(true)
		_, _, err := (&awsRDSRIPurchaseTool{createProvider: failingCP}).handle(context.Background(), nil, a)
		return err
	})
	assertRefused("elasticache", func() error {
		a := validElastiCacheArgs()
		a.DryRun, a.Confirm = boolPtr(false), boolPtr(true)
		_, _, err := (&awsElastiCacheRIPurchaseTool{createProvider: failingCP}).handle(context.Background(), nil, a)
		return err
	})
	for name, ctor := range simpleToolConstructors() {
		if name == "redshift" {
			continue // needs durable attempt store env; covered below in TestSimpleRedshiftWiresGate
		}
		assertRefused(name, func() error {
			tool := ctor().(*simpleAWSRIPurchaseTool)
			tool.createProvider = failingCP
			a := validSimpleArgs()
			a.DryRun, a.Confirm = boolPtr(false), boolPtr(true)
			a.ApprovedUpfront, a.ApprovedCurrency = floatPtr(1000), "USD"
			_, _, err := tool.handle(context.Background(), nil, a)
			return err
		})
	}
	assertRefused("azure", func() error {
		a := validAzureComputeArgs()
		a.DryRun, a.Confirm = boolPtr(false), boolPtr(true)
		_, _, err := (&azureComputeRIPurchaseTool{createProvider: failingCP}).handle(context.Background(), nil, a)
		return err
	})
	assertRefused("gcp", func() error {
		a := validGCPCUDArgs()
		a.DryRun, a.Confirm = boolPtr(false), boolPtr(true)
		_, _, err := (&gcpComputeEngineCUDPurchaseTool{createProvider: failingCP}).handle(context.Background(), nil, a)
		return err
	})

	t.Run("savingsplans exempt in M1", func(t *testing.T) {
		t.Parallel()
		a := validSavingsPlansArgs()
		a.DryRun, a.Confirm = boolPtr(false), boolPtr(true)
		_, resp, err := (&awsSavingsPlansPurchaseTool{createProvider: failingCP}).handle(context.Background(), nil, a)
		require.NoError(t, err)
		assert.True(t, resp.Success)
	})
}

func TestValidateElicitQuantityResult(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		res     *mcp.ElicitResult
		wantErr string
	}{
		{name: "exact accept", res: &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmation": "buy 5 instead of 2"}}},
		{name: "trimmed accept", res: &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmation": "  buy 5 instead of 2\n"}}},
		{name: "nil result", res: nil, wantErr: "not accepted"},
		{name: "decline", res: &mcp.ElicitResult{Action: "decline"}, wantErr: "action=decline"},
		{name: "cancel", res: &mcp.ElicitResult{Action: "cancel"}, wantErr: "action=cancel"},
		{name: "missing field", res: &mcp.ElicitResult{Action: "accept", Content: map[string]any{}}, wantErr: "missing string"},
		{name: "boolean instead of string", res: &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmation": true}}, wantErr: "missing string"},
		{name: "wrong case", res: &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmation": "Buy 5 instead of 2"}}, wantErr: "did not match"},
		{name: "extra internal space", res: &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmation": "buy  5 instead of 2"}}, wantErr: "did not match"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := validateElicitQuantityResult(tc.res, 5, 2)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}
