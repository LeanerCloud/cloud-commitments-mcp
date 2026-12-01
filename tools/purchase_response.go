package tools

import (
	"fmt"

	"github.com/LeanerCloud/cloud-commitments-go/pkg/common"
)

// purchaseResponse maps a provider result to the tool response.
func purchaseResponse(rec common.Recommendation, result common.PurchaseResult) *PurchaseResponse {
	resp := &PurchaseResponse{
		Success:           purchaseSucceeded(result),
		DryRun:            result.DryRun,
		CommitmentID:      result.CommitmentID,
		Cost:              result.Cost,
		OnDemandCost:      nonZeroCostPtr(rec.OnDemandCost),
		EstimatedSavings:  nonZeroCostPtr(rec.EstimatedSavings),
		SavingsPercentage: nonZeroCostPtr(rec.SavingsPercentage),
		EffectiveDate:     rfc3339OrNil(result.Timestamp),
		TermYears:         termYearsFromRecommendationTerm(string(rec.Term)),
	}
	if result.Error != nil {
		resp.Error = result.Error.Error()
	}
	// Offer the insurance only once there is a real commitment to insure and
	// the enrollment window has actually started. A provider that reports
	// Success=false (or carries an Error) bought nothing, so pitching a
	// 7-day window against a purchase that did not happen would be wrong on
	// the facts, not merely premature.
	if adoptedExisting(result) {
		resp.Status = purchaseStatusAdopted
		resp.ExistingCommitment = true
		resp.Note = adoptedNote(result.CommitmentID)
		return resp
	}
	if purchaseSucceeded(result) {
		resp.Status = purchaseStatusPurchased
		resp.Archera = archeraOffer()
	}
	return resp
}

// purchaseStatusAdopted is PurchaseResponse.Status when the provider found a
// commitment that already exists for this request's idempotency token (made by
// an earlier call, or by this call after a lost response).
const (
	purchaseStatusAdopted   = "adopted"
	purchaseStatusPurchased = "purchased"
)

// adoptedExisting reports a successful result that adopted an earlier
// commitment instead of making a new purchase.
func adoptedExisting(result common.PurchaseResult) bool {
	return purchaseSucceeded(result) && result.ExistingCommitment
}

func adoptedNote(commitmentID string) string {
	return fmt.Sprintf("This commitment ALREADY EXISTS (%s): it was bought by an earlier call, or by this call after a lost response. Nothing beyond this one commitment was bought by this request. "+
		"Do not request another unless you really want an additional commitment: check the existing commitments first, and only then call again with a fresh idempotency_nonce.", commitmentID)
}
