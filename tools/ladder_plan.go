package tools

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/LeanerCloud/cloud-commitments-go/pkg/ladder"
)

const (
	ladderPlanName  = "cudly_ladder_plan"
	ladderPlanTitle = "Build commitment ladder plan (read-only)"

	ladderPlanDescription = "Read-only commitment ladder plan assembler over pkg/ladder.BuildPlan, ValidateRunCaps, " +
		"and BuildPlanDTO. Accepts typed PlanInput fields (scope, RFC3339 now, optional target_usd_per_hour, " +
		"baseline, allocate result, tranche result, and optional run_caps) and returns the canonical PlanSummaryDTO " +
		"with decimal strings (never fractions). All plan-input USD amounts (everything except run_caps), including baseline USD fields, are strings: decimals or " +
		"a/b rationals of at most 64 characters, with no 0x prefix and no underscores. run_caps values are JSON numbers. " +
		"Performs no I/O, makes no cloud or network calls, and executes no purchases."
)

type ladderRunCapsArg struct {
	MaxHourlyCommitPerRun         *float64 `json:"max_hourly_commit_per_run,omitempty" jsonschema:"optional per-run hourly commitment cap (USD/hr)"`
	BufferUtilizationThresholdPct *float64 `json:"buffer_utilization_threshold_pct,omitempty" jsonschema:"optional buffer utilization threshold in (0, 100]; defaults to 90"`
	MaxActionsPerRun              int      `json:"max_actions_per_run" jsonschema:"maximum purchase and reshape actions per run (> 0)"`
}

// The embed must stay untagged so the wire shape is flat; a json tag would nest it.
type ladderPlanArgs struct {
	RunCaps *ladderRunCapsArg `json:"run_caps,omitempty" jsonschema:"optional per-run cap validation parameters for ValidateRunCaps"`
	ladder.PlanInputDTO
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
	in, err := args.ToPlanInput()
	if err != nil {
		return nil, ladder.PlanSummaryDTO{}, err
	}
	cfg, err := args.RunCaps.toLadderConfig(in.Scope)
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
