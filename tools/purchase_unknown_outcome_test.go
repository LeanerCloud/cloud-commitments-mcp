package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	sdkec2 "github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/LeanerCloud/cloud-commitments-go/pkg/common"
	"github.com/LeanerCloud/cloud-commitments-go/pkg/provider"
)

// lostResponseEC2API is a stateful EC2 API: every purchase call creates a
// reservation, but the first reply is lost on the wire. Tags exist only when
// CreateTags ran, so the lib's token lookup cannot see a lost-response buy.
type lostResponseEC2API struct {
	*pricedEC2API
	bought      []string
	ris         []ec2types.ReservedInstances
	lostReplies int
}

func (f *lostResponseEC2API) PurchaseReservedInstancesOffering(_ context.Context, in *sdkec2.PurchaseReservedInstancesOfferingInput, _ ...func(*sdkec2.Options)) (*sdkec2.PurchaseReservedInstancesOfferingOutput, error) {
	f.purchaseCalls++
	id := "ri-" + string(rune('a'+len(f.bought)))
	f.bought = append(f.bought, id)
	class := ec2types.OfferingClassType(strings.TrimPrefix(aws.ToString(in.ReservedInstancesOfferingId), "offering-"))
	f.ris = append(f.ris, ec2types.ReservedInstances{
		ReservedInstancesId: aws.String(id), InstanceType: ec2types.InstanceTypeM5Large,
		ProductDescription: ec2types.RIProductDescriptionLinuxUnix, InstanceTenancy: ec2types.TenancyDefault,
		Scope: ec2types.ScopeRegional, Duration: aws.Int64(threeYearSeconds), OfferingClass: class,
		OfferingType: f.offeringType, InstanceCount: in.InstanceCount, Start: aws.Time(time.Now()),
		State: ec2types.ReservedInstanceStateActive,
	})
	if f.lostReplies > 0 {
		f.lostReplies--
		return nil, errors.New("read: connection reset by peer")
	}
	return &sdkec2.PurchaseReservedInstancesOfferingOutput{ReservedInstancesId: aws.String(id)}, nil
}

func (f *lostResponseEC2API) DescribeReservedInstances(_ context.Context, in *sdkec2.DescribeReservedInstancesInput, _ ...func(*sdkec2.Options)) (*sdkec2.DescribeReservedInstancesOutput, error) {
	var out []ec2types.ReservedInstances
	for _, ri := range f.ris {
		tagged := true
		for _, flt := range in.Filters {
			if aws.ToString(flt.Name) != "tag:"+common.IdempotencyTagKey {
				continue
			}
			tagged = false
			for _, tg := range ri.Tags {
				tagged = tagged || (aws.ToString(tg.Key) == common.IdempotencyTagKey && aws.ToString(tg.Value) == flt.Values[0])
			}
		}
		if tagged {
			out = append(out, ri)
		}
	}
	return &sdkec2.DescribeReservedInstancesOutput{ReservedInstances: out}, nil
}

func (f *lostResponseEC2API) CreateTags(_ context.Context, in *sdkec2.CreateTagsInput, _ ...func(*sdkec2.Options)) (*sdkec2.CreateTagsOutput, error) {
	for i := range f.ris {
		for _, id := range in.Resources {
			if id == aws.ToString(f.ris[i].ReservedInstancesId) {
				f.ris[i].Tags = append(f.ris[i].Tags, in.Tags...)
			}
		}
	}
	return &sdkec2.CreateTagsOutput{}, nil
}

// A lost purchase response is an unknown outcome. The retry the model
// is invited to make must not buy a second reservation.
func TestEC2RedriveAfterLostResponseIsRefused(t *testing.T) {
	api := &lostResponseEC2API{pricedEC2API: newPricedEC2API(PaymentOptionNoUpfront, 0), lostReplies: 1}
	tool, _ := ec2ToolOverFakeAPI(api)
	args := confirmed(upfrontEC2Args(PaymentOptionNoUpfront, "lost-response-memory"), nil, "")

	_, _, err := tool.handle(context.Background(), nil, args)
	require.ErrorIs(t, err, common.ErrOutcomeUnknown)

	_, _, err = tool.handle(context.Background(), nil, args)
	require.Error(t, err, "the identical retry must be refused, not bought")
	assert.Equal(t, []string{"ri-a"}, api.bought)
	assert.Contains(t, err.Error(), "ri-a", "reconcile finds the reservation the lost reply hid")
	assert.Contains(t, err.Error(), "memory only", "no state file: the refusal says the record is not durable")
	for range 2 { // a found verdict must not unblock a later repeat
		_, _, err = tool.handle(context.Background(), nil, args)
		require.Error(t, err)
		assert.Equal(t, []string{"ri-a"}, api.bought)
	}
}

// A provider that reports the unknown outcome in the result with a nil error
// must block the repeat too.
func TestExecutePurchaseBlocksRepeatAfterInResultUnknownOutcome(t *testing.T) {
	fake := &fakeServiceClient{purchaseResult: common.PurchaseResult{
		Error: fmt.Errorf("purchase response was empty: %w", common.ErrOutcomeUnknown),
	}}
	req := PurchaseRequest{
		Region: "us-east-1", Recommendation: testRecommendation(), Confirm: true, CredentialScope: "scope",
		Nonce:         "in-result-unknown",
		ResolveClient: func(_ context.Context) (provider.ServiceClient, error) { return fake, nil },
	}
	_, err := ExecutePurchase(context.Background(), req)
	require.NoError(t, err)
	_, err = ExecutePurchase(context.Background(), req)
	require.ErrorContains(t, err, "unknown outcome")
	assert.Equal(t, 1, fake.purchaseCalls)
}

func TestNoteUnknownOutcomeReportsAFailedMark(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))
	t.Setenv(EnvBudgetState, filepath.Join(blocker, "state.json"))
	unknown := fmt.Errorf("%w: lost", common.ErrOutcomeUnknown)
	assert.Contains(t, noteUnknownOutcome("tok", unknown), "will not be blocked")
	assert.Empty(t, noteUnknownOutcome("tok", errors.New("plain")))
	assert.Empty(t, noteUnknownOutcome("tok", nil))
}

// With the reconcile lookup failing the verdict stays unknown and the block
// holds, and a state file keeps it across a process restart.
func TestEC2RedriveBlockSurvivesRestartAndUnresolvedReconcile(t *testing.T) {
	t.Setenv(EnvBudgetState, filepath.Join(t.TempDir(), "budget.json"))
	t.Setenv(EnvBudgetUSD, "100000")
	t.Setenv(EnvMaxCommitmentUSD, "1000000")
	api := &lostResponseEC2API{pricedEC2API: newPricedEC2API(PaymentOptionNoUpfront, 0), lostReplies: 1}
	// A reservation with no instance type keeps the reconcile verdict open.
	api.ris = []ec2types.ReservedInstances{{ReservedInstancesId: aws.String("ri-x")}}
	tool, _ := ec2ToolOverFakeAPI(api)
	args := confirmed(upfrontEC2Args(PaymentOptionNoUpfront, "lost-response-file"), nil, "")

	_, _, err := tool.handle(context.Background(), nil, args)
	require.ErrorIs(t, err, common.ErrOutcomeUnknown)

	for range 2 {
		_, _, err = tool.handle(context.Background(), nil, args)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "memory only")
		assert.Equal(t, []string{"ri-a"}, api.bought)
	}
}

// failingTagsEC2API buys fine but cannot write the idempotency tag, so a
// re-drive could not find the reservation by token.
type failingTagsEC2API struct{ *lostResponseEC2API }

func (f *failingTagsEC2API) CreateTags(context.Context, *sdkec2.CreateTagsInput, ...func(*sdkec2.Options)) (*sdkec2.CreateTagsOutput, error) {
	return nil, errors.New("tagging denied")
}

// A purchase that succeeded but could not be tagged is reported as bought,
// and the identical retry must not buy again.
func TestEC2RedriveAfterTagWriteFailureIsRefused(t *testing.T) {
	api := &failingTagsEC2API{&lostResponseEC2API{pricedEC2API: newPricedEC2API(PaymentOptionNoUpfront, 0)}}
	tool, _ := ec2ToolOverFakeAPI(api)
	args := confirmed(upfrontEC2Args(PaymentOptionNoUpfront, "tag-failure-memory"), nil, "")

	_, resp, err := tool.handle(context.Background(), nil, args)
	require.NoError(t, err)
	assert.True(t, resp.Success)
	assert.Equal(t, "ri-a", resp.CommitmentID)
	assert.Contains(t, resp.Warning, "must not be repeated")

	_, _, err = tool.handle(context.Background(), nil, args)
	require.Error(t, err, "the identical retry must be refused, not bought")
	assert.Equal(t, []string{"ri-a"}, api.bought)
	assert.Contains(t, err.Error(), "ri-a")
	assert.Contains(t, err.Error(), "succeeded without its dedupe tag")
	assert.NotContains(t, err.Error(), "ended with an unknown outcome and")
}

func TestNoteTagMissingReportsAFailedMark(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))
	t.Setenv(EnvBudgetState, filepath.Join(blocker, "state.json"))
	got := noteTagMissing("tok")
	assert.Contains(t, got, "must not be repeated")
	assert.Contains(t, got, "could not be recorded")
	assert.NotContains(t, got, "is now refused")
}

func TestExecutePurchaseMarksTagMissingResultNonRedrivable(t *testing.T) {
	fake := &fakeServiceClient{purchaseResult: common.PurchaseResult{Success: true, CommitmentID: "ri-z", IdempotencyTagMissing: true}}
	req := PurchaseRequest{
		Region: "us-east-1", Recommendation: testRecommendation(), Confirm: true, CredentialScope: "scope",
		Nonce:         "tag-missing-direct",
		ResolveClient: func(_ context.Context) (provider.ServiceClient, error) { return fake, nil },
	}
	out := captureStandardLogger(t, func() {
		_, err := ExecutePurchase(context.Background(), req)
		require.NoError(t, err)
	})
	assert.Contains(t, out, "without dedupe tag")
	_, err := ExecutePurchase(context.Background(), req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "WAS bought", "a client that cannot reconcile must not suggest a fresh nonce as the first step")
	assert.Equal(t, 1, fake.purchaseCalls)
}
