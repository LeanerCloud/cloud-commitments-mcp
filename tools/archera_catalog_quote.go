package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/LeanerCloud/cloud-commitments-go/pkg/common"
	"github.com/LeanerCloud/cloud-commitments-go/pkg/insurance"
)

const (
	archeraCatalogQuoteName  = "cudly_archera_catalog_quote"
	archeraCatalogQuoteTitle = "Archera catalog quote (read-only beta)"

	// EnvArcheraBetaCatalog gates cudly_archera_catalog_quote (default OFF).
	// The Beta v1 catalog contract is spec-derived and requires #798 live
	// verification and privacy sign-off before an operator opts in.
	EnvArcheraBetaCatalog = "CUDLY_MCP_ARCHERA_BETA_CATALOG"

	archeraCatalogSpecNotice = "Spec-derived Beta v1 catalog contract; requires #798 live verification. Not a bindable quote."

	archeraCatalogQuoteDescription = "Read-only Archera Beta v1 catalog quote for an AWS EC2 Reserved Instance " +
		"shape (region, instance_type, count, term_years, payment_option, platform, tenancy). " +
		"Disabled by default: requires #798 live verification, privacy sign-off, and operator opt-in via " +
		"CUDLY_MCP_ARCHERA_BETA_CATALOG=true plus ARCHERA_API_KEY and ARCHERA_ORG_ID; when disabled or unconfigured, " +
		"returns an error and sends no request. Sends no cloud account, platform, or user identifiers. Reads " +
		"https://api.archera.ai only, makes no purchase, and enrolls nothing. Money is exact decimal text or null; " +
		"API states no currency; both partnership disclosures accompany the result."
)

var archeraCatalogQuoteMessages = map[insurance.RecommendationQuoteStatus]string{
	insurance.QuoteStatusQuote:       "Exact Archera catalog SKU matched this EC2 RI shape; figures are hypothetical catalog quotes, not a bindable quote.",
	insurance.QuoteStatusUnavailable: "No eligible Archera catalog quote is available for this EC2 RI shape; no figure is given.",
	insurance.QuoteStatusAmbiguous:   "More than one Archera catalog SKU matched this EC2 RI shape; no figure is given.",
	insurance.QuoteStatusIneligible:  "This recommendation is not an eligible AWS EC2 Reserved Instance; Archera was not called.",
}

type archeraCatalogQuoteArgs struct {
	Region        string `json:"region" jsonschema:"AWS region, e.g. us-east-1"`
	InstanceType  string `json:"instance_type" jsonschema:"EC2 instance type, e.g. m5.large"`
	PaymentOption string `json:"payment_option" jsonschema:"payment schedule"`
	Platform      string `json:"platform,omitempty" jsonschema:"RI product description (operating system); defaults to Linux/UNIX"`
	Tenancy       string `json:"tenancy,omitempty" jsonschema:"instance tenancy; defaults to default"`
	Count         int    `json:"count" jsonschema:"number of instances to quote, must be > 0"`
	TermYears     int    `json:"term_years" jsonschema:"commitment length in years"`
}

func validateCatalogToken(field, val string) (string, error) {
	if val == "" || len(val) > archeraMaxIdentityText || val != insurance.StripUnsafe(strings.TrimSpace(val)) || strings.ContainsAny(val, " \t") {
		return "", fmt.Errorf("%s must be non-empty text without whitespace or control characters, at most %d bytes", field, archeraMaxIdentityText)
	}
	return val, nil
}

func (a archeraCatalogQuoteArgs) toRecommendation() (*common.Recommendation, error) {
	region, err := validateCatalogToken("region", a.Region)
	if err != nil {
		return nil, err
	}
	instanceType, err := validateCatalogToken("instance_type", a.InstanceType)
	if err != nil {
		return nil, err
	}
	if a.Count <= 0 {
		return nil, errors.New("count must be > 0")
	}
	term, err := ValidateTermYears(a.TermYears)
	if err != nil {
		return nil, err
	}
	payment, err := ValidatePaymentOption(a.PaymentOption)
	if err != nil {
		return nil, err
	}
	platform, tenancy, err := a.platformAndTenancy()
	if err != nil {
		return nil, err
	}
	return &common.Recommendation{
		Provider:       common.ProviderAWS,
		Service:        common.ServiceEC2,
		Region:         region,
		ResourceType:   instanceType,
		CommitmentType: common.CommitmentReservedInstance,
		Term:           common.Term(term.RecommendationTerm()),
		PaymentOption:  common.PaymentOption(payment),
		Count:          a.Count,
		Details:        &common.ComputeDetails{InstanceType: instanceType, Platform: platform, Tenancy: tenancy},
	}, nil
}

func (a archeraCatalogQuoteArgs) platformAndTenancy() (platform, tenancy string, err error) {
	platformRaw := strings.TrimSpace(a.Platform)
	if platformRaw == "" {
		platformRaw = string(ec2types.RIProductDescriptionLinuxUnix)
	}
	plat, err := ValidatePlatform(platformRaw)
	if err != nil {
		return "", "", err
	}
	tenancyRaw := strings.TrimSpace(a.Tenancy)
	if tenancyRaw == "" {
		tenancyRaw = string(TenancyDefault)
	}
	ten, err := ValidateTenancy(tenancyRaw)
	if err != nil {
		return "", "", err
	}
	return string(plat), string(ten), nil
}

type archeraCatalogQuoteResult struct {
	Quote                 *insurance.CatalogRecommendationDTO `json:"quote"`
	Status                string                              `json:"status"`
	Reason                string                              `json:"reason"`
	PricingStatus         string                              `json:"pricing_status,omitempty"`
	Message               string                              `json:"message"`
	NonGatingDisclosure   string                              `json:"non_gating_disclosure"`
	SponsorshipDisclosure string                              `json:"sponsorship_disclosure"`
	SpecDerivedNotice     string                              `json:"spec_derived_notice"`
}

type archeraCatalogQuoteTool struct{ httpClient *http.Client }

// NewArcheraCatalogQuoteTool builds the default-off cudly_archera_catalog_quote tool.
func NewArcheraCatalogQuoteTool() Registration { return &archeraCatalogQuoteTool{} }

func (t *archeraCatalogQuoteTool) Descriptor() Descriptor {
	return Descriptor{
		Name:           archeraCatalogQuoteName,
		Description:    archeraCatalogQuoteDescription,
		Annotations:    readOnlyAnnotations(archeraCatalogQuoteTitle, true),
		Product:        "insurance",
		Action:         "catalog_quote",
		ExamplePrompts: []string{"Quote an AWS EC2 Reserved Instance shape against Archera's beta catalog"},
	}
}

func (t *archeraCatalogQuoteTool) Register(server *mcp.Server) error {
	schema, err := BuildInputSchema[archeraCatalogQuoteArgs](map[string]FieldOverride{
		"term_years":     {Enum: []any{int(TermOneYear), int(TermThreeYear)}},
		"payment_option": {Enum: []any{string(PaymentOptionAllUpfront), string(PaymentOptionPartialUpfront), string(PaymentOptionNoUpfront)}},
		"platform": {
			Enum:    []any{string(ec2types.RIProductDescriptionLinuxUnix), string(ec2types.RIProductDescriptionLinuxUnixAmazonVpc), string(ec2types.RIProductDescriptionWindows), string(ec2types.RIProductDescriptionWindowsAmazonVpc)},
			Default: string(ec2types.RIProductDescriptionLinuxUnix),
		},
		"tenancy": {Enum: []any{string(TenancyDefault), string(TenancyDedicated)}, Default: string(TenancyDefault)},
	})
	if err != nil {
		return err
	}
	one := float64(1)
	schema.Properties["count"].Minimum = &one
	d := t.Descriptor()
	mcp.AddTool(server, &mcp.Tool{
		Name: d.Name, Description: d.Description, Annotations: d.Annotations, InputSchema: schema,
	}, t.handle)
	return nil
}

func archeraCatalogQuoteResultFrom(q *insurance.CatalogRecommendationQuote, key string) (archeraCatalogQuoteResult, error) {
	msg, ok := archeraCatalogQuoteMessages[q.Status]
	if !ok || (q.Status == insurance.QuoteStatusQuote) != (q.Quote != nil) {
		return archeraCatalogQuoteResult{}, errors.New("archera catalog quote result is inconsistent")
	}
	out := archeraCatalogQuoteResult{
		Status:                string(q.Status),
		Reason:                string(q.Reason),
		PricingStatus:         string(q.PricingStatus),
		Message:               msg,
		Quote:                 q.Quote,
		NonGatingDisclosure:   common.ArcheraNonGatingDisclosure,
		SponsorshipDisclosure: common.ArcheraSponsorshipDisclosure,
		SpecDerivedNotice:     archeraCatalogSpecNotice,
	}
	b, err := json.Marshal(out)
	if err != nil {
		return archeraCatalogQuoteResult{}, fmt.Errorf("marshal archera catalog quote: %w", err)
	}
	if len(b) > archeraMaxResultBytes {
		return archeraCatalogQuoteResult{}, errors.New("archera catalog quote output exceeds 512 KiB")
	}
	if archeraJSONHasKey(b, key) {
		return archeraCatalogQuoteResult{}, errors.New("archera catalog quote output cannot be safely displayed")
	}
	return out, nil
}

func (t *archeraCatalogQuoteTool) handle(ctx context.Context, _ *mcp.CallToolRequest, args archeraCatalogQuoteArgs) (*mcp.CallToolResult, archeraCatalogQuoteResult, error) {
	if !parseBoolEnv(EnvArcheraBetaCatalog) {
		return nil, archeraCatalogQuoteResult{}, fmt.Errorf(
			"%s is disabled by default (requires #798 live verification and privacy sign-off); set %s=true in the server environment to opt in",
			archeraCatalogQuoteName, EnvArcheraBetaCatalog)
	}
	rec, err := args.toRecommendation()
	if err != nil {
		return nil, archeraCatalogQuoteResult{}, err
	}
	cfg, err := archeraOrgConfig()
	if err != nil {
		return nil, archeraCatalogQuoteResult{}, err
	}
	key := cfg.APIKey.Reveal()
	client, err := insurance.NewClient(cfg, t.httpClient)
	if err != nil {
		return nil, archeraCatalogQuoteResult{}, archeraError(err, key)
	}
	ctx, cancel := context.WithTimeout(ctx, archeraRecQuoteTimeout)
	defer cancel()
	q, err := insurance.QuoteCatalogRecommendation(ctx, client, rec)
	if err != nil {
		return nil, archeraCatalogQuoteResult{}, archeraTypedQuoteError("archera catalog quote failed", err, key)
	}
	out, err := archeraCatalogQuoteResultFrom(q, key)
	return nil, out, err
}
