package tools

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/LeanerCloud/cloud-commitments-go/pkg/common"
	"github.com/LeanerCloud/cloud-commitments-go/providers/gcp"
)

// fakeGCPPartial satisfies gcp.PartialResult. It unwraps to a context error
// like the real aggregate does, so the test proves the partial is recognized
// before any context check.
type fakeGCPPartial struct {
	failed  []string
	skipped int
}

func (e *fakeGCPPartial) Error() string           { return "gcp recommendations: incomplete result" }
func (e *fakeGCPPartial) Partial() bool           { return true }
func (e *fakeGCPPartial) FailedRegions() []string { return e.failed }
func (e *fakeGCPPartial) SkippedCount() int       { return e.skipped }
func (e *fakeGCPPartial) SkipReasons() []string   { return nil }
func (e *fakeGCPPartial) Unwrap() []error {
	return []error{context.DeadlineExceeded, errors.New("region failed")}
}

var _ gcp.PartialResult = (*fakeGCPPartial)(nil)

func gcpSearchTool(client *fakeRecommendationsClient) *searchRecommendationsTool {
	return newTestSearchTool(&fakeProvider{name: "gcp", services: []common.ServiceType{common.ServiceCompute}, recClient: client})
}

func TestSearchRecommendationsGCPPartialKeepsRecsAndReportsFailedRegions(t *testing.T) {
	t.Parallel()
	recs := []common.Recommendation{{Provider: common.ProviderGCP, Service: common.ServiceCompute, Region: "us-central1", ResourceType: "n2-standard-4", Count: 2}}
	client := &fakeRecommendationsClient{recs: recs, err: fmt.Errorf("collect: %w", &fakeGCPPartial{failed: []string{"europe-west1", "asia-east1"}})}

	_, result, err := gcpSearchTool(client).handle(context.Background(), nil, searchRecommendationsArgs{Provider: "gcp", Service: "compute"})

	require.NoError(t, err)
	assert.Equal(t, 1, result.Count)
	assert.Equal(t, recs, result.Recommendations)
	require.NotNil(t, result.Incomplete)
	assert.Equal(t, []string{"europe-west1", "asia-east1"}, result.Incomplete.FailedRegions)
	assert.Contains(t, result.Incomplete.Message, "europe-west1, asia-east1")
}

func TestSearchRecommendationsGCPCompleteHasNoIncomplete(t *testing.T) {
	t.Parallel()
	client := &fakeRecommendationsClient{recs: []common.Recommendation{{Provider: common.ProviderGCP, ResourceType: "n2", Count: 1}}}

	_, result, err := gcpSearchTool(client).handle(context.Background(), nil, searchRecommendationsArgs{Provider: "gcp", Service: "compute"})

	require.NoError(t, err)
	assert.Nil(t, result.Incomplete)
}

func TestSearchRecommendationsGCPHardErrorsStayErrors(t *testing.T) {
	t.Parallel()
	denied := &gcp.PermissionDeniedError{ProjectID: "proj-a", Err: errors.New("403")}
	for name, cause := range map[string]error{
		"permission denied":       fmt.Errorf("failed to get regions: %w", denied),
		"plain failure":           errors.New("boom"),
		"partial without regions": &fakeGCPPartial{},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client := &fakeRecommendationsClient{recs: []common.Recommendation{{ResourceType: "x", Count: 1}}, err: cause}

			_, _, err := gcpSearchTool(client).handle(context.Background(), nil, searchRecommendationsArgs{Provider: "gcp", Service: "compute"})

			require.Error(t, err)
			assert.ErrorIs(t, err, cause)
		})
	}
}

func TestSearchRecommendationsGCPPartialReportsSkippedCount(t *testing.T) {
	t.Parallel()
	recs := []common.Recommendation{{Provider: common.ProviderGCP, Service: common.ServiceCompute, Region: "us-central1", ResourceType: "n2-standard-4", Count: 1}}
	client := &fakeRecommendationsClient{recs: recs, err: &fakeGCPPartial{failed: []string{"asia-east1"}, skipped: 1}}

	_, result, err := gcpSearchTool(client).handle(context.Background(), nil, searchRecommendationsArgs{Provider: "gcp", Service: "compute"})

	require.NoError(t, err)
	require.NotNil(t, result.Incomplete)
	assert.Equal(t, 1, result.Incomplete.SkippedCount)
	assert.Equal(t, []string{"asia-east1"}, result.Incomplete.FailedRegions)
	assert.Contains(t, result.Incomplete.Message, "1 recommendation(s) could not be converted")
}

// A partial from a non-GCP provider must not be treated as the GCP contract.
func TestSearchRecommendationsPartialGateIsGCPOnly(t *testing.T) {
	t.Parallel()
	client := &fakeRecommendationsClient{recs: []common.Recommendation{{ResourceType: "x", Count: 1}}, err: &fakeGCPPartial{failed: []string{"r"}}}
	tool := newTestSearchTool(&fakeProvider{name: "azure", services: []common.ServiceType{common.ServiceCompute}, recClient: client})

	_, _, err := tool.handle(context.Background(), nil, searchRecommendationsArgs{Provider: "azure", Service: "compute"})

	require.Error(t, err)
}
