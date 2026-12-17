package tools

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/LeanerCloud/cloud-commitments-go/pkg/common"
	"github.com/LeanerCloud/cloud-commitments-go/pkg/exchange"
	"github.com/LeanerCloud/cloud-commitments-go/pkg/ladder"
)

const (
	ladderPlanName  = "cudly_ladder_plan"
	ladderPlanTitle = "Build commitment ladder plan (read-only)"

	ladderPlanDescription = "Read-only commitment ladder plan assembler over pkg/ladder.BuildPlan, ValidateRunCaps, " +
		"and BuildPlanDTO. Accepts typed PlanInput fields (scope, RFC3339 now, optional decimal target_usd_per_hour, " +
		"baseline, allocate result, tranche result, and optional run_caps) and returns the canonical PlanSummaryDTO " +
		"with decimal strings (never fractions). Performs no I/O, makes no cloud or network calls, and executes no purchases."
)

type ladderScopeArg struct {
	Provider  string `json:"provider" jsonschema:"cloud provider: aws, azure, or gcp"`
	AccountID string `json:"account_id" jsonschema:"target cloud account or subscription identifier"`
}

type ladderBaselineArg struct {
	LowWaterUSDPerHour       *float64           `json:"low_water_usd_per_hour,omitempty" jsonschema:"low-water hourly on-demand usage floor"`
	StableUSDPerHour         *float64           `json:"stable_usd_per_hour,omitempty" jsonschema:"estimated stable hourly usage after buffer fraction"`
	StableUSDPerHourByFamily map[string]float64 `json:"stable_usd_per_hour_by_family,omitempty" jsonschema:"stable hourly usage split by EC2 instance family"`
	Basis                    string             `json:"basis,omitempty" jsonschema:"total (default) or residual"`
	LookbackDays             int                `json:"lookback_days,omitempty" jsonschema:"historical lookback window in days"`
	Percentile               float64            `json:"percentile,omitempty" jsonschema:"usage percentile used for low_water_usd_per_hour"`
}

type ladderAllocationArg struct {
	OnDemandEquivalentUSDPerHour *string  `json:"on_demand_equivalent_usd_per_hour,omitempty" jsonschema:"optional OD-equivalent USD/hr decimal string"`
	Rate                         *string  `json:"rate,omitempty" jsonschema:"optional commitment rate (0, 1] decimal string"`
	Layer                        string   `json:"layer" jsonschema:"commitment layer (ec2-instance-sp, compute-sp, convertible-ri, azure-reservation, azure-savings-plan)"`
	Family                       string   `json:"family,omitempty" jsonschema:"instance family for ec2-instance-sp"`
	GapUSDPerHour                string   `json:"gap_usd_per_hour" jsonschema:"positive commitment USD/hr gap as exact decimal or rational string"`
	Rationale                    string   `json:"rationale" jsonschema:"non-empty audit rationale"`
	DataSources                  []string `json:"data_sources,omitempty" jsonschema:"data sources backing this allocation"`
}

type ladderPlannedActionArg struct {
	AmountUSDPerHour *string  `json:"amount_usd_per_hour,omitempty" jsonschema:"hourly commitment delta for purchase actions; omit for hold/reshape"`
	Action           string   `json:"action" jsonschema:"purchase, reshape, or hold"`
	Layer            string   `json:"layer" jsonschema:"commitment layer"`
	Family           string   `json:"family,omitempty" jsonschema:"instance family for ec2-instance-sp"`
	Term             string   `json:"term,omitempty" jsonschema:"1yr or 3yr for purchase actions"`
	PaymentOption    string   `json:"payment_option,omitempty" jsonschema:"all-upfront, partial-upfront, or no-upfront for purchase actions"`
	Rationale        string   `json:"rationale" jsonschema:"non-empty audit rationale"`
	DataSources      []string `json:"data_sources,omitempty" jsonschema:"data sources backing this action"`
}

type ladderAllocateResultArg struct {
	NetExistingUSDPerHour string                   `json:"net_existing_usd_per_hour" jsonschema:"net existing OD-equivalent commitment USD/hr decimal string"`
	Allocations           []ladderAllocationArg    `json:"allocations,omitempty" jsonschema:"per-layer sizing decisions"`
	Reshapes              []ladderPlannedActionArg `json:"reshapes,omitempty" jsonschema:"proposed buffer reshape actions"`
	Holds                 []ladderPlannedActionArg `json:"holds,omitempty" jsonschema:"informational hold actions"`
}

type ladderTrancheArg struct {
	FiredAt          *string `json:"fired_at,omitempty" jsonschema:"optional RFC3339 timestamp when fired"`
	ID               string  `json:"id" jsonschema:"unique tranche identifier"`
	RunID            string  `json:"run_id" jsonschema:"ladder run identifier"`
	Status           string  `json:"status" jsonschema:"scheduled, fired, completed, canceled, or failed"`
	FireAfter        string  `json:"fire_after" jsonschema:"RFC3339 timestamp when tranche becomes eligible to fire"`
	AmountUSDPerHour string  `json:"amount_usd_per_hour" jsonschema:"commitment USD/hr as exact decimal or rational string"`
	Layer            string  `json:"layer" jsonschema:"commitment layer"`
	Family           string  `json:"family,omitempty" jsonschema:"instance family for ec2-instance-sp"`
	Term             string  `json:"term" jsonschema:"1yr or 3yr"`
	PaymentOption    string  `json:"payment_option" jsonschema:"all-upfront, partial-upfront, or no-upfront"`
	CommitmentRate   string  `json:"commitment_rate,omitempty" jsonschema:"optional commitment rate decimal or rational string"`
	StepIndex        int     `json:"step_index" jsonschema:"zero-based ramp step index"`
}

type ladderTrancheResultArg struct {
	Tranches []ladderTrancheArg       `json:"tranches,omitempty" jsonschema:"scheduled tranches for this run"`
	Holds    []ladderPlannedActionArg `json:"holds,omitempty" jsonschema:"sub-minimum step holds"`
}

type ladderRunCapsArg struct {
	MaxHourlyCommitPerRun         *float64 `json:"max_hourly_commit_per_run,omitempty" jsonschema:"optional per-run hourly commitment cap (USD/hr)"`
	BufferUtilizationThresholdPct *float64 `json:"buffer_utilization_threshold_pct,omitempty" jsonschema:"optional buffer utilization threshold in (0, 100]; defaults to 90"`
	MaxActionsPerRun              int      `json:"max_actions_per_run" jsonschema:"maximum purchase and reshape actions per run (> 0)"`
}

type ladderPlanArgs struct {
	TargetUSDPerHour *string                 `json:"target_usd_per_hour,omitempty" jsonschema:"optional OD-equivalent USD/hr target decimal string"`
	RunCaps          *ladderRunCapsArg       `json:"run_caps,omitempty" jsonschema:"optional per-run cap validation parameters for ValidateRunCaps"`
	Now              string                  `json:"now" jsonschema:"run wall-clock time as RFC3339 timestamp"`
	Scope            ladderScopeArg          `json:"scope" jsonschema:"cloud provider and account identifier"`
	Result           ladderAllocateResultArg `json:"result" jsonschema:"Allocate output"`
	Tranches         ladderTrancheResultArg  `json:"tranches" jsonschema:"BuildTranches output"`
	Baseline         ladderBaselineArg       `json:"baseline" jsonschema:"usage baseline summary"`
}

func parseOptionalRat(field string, raw *string) (*big.Rat, error) {
	if raw == nil {
		return nil, nil
	}
	r, err := exchange.ParseDecimalRat(*raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", field, err)
	}
	return r, nil
}

func parseNonnegOptionalRat(field string, raw *string) (*big.Rat, error) {
	r, err := parseOptionalRat(field, raw)
	if err != nil {
		return nil, err
	}
	if r != nil && r.Sign() < 0 {
		return nil, fmt.Errorf("%s must be nonnegative", field)
	}
	return r, nil
}

func parsePositiveRat(field, raw string) (*big.Rat, error) {
	r, err := exchange.ParseDecimalRat(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", field, err)
	}
	if r.Sign() <= 0 {
		return nil, fmt.Errorf("%s must be positive", field)
	}
	return r, nil
}

func parseOptionalRateRat(field string, raw *string) (*big.Rat, error) {
	r, err := parseOptionalRat(field, raw)
	if err != nil {
		return nil, err
	}
	if r != nil && (r.Sign() <= 0 || r.Cmp(big.NewRat(1, 1)) > 0) {
		return nil, fmt.Errorf("%s must be in (0, 1]", field)
	}
	return r, nil
}

func checkFiniteFloat(field string, v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return fmt.Errorf("%s must be finite, got %g", field, v)
	}
	return nil
}

func checkFiniteFloatPtr(field string, v *float64) error {
	if v == nil {
		return nil
	}
	return checkFiniteFloat(field, *v)
}

func (b ladderBaselineArg) validate() error {
	if b.LookbackDays < 0 {
		return fmt.Errorf("baseline.lookback_days %d must be nonnegative", b.LookbackDays)
	}
	if err := checkFiniteFloat("baseline.percentile", b.Percentile); err != nil {
		return err
	}
	if b.Percentile < 0 || b.Percentile > 100 {
		return fmt.Errorf("baseline.percentile %g must be in [0, 100]", b.Percentile)
	}
	if err := checkFiniteFloatPtr("baseline.low_water_usd_per_hour", b.LowWaterUSDPerHour); err != nil {
		return err
	}
	if err := checkFiniteFloatPtr("baseline.stable_usd_per_hour", b.StableUSDPerHour); err != nil {
		return err
	}
	for family, val := range b.StableUSDPerHourByFamily {
		if err := checkFiniteFloat("baseline.stable_usd_per_hour_by_family["+family+"]", val); err != nil {
			return err
		}
	}
	return nil
}

func (a ladderPlanArgs) toPlanInput() (*ladder.PlanInput, *ladder.LadderConfig, error) {
	now, err := time.Parse(time.RFC3339, a.Now)
	if err != nil {
		return nil, nil, fmt.Errorf("now must be RFC3339: %w", err)
	}
	target, err := parseNonnegOptionalRat("target_usd_per_hour", a.TargetUSDPerHour)
	if err != nil {
		return nil, nil, err
	}
	if bErr := a.Baseline.validate(); bErr != nil {
		return nil, nil, bErr
	}
	res, err := a.Result.toAllocateResult()
	if err != nil {
		return nil, nil, err
	}
	tr, err := a.Tranches.toTrancheResult()
	if err != nil {
		return nil, nil, err
	}
	scope := ladder.Scope{Provider: common.ProviderType(a.Scope.Provider), AccountID: a.Scope.AccountID}
	in := &ladder.PlanInput{
		Target:   target,
		Result:   res,
		Tranches: tr,
		Scope:    scope,
		Now:      now,
		Baseline: ladder.UsageBaseline{
			LowWaterUSDPerHour:       a.Baseline.LowWaterUSDPerHour,
			StableUSDPerHour:         a.Baseline.StableUSDPerHour,
			StableUSDPerHourByFamily: a.Baseline.StableUSDPerHourByFamily,
			Basis:                    ladder.BaselineBasis(a.Baseline.Basis),
			LookbackDays:             a.Baseline.LookbackDays,
			Percentile:               a.Baseline.Percentile,
		},
	}
	cfg, err := a.RunCaps.toLadderConfig(scope)
	if err != nil {
		return nil, nil, err
	}
	return in, cfg, nil
}

func (c *ladderRunCapsArg) toLadderConfig(scope ladder.Scope) (*ladder.LadderConfig, error) {
	if c == nil {
		return nil, nil
	}
	if err := checkFiniteFloatPtr("run_caps.max_hourly_commit_per_run", c.MaxHourlyCommitPerRun); err != nil {
		return nil, err
	}
	if err := checkFiniteFloatPtr("run_caps.buffer_utilization_threshold_pct", c.BufferUtilizationThresholdPct); err != nil {
		return nil, err
	}
	threshold := ladder.DefaultBufferUtilizationThresholdPct
	if c.BufferUtilizationThresholdPct != nil {
		threshold = *c.BufferUtilizationThresholdPct
	}
	return &ladder.LadderConfig{
		Scope:                         scope,
		MaxHourlyCommitPerRun:         c.MaxHourlyCommitPerRun,
		MaxActionsPerRun:              c.MaxActionsPerRun,
		BufferUtilizationThresholdPct: threshold,
	}, nil
}

func (r ladderAllocateResultArg) toAllocateResult() (*ladder.AllocateResult, error) {
	netExisting, err := exchange.ParseDecimalRat(r.NetExistingUSDPerHour)
	if err != nil {
		return nil, fmt.Errorf("result.net_existing_usd_per_hour: %w", err)
	}
	if netExisting.Sign() < 0 {
		return nil, errors.New("result.net_existing_usd_per_hour must be nonnegative")
	}
	allocs, err := toLadderAllocations(r.Allocations)
	if err != nil {
		return nil, err
	}
	reshapes, err := toLadderPlannedActions("result.reshapes", r.Reshapes)
	if err != nil {
		return nil, err
	}
	holds, err := toLadderPlannedActions("result.holds", r.Holds)
	if err != nil {
		return nil, err
	}
	return &ladder.AllocateResult{
		NetExistingUSDPerHour: netExisting,
		Allocations:           allocs,
		Reshapes:              reshapes,
		Holds:                 holds,
	}, nil
}

func toLadderAllocations(src []ladderAllocationArg) ([]ladder.Allocation, error) {
	out := make([]ladder.Allocation, 0, len(src))
	for i, a := range src {
		gap, err := parsePositiveRat(fmt.Sprintf("result.allocations[%d].gap_usd_per_hour", i), a.GapUSDPerHour)
		if err != nil {
			return nil, err
		}
		od, err := parseNonnegOptionalRat(fmt.Sprintf("result.allocations[%d].on_demand_equivalent_usd_per_hour", i), a.OnDemandEquivalentUSDPerHour)
		if err != nil {
			return nil, err
		}
		rate, err := parseOptionalRateRat(fmt.Sprintf("result.allocations[%d].rate", i), a.Rate)
		if err != nil {
			return nil, err
		}
		out = append(out, ladder.Allocation{
			Layer:                        ladder.LayerType(a.Layer),
			Family:                       a.Family,
			GapUSDPerHour:                gap,
			OnDemandEquivalentUSDPerHour: od,
			Rate:                         rate,
			Rationale:                    a.Rationale,
			DataSources:                  a.DataSources,
		})
	}
	return out, nil
}

func toLadderPlannedActions(prefix string, src []ladderPlannedActionArg) ([]ladder.PlannedAction, error) {
	out := make([]ladder.PlannedAction, 0, len(src))
	for i := range src {
		a := &src[i]
		amt, err := parseOptionalRat(fmt.Sprintf("%s[%d].amount_usd_per_hour", prefix, i), a.AmountUSDPerHour)
		if err != nil {
			return nil, err
		}
		out = append(out, ladder.PlannedAction{
			Action:           ladder.ActionType(a.Action),
			Layer:            ladder.LayerType(a.Layer),
			Family:           a.Family,
			AmountUSDPerHour: amt,
			Term:             ladder.Term(a.Term),
			PaymentOption:    ladder.PaymentOption(a.PaymentOption),
			Rationale:        a.Rationale,
			DataSources:      a.DataSources,
		})
	}
	return out, nil
}

func (tr ladderTrancheResultArg) toTrancheResult() (*ladder.TrancheResult, error) {
	tranches := make([]ladder.Tranche, 0, len(tr.Tranches))
	for i := range tr.Tranches {
		converted, err := tr.Tranches[i].toTranche(i)
		if err != nil {
			return nil, err
		}
		tranches = append(tranches, converted)
	}
	holds, err := toLadderPlannedActions("tranches.holds", tr.Holds)
	if err != nil {
		return nil, err
	}
	return &ladder.TrancheResult{Tranches: tranches, Holds: holds}, nil
}

func (item ladderTrancheArg) toTranche(idx int) (ladder.Tranche, error) {
	fireAfter, err := time.Parse(time.RFC3339, item.FireAfter)
	if err != nil {
		return ladder.Tranche{}, fmt.Errorf("tranches.tranches[%d].fire_after must be RFC3339: %w", idx, err)
	}
	var firedAt *time.Time
	if item.FiredAt != nil {
		ts, parseErr := time.Parse(time.RFC3339, *item.FiredAt)
		if parseErr != nil {
			return ladder.Tranche{}, fmt.Errorf("tranches.tranches[%d].fired_at must be RFC3339: %w", idx, parseErr)
		}
		firedAt = &ts
	}
	status, err := ladder.ParseTrancheStatus(item.Status)
	if err != nil {
		return ladder.Tranche{}, fmt.Errorf("tranches.tranches[%d].status: %w", idx, err)
	}
	return ladder.Tranche{
		ID:               item.ID,
		RunID:            item.RunID,
		StepIndex:        item.StepIndex,
		Status:           status,
		FireAfter:        fireAfter,
		FiredAt:          firedAt,
		AmountUSDPerHour: item.AmountUSDPerHour,
		Layer:            ladder.LayerType(item.Layer),
		Family:           item.Family,
		Term:             ladder.Term(item.Term),
		PaymentOption:    ladder.PaymentOption(item.PaymentOption),
		CommitmentRate:   item.CommitmentRate,
	}, nil
}

type ladderPlanTool struct{}

// NewLadderPlanTool builds the read-only cudly_ladder_plan tool.
func NewLadderPlanTool() Registration { return &ladderPlanTool{} }

func (t *ladderPlanTool) Descriptor() Descriptor {
	return Descriptor{
		Name:        ladderPlanName,
		Product:     "ladder",
		Action:      "plan",
		Description: ladderPlanDescription,
		Annotations: readOnlyAnnotations(ladderPlanTitle, false),
		ExamplePrompts: []string{
			"Assemble a validated ladder plan summary from allocation and tranche outputs",
			"Validate ladder plan run caps and render canonical PlanSummaryDTO",
		},
	}
}

func (t *ladderPlanTool) Register(server *mcp.Server) error {
	schema, err := BuildInputSchema[ladderPlanArgs](nil)
	if err != nil {
		return err
	}
	d := t.Descriptor()
	mcp.AddTool(server, &mcp.Tool{
		Name: d.Name, Description: d.Description, Annotations: d.Annotations, InputSchema: schema,
	}, t.handle)
	return nil
}

func (t *ladderPlanTool) handle(_ context.Context, _ *mcp.CallToolRequest, args ladderPlanArgs) (*mcp.CallToolResult, ladder.PlanSummaryDTO, error) {
	in, cfg, err := args.toPlanInput()
	if err != nil {
		return nil, ladder.PlanSummaryDTO{}, err
	}
	plan, err := ladder.BuildPlan(in)
	if err != nil {
		return nil, ladder.PlanSummaryDTO{}, err
	}
	if cfg != nil {
		if capErr := plan.ValidateRunCaps(cfg); capErr != nil {
			return nil, ladder.PlanSummaryDTO{}, capErr
		}
	}
	dto, err := ladder.BuildPlanDTO(plan)
	if err != nil {
		return nil, ladder.PlanSummaryDTO{}, err
	}
	if dto == nil {
		return nil, ladder.PlanSummaryDTO{}, errors.New("ladder plan summary is unavailable")
	}
	return nil, *dto, nil
}
