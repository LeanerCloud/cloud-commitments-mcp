package tools

import "github.com/LeanerCloud/cloud-commitments-go/pkg/common"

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
	if purchaseSucceeded(result) {
		resp.Archera = archeraOffer()
	}
	return resp
}
