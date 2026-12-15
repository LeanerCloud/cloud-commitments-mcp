package tools

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/LeanerCloud/cloud-commitments-go/pkg/common"
	"github.com/LeanerCloud/cloud-commitments-go/pkg/provider"
)

// EnvAllowCountOverrideParam enables the count_override_confirmation tool
// parameter fallback when an MCP client does not support form elicitation.
// Default off: only clients supporting form elicitation can override above
// the live recommended count unless the operator explicitly sets this to "1"
// or "true".
const EnvAllowCountOverrideParam = "CUDLY_MCP_ALLOW_COUNT_OVERRIDE_PARAM"

const (
	elicitConfirmationField = "confirmation"
	elicitRequestKey        = "confirm_over_recommended"
)

// LookupRecommendationsFunc fetches live recommendations for the target
// purchase's provider, service, region, term, and payment option.
type LookupRecommendationsFunc func(ctx context.Context) ([]common.Recommendation, *searchIncomplete, error)

func parseBoolEnv(name string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	return v == "1" || v == "true"
}

func allowCountOverrideParam() bool {
	return parseBoolEnv(EnvAllowCountOverrideParam)
}

func sessionFromCall(req *mcp.CallToolRequest) *mcp.ServerSession {
	if req == nil {
		return nil
	}
	return req.Session
}

func inputResponsesFromCall(req *mcp.CallToolRequest) mcp.InputResponseMap {
	if req == nil || req.Params == nil {
		return nil
	}
	return req.Params.InputResponses
}

func resolveServiceClient(
	createProvider func(string, *provider.Config) (provider.Provider, error),
	provName common.ProviderType,
	service common.ServiceType,
	region string,
	cfg *provider.Config,
) ResolveClientFunc {
	return func(ctx context.Context) (provider.ServiceClient, error) {
		prov, err := createProvider(string(provName), cfg)
		if err != nil {
			return nil, err
		}
		if prov == nil {
			return nil, fmt.Errorf("create %s provider: returned nil provider", provName)
		}
		return prov.GetServiceClient(ctx, service, region)
	}
}

func makeRecommendationLookup(
	createProvider func(string, *provider.Config) (provider.Provider, error),
	cfg *provider.Config,
	rec common.Recommendation,
) LookupRecommendationsFunc {
	return func(ctx context.Context) ([]common.Recommendation, *searchIncomplete, error) {
		prov, err := createProvider(string(rec.Provider), cfg)
		if err != nil {
			return nil, nil, fmt.Errorf("create %s provider: %w", rec.Provider, err)
		}
		if prov == nil {
			return nil, nil, fmt.Errorf("create %s provider: returned nil provider", rec.Provider)
		}
		recClient, err := prov.GetRecommendationsClient(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("get %s recommendations client: %w", rec.Provider, err)
		}
		if recClient == nil {
			return nil, nil, fmt.Errorf("get %s recommendations client: returned nil client", rec.Provider)
		}
		searchArgs := searchRecommendationsArgs{
			Region:        rec.Region,
			PaymentOption: string(rec.PaymentOption),
		}
		return fetchSearchCombos(ctx, recClient, rec.Provider, rec.Service, string(rec.Term), searchArgs)
	}
}

func wireCountPurchase(
	req *PurchaseRequest,
	callReq *mcp.CallToolRequest,
	confirmation string,
	resolve ResolveClientFunc,
	createProvider func(string, *provider.Config) (provider.Provider, error),
	cfg *provider.Config,
) {
	req.Session = sessionFromCall(callReq)
	req.InputResponses = inputResponsesFromCall(callReq)
	req.CountOverrideConfirmation = confirmation
	req.ResolveClient = resolve
	req.LookupRecommendations = makeRecommendationLookup(createProvider, cfg, req.Recommendation)
}

func enforceQuantityOverrideGate(ctx context.Context, req PurchaseRequest, rec common.Recommendation) (*mcp.CallToolResult, error) {
	if req.LookupRecommendations == nil {
		return nil, nil
	}
	recs, incomplete, err := req.LookupRecommendations(ctx)
	if err != nil {
		return nil, fmt.Errorf("refusing real purchase: live recommendation lookup failed: %w", err)
	}
	if incomplete != nil && slices.Contains(incomplete.FailedRegions, rec.Region) {
		return nil, fmt.Errorf("refusing real purchase: live recommendation lookup incomplete for region %s: %s",
			rec.Region, incomplete.Message)
	}
	recommended := matchRecommendedCount(rec, recs)
	if rec.Count <= recommended {
		return nil, nil
	}
	if incomplete != nil && incomplete.SkippedCount > 0 {
		return nil, fmt.Errorf("refusing real purchase: cannot verify live recommendation count for %s %s in %s: %s",
			rec.Service, rec.ResourceType, rec.Region, incomplete.Message)
	}
	if sessionSupportsFormElicitation(req.Session) {
		return handleFormElicitationOverride(req, rec, rec.Count, recommended)
	}
	return nil, checkQuantityOverrideFallback(req, rec.Count, recommended)
}

func handleFormElicitationOverride(
	req PurchaseRequest,
	rec common.Recommendation,
	requested, recommended int,
) (*mcp.CallToolResult, error) {
	if raw, ok := req.InputResponses[elicitRequestKey]; ok {
		elicitRes, isElicit := raw.(*mcp.ElicitResult)
		if !isElicit {
			return nil, fmt.Errorf("refusing real purchase: unexpected elicitation response type %T", raw)
		}
		return nil, validateElicitQuantityResult(elicitRes, requested, recommended)
	}
	return elicitQuantityPrompt(rec, requested, recommended), nil
}

func sessionSupportsFormElicitation(session *mcp.ServerSession) bool {
	if session == nil {
		return false
	}
	initParams := session.InitializeParams()
	if initParams == nil || initParams.Capabilities == nil || initParams.Capabilities.Elicitation == nil {
		return false
	}
	ec := initParams.Capabilities.Elicitation
	// Per go-sdk ElicitationCapabilities: if neither Form nor URL is set,
	// 'Form' is assumed; if URL is set without Form, only URL elicitation is supported.
	return ec.Form != nil || ec.URL == nil
}

func elicitQuantityPrompt(rec common.Recommendation, requested, recommended int) *mcp.CallToolResult {
	phrase := common.QuantityOverridePhrase(requested, recommended)
	params := &mcp.ElicitParams{
		Mode: "form",
		Message: fmt.Sprintf(
			"Requested purchase quantity (%d) exceeds the live recommended quantity (%d) for %s %s %s in %s. "+
				"Type %q to confirm buying above the recommendation.",
			requested, recommended, rec.Provider, rec.Service, rec.ResourceType, rec.Region, phrase,
		),
		RequestedSchema: &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				elicitConfirmationField: {
					Type:        "string",
					Title:       "Confirmation phrase",
					Description: fmt.Sprintf("Type the exact phrase %q to authorize buying %d instead of %d.", phrase, requested, recommended),
				},
			},
			Required: []string{elicitConfirmationField},
		},
	}
	return &mcp.CallToolResult{
		InputRequests: mcp.InputRequestMap{elicitRequestKey: params},
		RequestState:  "quantity-override",
	}
}

func validateElicitQuantityResult(res *mcp.ElicitResult, requested, recommended int) error {
	if res == nil || res.Action != "accept" {
		action := "none"
		if res != nil && res.Action != "" {
			action = res.Action
		}
		return fmt.Errorf("refusing real purchase: over-recommended quantity (%d vs %d) was not accepted by user (action=%s)",
			requested, recommended, action)
	}
	raw, ok := res.Content[elicitConfirmationField]
	answer, isStr := raw.(string)
	if !ok || !isStr {
		return fmt.Errorf("refusing real purchase: elicitation response missing string %q confirmation field",
			elicitConfirmationField)
	}
	if !common.CheckQuantityOverride(answer, requested, recommended) {
		return fmt.Errorf("refusing real purchase: elicitation confirmation did not match required phrase %q",
			common.QuantityOverridePhrase(requested, recommended))
	}
	return nil
}

func checkQuantityOverrideFallback(req PurchaseRequest, requested, recommended int) error {
	phrase := common.QuantityOverridePhrase(requested, recommended)
	if !allowCountOverrideParam() {
		return fmt.Errorf(
			"refusing real purchase: requested quantity %d exceeds the live recommended quantity %d "+
				"(required confirmation phrase %q), and this MCP client does not support form elicitation; "+
				"use the CUDly CLI (--confirm-over-recommended %q) or web UI instead "+
				"(or ask the operator to enable %s=1 for the count_override_confirmation parameter fallback)",
			requested, recommended, phrase, phrase, EnvAllowCountOverrideParam,
		)
	}
	if !common.CheckQuantityOverride(req.CountOverrideConfirmation, requested, recommended) {
		return fmt.Errorf(
			"refusing real purchase: requested quantity %d exceeds the live recommended quantity %d; "+
				"pass count_override_confirmation=%q to confirm",
			requested, recommended, phrase,
		)
	}
	return nil
}

func matchRecommendedCount(target common.Recommendation, recs []common.Recommendation) int {
	total := 0
	for i := range recs {
		if recommendationMatchesPurchase(target, recs[i]) && recs[i].Count > 0 {
			total += recs[i].Count
		}
	}
	return total
}

func recommendationMatchesPurchase(target, cand common.Recommendation) bool {
	if !strings.EqualFold(string(cand.Provider), string(target.Provider)) {
		return false
	}
	if canonicalService(target.Provider, cand.Service) != canonicalService(target.Provider, target.Service) {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(cand.Region), strings.TrimSpace(target.Region)) {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(cand.ResourceType), strings.TrimSpace(target.ResourceType)) {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(string(cand.Term)), strings.TrimSpace(string(target.Term))) {
		return false
	}
	if canonicalPaymentOption(target.Provider, cand.PaymentOption) != canonicalPaymentOption(target.Provider, target.PaymentOption) {
		return false
	}
	return detailsMatch(target, cand)
}

func canonicalService(p common.ProviderType, s common.ServiceType) common.ServiceType {
	if p != common.ProviderAWS {
		return s
	}
	switch s {
	case common.ServiceCompute:
		return common.ServiceEC2
	case common.ServiceRelationalDB:
		return common.ServiceRDS
	case common.ServiceCache:
		return common.ServiceElastiCache
	case common.ServiceSearch:
		return common.ServiceOpenSearch
	case common.ServiceDataWarehouse:
		return common.ServiceRedshift
	default:
		return s
	}
}

func canonicalPaymentOption(p common.ProviderType, pay common.PaymentOption) string {
	norm := strings.ToLower(strings.TrimSpace(string(pay)))
	if p == common.ProviderAzure {
		switch norm {
		case "upfront":
			return string(PaymentOptionAllUpfront)
		case "monthly":
			return string(PaymentOptionNoUpfront)
		}
	}
	return norm
}

func detailsMatch(target, cand common.Recommendation) bool {
	if target.Provider != common.ProviderAWS {
		return true
	}
	switch canonicalService(target.Provider, target.Service) {
	case common.ServiceEC2:
		return computeDetailsMatch(target.Details, cand.Details)
	case common.ServiceRDS:
		return databaseDetailsMatch(target.Details, cand.Details)
	case common.ServiceElastiCache:
		return cacheDetailsMatch(target.Details, cand.Details)
	default:
		return true
	}
}

func computeDetailsMatch(target, cand common.ServiceDetails) bool {
	t, tOK := asComputeDetails(target)
	c, cOK := asComputeDetails(cand)
	if !tOK || !cOK {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(t.Platform), strings.TrimSpace(c.Platform)) &&
		normalizeEC2Tenancy(t.Tenancy) == normalizeEC2Tenancy(c.Tenancy) &&
		normalizeEC2Scope(t.Scope) == normalizeEC2Scope(c.Scope)
}

func normalizeEC2Tenancy(s string) string {
	norm := strings.ToLower(strings.TrimSpace(s))
	if norm == "shared" {
		return "default"
	}
	return norm
}

func normalizeEC2Scope(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "region":
		return "region"
	case "availability-zone", "availability zone":
		return "availability-zone"
	default:
		return strings.ToLower(strings.TrimSpace(s))
	}
}

func databaseDetailsMatch(target, cand common.ServiceDetails) bool {
	t, tOK := asDatabaseDetails(target)
	c, cOK := asDatabaseDetails(cand)
	if !tOK || !cOK {
		return false
	}
	return common.NormalizeEngineName(strings.TrimSpace(t.Engine)) == common.NormalizeEngineName(strings.TrimSpace(c.Engine)) &&
		strings.EqualFold(strings.TrimSpace(t.AZConfig), strings.TrimSpace(c.AZConfig))
}

func cacheDetailsMatch(target, cand common.ServiceDetails) bool {
	t, tOK := asCacheDetails(target)
	c, cOK := asCacheDetails(cand)
	if !tOK || !cOK {
		return false
	}
	return common.NormalizeEngineName(strings.TrimSpace(t.Engine)) == common.NormalizeEngineName(strings.TrimSpace(c.Engine))
}

func asComputeDetails(d common.ServiceDetails) (common.ComputeDetails, bool) {
	switch v := d.(type) {
	case *common.ComputeDetails:
		if v == nil {
			return common.ComputeDetails{}, false
		}
		return *v, true
	case common.ComputeDetails:
		return v, true
	default:
		return common.ComputeDetails{}, false
	}
}

func asDatabaseDetails(d common.ServiceDetails) (common.DatabaseDetails, bool) {
	switch v := d.(type) {
	case *common.DatabaseDetails:
		if v == nil {
			return common.DatabaseDetails{}, false
		}
		return *v, true
	case common.DatabaseDetails:
		return v, true
	default:
		return common.DatabaseDetails{}, false
	}
}

func asCacheDetails(d common.ServiceDetails) (common.CacheDetails, bool) {
	switch v := d.(type) {
	case *common.CacheDetails:
		if v == nil {
			return common.CacheDetails{}, false
		}
		return *v, true
	case common.CacheDetails:
		return v, true
	default:
		return common.CacheDetails{}, false
	}
}
