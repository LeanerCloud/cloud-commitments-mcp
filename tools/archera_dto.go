// This file aliases pkg/insurance's canonical ComparisonDTO and cleaning
// helpers so every consumer (platform, CLI, MCP) renders the exact same shape.

package tools

import "github.com/LeanerCloud/cloud-commitments-go/pkg/insurance"

type archeraComparisonDTO = insurance.ComparisonDTO

var (
	// ErrArcheraUnrepresentable is returned when a vendor number has no exact
	// finite decimal form.
	ErrArcheraUnrepresentable = insurance.ErrUnrepresentable

	buildArcheraComparison = insurance.BuildComparison
	archeraDecimal         = insurance.Decimal
	archeraStripUnsafe     = insurance.StripUnsafe
	archeraCleanString     = insurance.CleanString
)
