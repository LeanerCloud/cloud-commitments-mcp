package tools

import (
	"context"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/LeanerCloud/cloud-commitments-go/pkg/ladder/laddertest"
)

func ladderPlanGoldenArgs() map[string]any {
	return map[string]any{
		"scope":               map[string]any{"provider": "aws", "account_id": "acct-test"},
		"now":                 "2026-11-12T10:00:00Z",
		"target_usd_per_hour": "100",
		"baseline": map[string]any{
			"low_water_usd_per_hour": "100",
			"lookback_days":          30,
			"percentile":             5.0,
		},
		"result": map[string]any{
			"net_existing_usd_per_hour": "60",
			"allocations": []any{
				map[string]any{
					"layer":            "compute-sp",
					"gap_usd_per_hour": "5",
					"rate":             "1",
					"rationale":        "test rationale for compute-sp",
					"data_sources":     []string{"test-source"},
				},
			},
			"reshapes": []any{
				map[string]any{
					"action":       "reshape",
					"layer":        "convertible-ri",
					"rationale":    "buffer utilization below threshold",
					"data_sources": []string{"cloudwatch"},
				},
			},
			"holds": []any{
				map[string]any{
					"action":       "hold",
					"layer":        "ec2-instance-sp",
					"family":       "m5",
					"rationale":    "no rate",
					"data_sources": []string{"pricing"},
				},
			},
		},
		"tranches": map[string]any{
			"tranches": []any{
				map[string]any{
					"id": "tr-1", "run_id": "run-abc", "step_index": 0, "status": "scheduled",
					"fire_after": "2026-11-12T10:00:00Z", "amount_usd_per_hour": "2.5",
					"layer": "compute-sp", "term": "1yr", "payment_option": "no-upfront", "commitment_rate": "1",
				},
				map[string]any{
					"id": "tr-2", "run_id": "run-abc", "step_index": 1, "status": "scheduled",
					"fire_after": "2026-12-12T10:00:00Z", "amount_usd_per_hour": "2.5",
					"layer": "compute-sp", "term": "1yr", "payment_option": "no-upfront", "commitment_rate": "1",
				},
			},
		},
	}
}

func callLadderPlan(t *testing.T, args map[string]any) (map[string]any, string) {
	t.Helper()
	res, _, err := callArcheraTool(context.Background(), t, NewLadderPlanTool(), ladderPlanName, args)
	require.NoError(t, err)
	if res.IsError {
		return nil, resultText(res)
	}
	b, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(b, &out))
	return out, ""
}

func TestLadderPlanGoldenParity(t *testing.T) {
	t.Parallel()
	out, errText := callLadderPlan(t, ladderPlanGoldenArgs())
	require.Empty(t, errText)
	got, err := json.Marshal(out)
	require.NoError(t, err)
	assert.JSONEq(t, string(laddertest.PlanSummaryDTOGolden), string(got))
}

func TestLadderPlanValidateRunCaps(t *testing.T) {
	t.Parallel()
	pass := ladderPlanGoldenArgs()
	pass["run_caps"] = map[string]any{"max_hourly_commit_per_run": 2.5, "max_actions_per_run": 2}
	_, errText := callLadderPlan(t, pass)
	assert.Empty(t, errText)

	overHourly := ladderPlanGoldenArgs()
	overHourly["run_caps"] = map[string]any{"max_hourly_commit_per_run": 2.0, "max_actions_per_run": 2}
	_, errText = callLadderPlan(t, overHourly)
	assert.Contains(t, errText, "max_hourly_commit_per_run")

	overActions := ladderPlanGoldenArgs()
	overActions["run_caps"] = map[string]any{"max_hourly_commit_per_run": 5.0, "max_actions_per_run": 1}
	_, errText = callLadderPlan(t, overActions)
	assert.Contains(t, errText, "max_actions_per_run")

	zeroActions := ladderPlanGoldenArgs()
	zeroActions["run_caps"] = map[string]any{"max_actions_per_run": 0}
	_, errText = callLadderPlan(t, zeroActions)
	assert.Contains(t, errText, "max_actions_per_run")
}

// The threshold only reaches core ValidateRunCaps (BuildPlan never reads it), so
// it is observable only through that range check: valid values pass and
// out-of-range neighbors are refused with the exact core text.
func TestLadderPlanBufferUtilizationThresholdPassThrough(t *testing.T) {
	t.Parallel()
	withThreshold := func(v float64) map[string]any {
		args := ladderPlanGoldenArgs()
		args["run_caps"] = map[string]any{"buffer_utilization_threshold_pct": v, "max_actions_per_run": 2}
		return args
	}
	for _, tc := range []struct {
		name    string
		wantErr string
		value   float64
	}{
		{"accepts 0.5", "", 0.5},
		{"accepts 50", "", 50},
		{"accepts 100", "", 100},
		{"refuses 0", "config: buffer_utilization_threshold_pct 0 must be in (0, 100]", 0},
		{"refuses -5", "config: buffer_utilization_threshold_pct -5 must be in (0, 100]", -5},
		{"refuses 100.5", "config: buffer_utilization_threshold_pct 100.5 must be in (0, 100]", 100.5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, errText := callLadderPlan(t, withThreshold(tc.value))
			assert.Equal(t, tc.wantErr, errText)
		})
	}
}

func TestLadderPlanNilTargetAndExactDecimals(t *testing.T) {
	t.Parallel()
	args := map[string]any{
		"scope":    map[string]any{"provider": "aws", "account_id": "acct-1"},
		"now":      "2026-11-12T10:00:00Z",
		"baseline": map[string]any{"basis": "residual", "lookback_days": 30, "percentile": 5.0},
		"result": map[string]any{
			"net_existing_usd_per_hour": "0",
			"allocations": []any{
				map[string]any{"layer": "compute-sp", "gap_usd_per_hour": "1/3", "rationale": "repeating"},
			},
		},
		"tranches": map[string]any{
			"tranches": []any{
				map[string]any{
					"id": "tr-1", "run_id": "run-1", "step_index": 0, "status": "scheduled",
					"fire_after": "2026-11-12T10:00:00Z", "amount_usd_per_hour": "1/3",
					"layer": "compute-sp", "term": "1yr", "payment_option": "no-upfront", "commitment_rate": "7/10",
				},
			},
		},
	}
	out, errText := callLadderPlan(t, args)
	require.Empty(t, errText)
	assert.Nil(t, out["target_usd_per_hour"])
	assert.Nil(t, out["gap_usd_per_hour"])
	assert.Equal(t, "0", out["existing_usd_per_hour"])
	raw, err := json.Marshal(out)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "1/3")
	assert.NotContains(t, string(raw), "7/10")
	assert.Contains(t, string(raw), "0.333333")
}

func TestLadderPlanRejectsInvalidInputs(t *testing.T) {
	t.Parallel()
	for name, mut := range map[string]func(map[string]any){
		"bad now": func(a map[string]any) { a["now"] = "not-a-time" },
		"bad net_existing": func(a map[string]any) {
			a["result"].(map[string]any)["net_existing_usd_per_hour"] = "abc"
		},
		"bad tranche status": func(a map[string]any) {
			a["tranches"].(map[string]any)["tranches"].([]any)[0].(map[string]any)["status"] = "unknown"
		},
		"overdue tranche": func(a map[string]any) {
			a["tranches"].(map[string]any)["tranches"].([]any)[0].(map[string]any)["fire_after"] = "2026-11-11T10:00:00Z"
		},
		"unknown provider": func(a map[string]any) {
			a["scope"].(map[string]any)["provider"] = "digitalocean"
		},
		"negative target": func(a map[string]any) {
			a["target_usd_per_hour"] = "-1"
		},
		"negative net_existing": func(a map[string]any) {
			a["result"].(map[string]any)["net_existing_usd_per_hour"] = "-0.5"
		},
		"negative gap": func(a map[string]any) {
			a["result"].(map[string]any)["allocations"].([]any)[0].(map[string]any)["gap_usd_per_hour"] = "-5"
		},
		"zero gap": func(a map[string]any) {
			a["result"].(map[string]any)["allocations"].([]any)[0].(map[string]any)["gap_usd_per_hour"] = "0"
		},
		"negative on_demand_equivalent": func(a map[string]any) {
			a["result"].(map[string]any)["allocations"].([]any)[0].(map[string]any)["on_demand_equivalent_usd_per_hour"] = "-1"
		},
		"negative rate": func(a map[string]any) {
			a["result"].(map[string]any)["allocations"].([]any)[0].(map[string]any)["rate"] = "-0.5"
		},
		"zero rate": func(a map[string]any) {
			a["result"].(map[string]any)["allocations"].([]any)[0].(map[string]any)["rate"] = "0"
		},
		"rate above one": func(a map[string]any) {
			a["result"].(map[string]any)["allocations"].([]any)[0].(map[string]any)["rate"] = "1.01"
		},
		"negative lookback_days": func(a map[string]any) {
			a["baseline"].(map[string]any)["lookback_days"] = -1
		},
		"negative percentile": func(a map[string]any) {
			a["baseline"].(map[string]any)["percentile"] = -0.1
		},
		"percentile above 100": func(a map[string]any) {
			a["baseline"].(map[string]any)["percentile"] = 100.1
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			args := ladderPlanGoldenArgs()
			mut(args)
			_, errText := callLadderPlan(t, args)
			require.NotEmpty(t, errText)
		})
	}

	for name, tc := range map[string]struct {
		mut  func(map[string]any)
		want []string
	}{
		"negative low_water": {
			func(a map[string]any) { a["baseline"].(map[string]any)["low_water_usd_per_hour"] = "-1" },
			[]string{"baseline.low_water_usd_per_hour"},
		},
		"overflow stable": {
			func(a map[string]any) { a["baseline"].(map[string]any)["stable_usd_per_hour"] = "1e500" },
			[]string{"baseline.stable_usd_per_hour", "finite"},
		},
		"negative family": {
			func(a map[string]any) {
				a["baseline"].(map[string]any)["stable_usd_per_hour_by_family"] = map[string]any{"m5": "-1"}
			},
			[]string{"stable_usd_per_hour_by_family[m5]"},
		},
		"blank family key": {
			func(a map[string]any) {
				a["baseline"].(map[string]any)["stable_usd_per_hour_by_family"] = map[string]any{" ": "1"}
			},
			[]string{"empty family key"},
		},
		"numeric baseline usd": {
			func(a map[string]any) { a["baseline"].(map[string]any)["low_water_usd_per_hour"] = 100.0 },
			[]string{"low_water_usd_per_hour"},
		},
		"null result": {
			func(a map[string]any) { a["result"] = nil },
			[]string{"result is required"},
		},
		"null tranches": {
			func(a map[string]any) { a["tranches"] = nil },
			[]string{"tranches is required"},
		},
		"missing net_existing": {
			func(a map[string]any) { delete(a["result"].(map[string]any), "net_existing_usd_per_hour") },
			[]string{"net_existing_usd_per_hour"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			args := ladderPlanGoldenArgs()
			tc.mut(args)
			_, errText := callLadderPlan(t, args)
			for _, w := range tc.want {
				assert.Contains(t, errText, w)
			}
		})
	}

	validStructArgs := func() ladderPlanArgs {
		b, err := json.Marshal(ladderPlanGoldenArgs())
		require.NoError(t, err)
		var out ladderPlanArgs
		require.NoError(t, json.Unmarshal(b, &out))
		return out
	}
	for name, mut := range map[string]func(*ladderPlanArgs){
		"NaN percentile": func(a *ladderPlanArgs) { a.Baseline.Percentile = math.NaN() },
		"Inf percentile": func(a *ladderPlanArgs) { a.Baseline.Percentile = math.Inf(1) },
		"Inf run_cap": func(a *ladderPlanArgs) {
			v := math.Inf(1)
			a.RunCaps = &ladderRunCapsArg{MaxHourlyCommitPerRun: &v, MaxActionsPerRun: 2}
		},
		"NaN buffer_threshold": func(a *ladderPlanArgs) {
			v := math.NaN()
			a.RunCaps = &ladderRunCapsArg{BufferUtilizationThresholdPct: &v, MaxActionsPerRun: 2}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			args := validStructArgs()
			mut(&args)
			_, _, err := (&ladderPlanTool{}).handle(context.Background(), nil, args)
			require.Error(t, err)
		})
	}
}

func TestLadderPlanDescriptor(t *testing.T) {
	t.Parallel()
	d := NewLadderPlanTool().Descriptor()
	assert.Equal(t, "cudly_ladder_plan", d.Name)
	assert.Equal(t, "ladder", d.Product)
	assert.Equal(t, "plan", d.Action)
	assert.False(t, d.RealPurchaseEnabled)
	require.NotNil(t, d.Annotations)
	assert.True(t, d.Annotations.ReadOnlyHint)
	require.NotNil(t, d.Annotations.DestructiveHint)
	assert.False(t, *d.Annotations.DestructiveHint)
	require.NotNil(t, d.Annotations.OpenWorldHint)
	assert.False(t, *d.Annotations.OpenWorldHint)
}

func TestLadderPlanInputSchemaShape(t *testing.T) {
	t.Parallel()
	schema, err := BuildInputSchema[ladderPlanArgs](nil)
	require.NoError(t, err)

	assert.ElementsMatch(t,
		[]string{"scope", "now", "target_usd_per_hour", "baseline", "result", "tranches", "run_caps"},
		slices.Collect(maps.Keys(schema.Properties)))
	assert.ElementsMatch(t, []string{"scope", "now", "baseline", "result", "tranches"}, schema.Required)

	lowWater := schema.Properties["baseline"].Properties["low_water_usd_per_hour"]
	require.NotNil(t, lowWater)
	assert.Contains(t, lowWater.Types, "string")
	assert.NotContains(t, lowWater.Types, "number")

	assert.ElementsMatch(t, []string{"null", "object"}, schema.Properties["result"].Types)
	assert.ElementsMatch(t, []string{"null", "object"}, schema.Properties["tranches"].Types)

	allocs := schema.Properties["result"].Properties["allocations"]
	require.NotNil(t, allocs)
	require.NotNil(t, allocs.Items)
	gap := allocs.Items.Properties["gap_usd_per_hour"]
	require.NotNil(t, gap)
	assert.NotEmpty(t, gap.Description)
}
