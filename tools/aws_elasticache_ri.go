package tools

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/LeanerCloud/cloud-commitments-go/pkg/common"
	"github.com/LeanerCloud/cloud-commitments-go/pkg/provider"
)

const awsElastiCacheRIPurchaseName = "cudly_aws_elasticache_ri_purchase"

const awsElastiCacheRIPurchaseTitle = "Purchase AWS ElastiCache Reserved Cache Nodes"

var awsElastiCacheRIPurchaseAnnotations = purchaseAnnotations(awsElastiCacheRIPurchaseTitle)

const awsElastiCacheRIPurchaseDescription = "Purchase AWS ElastiCache Reserved Cache Nodes. THIS SPENDS REAL " +
	"MONEY when dry_run=false and confirm=true. Always call with dry_run=true first (the default) to validate " +
	"your parameters before committing; a dry_run never spends money; a no-upfront one never contacts AWS. For " +
	"partial-upfront and all-upfront, the dry run looks up the offering in AWS (read-only, needs credentials) and " +
	"returns its total upfront as approved_upfront and approved_currency; the confirming call (dry_run=false, " +
	"confirm=true) must pass both back unchanged, and is refused without them or when the offering's upfront has " +
	"risen more than 5% above approved_upfront. No-upfront purchases take neither field. " +
	"Before a real purchase, the server checks live recommendations and requires interactive form elicitation " +
	"(typing \"buy <requested> instead of <recommended>\") if count exceeds the recommended quantity."

// elasticacheRIPurchaseArgs is the input schema for
// cudly_aws_elasticache_ri_purchase. engine maps onto common.CacheDetails,
// which providers/aws/services/elasticache/client.go:273-283 requires for
// the offering lookup.
type elasticacheRIPurchaseArgs struct {
	DryRun  *bool `json:"dry_run,omitempty" jsonschema:"preview only, no purchase; defaults to true"`
	Confirm *bool `json:"confirm,omitempty" jsonschema:"required (with dry_run=false) to execute a real purchase; defaults to false"`
	// ApprovedUpfront is a pointer so an omitted figure is told apart from 0.
	ApprovedUpfront           *float64 `json:"approved_upfront,omitempty" jsonschema:"partial-upfront and all-upfront only: copy approved_upfront (total USD upfront for count nodes) from the dry run's response; required on the confirming call, which is refused if the offering's upfront exceeds it by more than 5%"`
	ApprovedCurrency          string   `json:"approved_currency,omitempty" jsonschema:"partial-upfront and all-upfront only: copy approved_currency from the dry run's response; required with approved_upfront on the confirming call"`
	Region                    string   `json:"region" jsonschema:"AWS region, e.g. us-east-1"`
	NodeType                  string   `json:"node_type" jsonschema:"ElastiCache cache node type, e.g. cache.r6g.large"`
	PaymentOption             string   `json:"payment_option" jsonschema:"payment schedule"`
	Engine                    string   `json:"engine" jsonschema:"cache engine"`
	AWSProfile                string   `json:"aws_profile,omitempty" jsonschema:"AWS named profile override (~/.aws/config); default uses ambient credentials"`
	IdempotencyNonce          string   `json:"idempotency_nonce,omitempty" jsonschema:"optional; set to a fresh value to authorize a purchase that is otherwise identical to a previous one (e.g. buy 3 more RIs with the same parameters); leave empty (the default) so retries with identical parameters dedupe and never double-buy"`
	CountOverrideConfirmation string   `json:"count_override_confirmation,omitempty" jsonschema:"optional fallback phrase (buy <requested> instead of <recommended>) used only when the MCP client does not support form elicitation AND the operator has enabled CUDLY_MCP_ALLOW_COUNT_OVERRIDE_PARAM=1; ignored when elicitation is supported"`
	Count                     int      `json:"count" jsonschema:"number of cache nodes to reserve, must be > 0; real purchases are capped by the operator (CUDLY_MCP_MAX_COUNT)"`
	TermYears                 int      `json:"term_years" jsonschema:"commitment length in years"`
}

type awsElastiCacheRIPurchaseTool struct {
	createProvider func(name string, cfg *provider.Config) (provider.Provider, error)
}

// NewAWSElastiCacheRIPurchaseTool builds the cudly_aws_elasticache_ri_purchase tool.
func NewAWSElastiCacheRIPurchaseTool() Registration {
	return &awsElastiCacheRIPurchaseTool{createProvider: provider.CreateProvider}
}

func (t *awsElastiCacheRIPurchaseTool) Descriptor() Descriptor {
	return Descriptor{
		Name:                awsElastiCacheRIPurchaseName,
		Provider:            "aws",
		Product:             "elasticache",
		Action:              "ri_purchase",
		Description:         awsElastiCacheRIPurchaseDescription,
		Annotations:         awsElastiCacheRIPurchaseAnnotations,
		RealPurchaseEnabled: true,
		ExamplePrompts: []string{
			"Preview buying 3 cache.r6g.large redis ElastiCache RIs in us-east-1 for 1 year",
			"Buy an ElastiCache Reserved Cache Node for memcached in eu-west-1 for real",
		},
	}
}

func (t *awsElastiCacheRIPurchaseTool) Register(s *mcp.Server) error {
	schema, err := BuildInputSchema[elasticacheRIPurchaseArgs](map[string]FieldOverride{
		"term_years":        {Enum: []any{int(TermOneYear), int(TermThreeYear)}},
		"payment_option":    {Enum: []any{string(PaymentOptionAllUpfront), string(PaymentOptionPartialUpfront), string(PaymentOptionNoUpfront)}},
		"engine":            {Enum: []any{string(CacheEngineRedis), string(CacheEngineMemcached)}},
		"approved_currency": {Enum: []any{approvedCurrency}},
		"dry_run":           {Default: true},
		"confirm":           {Default: false},
	})
	if err != nil {
		return err
	}
	mcp.AddTool(s, &mcp.Tool{
		Name:        awsElastiCacheRIPurchaseName,
		Description: awsElastiCacheRIPurchaseDescription,
		Annotations: awsElastiCacheRIPurchaseAnnotations,
		InputSchema: schema,
	}, t.handle)
	return nil
}

func (t *awsElastiCacheRIPurchaseTool) handle(ctx context.Context, callReq *mcp.CallToolRequest, args elasticacheRIPurchaseArgs) (*mcp.CallToolResult, PurchaseResponse, error) {
	rec, region, dryRun, confirm, err := elasticacheRecommendationFromArgs(args)
	if err != nil {
		return nil, PurchaseResponse{}, err
	}

	req := PurchaseRequest{
		Region:          region,
		Recommendation:  rec,
		DryRun:          dryRun,
		Confirm:         confirm,
		Nonce:           args.IdempotencyNonce,
		CredentialScope: requestCredentialScope(args.AWSProfile, dryRun, "AWS_PROFILE"),
	}
	cfg := &provider.Config{Name: string(common.ProviderAWS), AWSProfile: CredentialScope(args.AWSProfile), Region: region}
	wireCountPurchaseLookup(&req, callReq, args.CountOverrideConfirmation, t.createProvider, cfg)
	// A confirmed upfront purchase carries the dry run's figure into the
	// recommendation so the provider's approved-upfront check runs.
	err = applyApprovedFigures(&req.Recommendation, args.ApprovedUpfront, args.ApprovedCurrency, "ElastiCache", !dryRun && confirm)
	if err != nil {
		return nil, PurchaseResponse{}, err
	}
	quote, err := previewUpfrontQuote(ctx, &req, "ElastiCache", func(ctx context.Context) (*common.OfferingDetails, error) {
		client, resolveErr := req.ResolveClient(ctx)
		if resolveErr != nil {
			return nil, fmt.Errorf("dry run: resolve the AWS ElastiCache client to price the offering: %w", resolveErr)
		}
		od, priceErr := priceOffering(ctx, client, req.Recommendation)
		if priceErr != nil {
			return nil, fmt.Errorf("dry run: cannot fetch the ElastiCache offering's upfront price: %w", priceErr)
		}
		return od, nil
	})
	if err != nil {
		return nil, PurchaseResponse{}, err
	}

	callRes, resp, err := ExecutePurchaseResult(ctx, req)
	if err != nil {
		return nil, PurchaseResponse{}, err
	}
	if callRes != nil {
		return callRes, PurchaseResponse{}, nil
	}
	if quote != nil {
		resp.ApprovedUpfront = &quote.total
		resp.ApprovedCurrency = quote.currency
	}
	return nil, *resp, nil
}

// elasticacheRecommendationFromArgs validates args and builds the
// common.Recommendation to purchase, the effective region (trimmed of any
// surrounding whitespace), and the effective dry_run/confirm booleans.
func elasticacheRecommendationFromArgs(args elasticacheRIPurchaseArgs) (rec common.Recommendation, region string, dryRun, confirm bool, err error) {
	region, err = requireNonBlank("region", args.Region)
	if err != nil {
		return common.Recommendation{}, "", false, false, err
	}
	nodeType, err := requireNonBlank("node_type", args.NodeType)
	if err != nil {
		return common.Recommendation{}, "", false, false, err
	}
	if args.Count <= 0 {
		return common.Recommendation{}, "", false, false, fmt.Errorf("count must be > 0, got %d", args.Count)
	}
	term, err := ValidateTermYears(args.TermYears)
	if err != nil {
		return common.Recommendation{}, "", false, false, err
	}
	paymentOption, err := ValidatePaymentOption(args.PaymentOption)
	if err != nil {
		return common.Recommendation{}, "", false, false, err
	}
	engine, err := ValidateCacheEngine(args.Engine)
	if err != nil {
		return common.Recommendation{}, "", false, false, err
	}

	rec = common.Recommendation{
		Provider:       common.ProviderAWS,
		Service:        common.ServiceElastiCache,
		Region:         region,
		ResourceType:   nodeType,
		Count:          args.Count,
		CommitmentType: common.CommitmentReservedInstance,
		Term:           common.Term(term.RecommendationTerm()),
		PaymentOption:  common.PaymentOption(paymentOption),
		Details: &common.CacheDetails{
			Engine:   string(engine),
			NodeType: nodeType,
		},
	}

	dryRun, confirm = ResolveDryRunConfirm(args.DryRun, args.Confirm)
	return rec, region, dryRun, confirm, nil
}

// resolveClient returns the ResolveClientFunc that ExecutePurchase invokes
// only for a real purchase. region is the effective, already-validated-and-
// trimmed region returned by elasticacheRecommendationFromArgs -- not
// args.Region -- so a real purchase never resolves the provider/service
// client against a raw, un-trimmed value.
func (t *awsElastiCacheRIPurchaseTool) resolveClient(args elasticacheRIPurchaseArgs, region string) ResolveClientFunc {
	return func(ctx context.Context) (provider.ServiceClient, error) {
		cfg := &provider.Config{Name: string(common.ProviderAWS), AWSProfile: CredentialScope(args.AWSProfile), Region: region}
		prov, err := t.createProvider(string(common.ProviderAWS), cfg)
		if err != nil {
			return nil, err
		}
		return prov.GetServiceClient(ctx, common.ServiceElastiCache, region)
	}
}
