package tools

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/LeanerCloud/cloud-commitments-go/pkg/common"
	"github.com/LeanerCloud/cloud-commitments-go/pkg/provider"
)

func TestSimpleRedshiftWiresGate(t *testing.T) {
	t.Setenv(EnvBudgetState, filepath.Join(t.TempDir(), "budget.json"))
	tool := NewAWSRedshiftRIPurchaseTool().(*simpleAWSRIPurchaseTool)
	tool.createProvider = func(string, *provider.Config) (provider.Provider, error) {
		return &recordingProvider{
			fakeProvider: &fakeProvider{name: "aws", recErr: errors.New("redshift rec lookup reached")},
			client:       &fakeServiceClient{purchaseResult: common.PurchaseResult{Success: true}},
			gotService:   new(common.ServiceType), gotRegion: new(string),
		}, nil
	}
	args := validSimpleArgs()
	args.DryRun, args.Confirm = boolPtr(false), boolPtr(true)
	args.ApprovedUpfront, args.ApprovedCurrency = floatPtr(1000), "USD"
	_, _, err := tool.handle(context.Background(), nil, args)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "redshift rec lookup reached")
}

func connectEC2OverrideServer(
	t *testing.T,
	recommended int,
	clientOpts *mcp.ClientOptions,
) (*mcp.ClientSession, *fakeServiceClient, context.Context) {
	t.Helper()
	fake := &fakeServiceClient{purchaseResult: common.PurchaseResult{Success: true, CommitmentID: "ri-elicit"}}
	var recs []common.Recommendation
	if recommended > 0 {
		recs = []common.Recommendation{{
			Provider: common.ProviderAWS, Service: common.ServiceEC2, Region: "us-east-1",
			ResourceType: "m5.large", Count: recommended, Term: "3yr", PaymentOption: "no-upfront",
			Details: &common.ComputeDetails{Platform: "Linux/UNIX", Tenancy: "default", Scope: "region"},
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

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)

	server := mcp.NewServer(&mcp.Implementation{Name: "test-server"}, nil)
	require.NoError(t, tool.Register(server))
	ct, st := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ss.Close() })

	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-client"}, clientOpts).Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	return cs, fake, ctx
}

func TestElicitationProtocolPaths(t *testing.T) {
	t.Run("within recommended skips elicitation", func(t *testing.T) {
		resetBudget(t, "10000")
		var elicitCalls atomic.Int32
		session, fake, ctx := connectEC2OverrideServer(t, 3, &mcp.ClientOptions{
			ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
				elicitCalls.Add(1)
				return &mcp.ElicitResult{Action: "decline"}, nil
			},
		})
		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: awsEC2RIPurchaseName,
			Arguments: map[string]any{
				"region": "us-east-1", "instance_type": "m5.large", "count": 3,
				"term_years": 3, "payment_option": "no-upfront", "aws_profile": "p",
				"dry_run": false, "confirm": true,
			},
		})
		require.NoError(t, err)
		require.False(t, res.IsError)
		assert.Zero(t, elicitCalls.Load())
		assert.Equal(t, 1, fake.purchaseCalls)
	})

	t.Run("accept exact and trimmed phrase succeeds and checks schema", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			answer      string
			recommended int
		}{
			{name: "exact", recommended: 2, answer: "buy 5 instead of 2"},
			{name: "trimmed", recommended: 0, answer: "  buy 5 instead of 0 \n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				resetBudget(t, "10000")
				var gotMode string
				var gotMsg string
				session, fake, ctx := connectEC2OverrideServer(t, tc.recommended, &mcp.ClientOptions{
					Capabilities: &mcp.ClientCapabilities{
						Elicitation: &mcp.ElicitationCapabilities{Form: &mcp.FormElicitationCapabilities{}},
					},
					ElicitationHandler: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
						gotMode = req.Params.Mode
						gotMsg = req.Params.Message
						return &mcp.ElicitResult{
							Action:  "accept",
							Content: map[string]any{"confirmation": tc.answer},
						}, nil
					},
				})
				res, err := session.CallTool(ctx, &mcp.CallToolParams{
					Name: awsEC2RIPurchaseName,
					Arguments: map[string]any{
						"region": "us-east-1", "instance_type": "m5.large", "count": 5,
						"term_years": 3, "payment_option": "no-upfront", "aws_profile": "p",
						"dry_run": false, "confirm": true,
					},
				})
				require.NoError(t, err)
				require.False(t, res.IsError, "expected purchase to succeed: %+v", res.Content)
				assert.Equal(t, "form", gotMode)
				assert.Contains(t, gotMsg, "buy 5 instead of")
				assert.Equal(t, 1, fake.purchaseCalls)
			})
		}
	})

	t.Run("decline cancel wrong phrase non-string or error refuses without budget spend", func(t *testing.T) {
		cases := []struct {
			res         *mcp.ElicitResult
			err         error
			name        string
			wantCallErr bool
		}{
			{name: "decline", res: &mcp.ElicitResult{Action: "decline"}},
			{name: "cancel", res: &mcp.ElicitResult{Action: "cancel"}},
			{name: "wrong phrase", res: &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmation": "yes"}}},
			{name: "wrong case", res: &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmation": "Buy 5 instead of 2"}}},
			{name: "extra space", res: &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmation": "buy  5 instead of 2"}}},
			{name: "boolean content", res: &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmation": true}}, wantCallErr: true},
			{name: "handler error", err: errors.New("user closed dialog"), wantCallErr: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				resetBudget(t, "10000")
				session, fake, ctx := connectEC2OverrideServer(t, 2, &mcp.ClientOptions{
					ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
						return tc.res, tc.err
					},
				})
				res, err := session.CallTool(ctx, &mcp.CallToolParams{
					Name: awsEC2RIPurchaseName,
					Arguments: map[string]any{
						"region": "us-east-1", "instance_type": "m5.large", "count": 5,
						"term_years": 3, "payment_option": "no-upfront", "aws_profile": "p",
						"dry_run": false, "confirm": true,
					},
				})
				if tc.wantCallErr {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
					require.True(t, res.IsError)
				}
				assert.Zero(t, fake.purchaseCalls)
				assert.Zero(t, processBudget.committedUSD())
			})
		}
	})

	t.Run("fallback param cannot bypass elicitation when supported", func(t *testing.T) {
		resetBudget(t, "10000")
		t.Setenv(EnvAllowCountOverrideParam, "1")
		var elicitCalls atomic.Int32
		session, fake, ctx := connectEC2OverrideServer(t, 2, &mcp.ClientOptions{
			ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
				elicitCalls.Add(1)
				return &mcp.ElicitResult{Action: "decline"}, nil
			},
		})
		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: awsEC2RIPurchaseName,
			Arguments: map[string]any{
				"region": "us-east-1", "instance_type": "m5.large", "count": 5,
				"term_years": 3, "payment_option": "no-upfront", "aws_profile": "p",
				"dry_run": false, "confirm": true,
				"count_override_confirmation": "buy 5 instead of 2",
			},
		})
		require.NoError(t, err)
		require.True(t, res.IsError)
		assert.Equal(t, int32(1), elicitCalls.Load(), "must elicit instead of accepting parameter bypass")
		assert.Zero(t, fake.purchaseCalls)
	})

	t.Run("url-only elicitation treated as form-unsupported", func(t *testing.T) {
		resetBudget(t, "10000")
		t.Setenv(EnvAllowCountOverrideParam, "")
		var elicitCalls atomic.Int32
		session, fake, ctx := connectEC2OverrideServer(t, 2, &mcp.ClientOptions{
			Capabilities: &mcp.ClientCapabilities{
				Elicitation: &mcp.ElicitationCapabilities{URL: &mcp.URLElicitationCapabilities{}},
			},
			ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
				elicitCalls.Add(1)
				return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmation": "buy 5 instead of 2"}}, nil
			},
		})
		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: awsEC2RIPurchaseName,
			Arguments: map[string]any{
				"region": "us-east-1", "instance_type": "m5.large", "count": 5,
				"term_years": 3, "payment_option": "no-upfront", "aws_profile": "p",
				"dry_run": false, "confirm": true,
				"count_override_confirmation": "buy 5 instead of 2",
			},
		})
		require.NoError(t, err)
		require.True(t, res.IsError)
		assert.Zero(t, elicitCalls.Load())
		assert.Zero(t, fake.purchaseCalls)
	})
}
