package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/LeanerCloud/cloud-commitments-go/pkg/common"
	"github.com/LeanerCloud/cloud-commitments-go/pkg/provider"
	awsprovider "github.com/LeanerCloud/cloud-commitments-go/providers/aws"
)

// adoptServer is a fake OpenSearch endpoint that remembers purchased
// reservations, so a second identical purchase is adopted by the real
// provider client instead of bought again.
type adoptServer struct {
	*osWireServer
	reserved  []string
	purchases int
	mu        sync.Mutex
}

func newAdoptServer(t *testing.T) *adoptServer {
	t.Helper()
	a := &adoptServer{}
	a.osWireServer = &osWireServer{t: t}
	a.srv = httptest.NewServer(http.HandlerFunc(a.serve))
	t.Cleanup(a.srv.Close)
	return a
}

func (a *adoptServer) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	key := r.Method + " " + r.URL.Path
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case key == "GET "+osWireOfferingPath:
		writeOSWireJSON(w, osWireOfferingsBody)
	case key == "GET "+osWireReservedPath:
		items := make([]string, 0, len(a.reserved))
		for i, name := range a.reserved {
			items = append(items, fmt.Sprintf(`{"ReservationName":%q,"ReservedInstanceId":"fixture-ri-%d","State":"active"}`, name, i+1))
		}
		writeOSWireJSON(w, `{"ReservedInstances":[`+strings.Join(items, ",")+`]}`)
	case key == "POST "+osWirePurchasePath:
		var in struct{ ReservationName string }
		if err := json.Unmarshal(body, &in); err != nil {
			a.t.Errorf("purchase body: %v", err)
		}
		a.purchases++
		a.reserved = append(a.reserved, in.ReservationName)
		writeOSWireJSON(w, fmt.Sprintf(`{"ReservedInstanceId":"fixture-ri-%d","ReservationName":%q}`, len(a.reserved), in.ReservationName))
	case key == "POST "+osWireTagsPath:
		writeOSWireJSON(w, `{}`)
	case key == "POST /" && strings.Contains(string(body), "Action=GetCallerIdentity"):
		w.Header().Set("Content-Type", "text/xml")
		_, _ = io.WriteString(w, osWireSTSBody)
	default:
		a.t.Errorf("unexpected request to fake OpenSearch endpoint: %s", key)
		http.Error(w, "unexpected request", http.StatusNotImplemented)
	}
}

func (a *adoptServer) purchaseCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.purchases
}

func adoptTool(a *adoptServer) *simpleAWSRIPurchaseTool {
	tool := NewAWSOpenSearchRIPurchaseTool().(*simpleAWSRIPurchaseTool)
	var gotService common.ServiceType
	var gotRegion string
	tool.createProvider = func(_ string, cfg *provider.Config) (provider.Provider, error) {
		return &recordingProvider{
			fakeProvider: &fakeProvider{
				name: "aws",
				recClient: &fakeRecommendationsClient{recs: []common.Recommendation{{
					Provider: common.ProviderAWS, Service: common.ServiceOpenSearch, Region: "us-east-1",
					ResourceType: osWireInstanceType, Count: 3, Term: "1yr", PaymentOption: "all-upfront",
				}}},
			},
			client:     awsprovider.NewOpenSearchClient(a.awsConfig(cfg.Region)),
			gotService: &gotService,
			gotRegion:  &gotRegion,
		}, nil
	}
	return tool
}

func adoptArgs(nonce string) simpleAWSRIPurchaseArgs {
	args := validSimpleArgs()
	args.ResourceType = osWireInstanceType
	args.Count = 3
	args.DryRun = boolPtr(false)
	args.Confirm = boolPtr(true)
	args.ApprovedUpfront, args.ApprovedCurrency = floatPtr(3000.00), "USD"
	args.IdempotencyNonce = nonce
	return args
}

// A repeat of an identical purchase is adopted by the provider, not bought.
// The response, the audit line and the budget must say so: reporting it as a
// fresh success makes "buy 3 more" look done when nothing was bought.
func TestRepeatedIdenticalPurchaseIsReportedAdopted(t *testing.T) {
	auditPath := t.TempDir() + "/audit.jsonl"
	t.Setenv(EnvAuditLog, auditPath)
	resetBudget(t, "7000")
	srv := newAdoptServer(t)
	tool := adoptTool(srv)

	_, first, err := tool.handle(context.Background(), nil, adoptArgs(""))
	require.NoError(t, err)
	require.True(t, first.Success)
	assert.Equal(t, "purchased", first.Status)
	assert.False(t, first.ExistingCommitment)
	assert.NotNil(t, first.Archera, "a new purchase carries the Archera offer")
	spentAfterFirst := processBudget.committedUSD()
	require.Positive(t, spentAfterFirst)

	var second PurchaseResponse
	logged := captureStandardLogger(t, func() {
		_, second, err = tool.handle(context.Background(), nil, adoptArgs(""))
	})
	require.NoError(t, err)
	assert.Contains(t, logged, "mcp purchase ADOPTED")
	assert.NotContains(t, logged, "mcp purchase OK")
	assert.Equal(t, "adopted", second.Status)
	assert.True(t, second.ExistingCommitment)
	assert.Equal(t, first.CommitmentID, second.CommitmentID)
	assert.Contains(t, second.Note, "ALREADY EXISTS")
	assert.NotContains(t, strings.ToLower(second.Note), "no money")
	assert.NotContains(t, strings.ToLower(second.Note), "nothing new was bought")
	assert.Contains(t, second.Note, "idempotency_nonce")
	assert.Contains(t, second.Note, "check the existing commitments first")
	assert.Nil(t, second.Archera, "no new purchase, so no enrollment window to pitch")
	assert.Equal(t, 1, srv.purchaseCount(), "the repeat must not buy")
	assert.InDelta(t, spentAfterFirst, processBudget.committedUSD(), 1e-9, "an adopted purchase is not charged to the budget")

	_, third, err := tool.handle(context.Background(), nil, adoptArgs("more"))
	require.NoError(t, err)
	assert.Equal(t, "purchased", third.Status, "a fresh nonce is a new purchase")
	assert.NotEqual(t, first.CommitmentID, third.CommitmentID)
	assert.Equal(t, 2, srv.purchaseCount())

	statuses := auditStatuses(t, auditPath)
	assert.Equal(t, []string{auditStatusSuccess, auditStatusAdopted, auditStatusSuccess}, statuses)
}

func auditStatuses(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		var rec struct {
			Status string `json:"status"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &rec))
		out = append(out, rec.Status)
	}
	return out
}

func TestFailedResultHasNoStatus(t *testing.T) {
	failed := common.PurchaseResult{Success: true, ExistingCommitment: true, Error: assert.AnError}
	assert.Equal(t, auditStatusError, auditStatusFor(failed))
	assert.Empty(t, purchaseResponse(testRecommendation(), failed).Status)
}
