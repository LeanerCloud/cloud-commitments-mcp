package tools

import (
	"context"
	"encoding/json"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Matches pkg/ladder/testdata/plan_summary_dto.golden.json from TestBuildPlanDTO_Golden.
const ladderPlanGoldenJSON = `{"scope":{"provider":"aws","account_id":"acct-test"},"generated_at":"2026-11-12T10:00:00Z","target_usd_per_hour":"100","existing_usd_per_hour":"60","gap_usd_per_hour":"40","immediate_purchase_usd_per_hour":"2.5","total_planned_usd_per_hour":"5","actions":[{"amount_usd_per_hour":"2.5","action":"purchase","layer":"compute-sp","term":"1yr","payment_option":"no-upfront","rationale":"test rationale for compute-sp","data_sources":["test-source"]},{"action":"reshape","layer":"convertible-ri","rationale":"buffer utilization below threshold","data_sources":["cloudwatch"]},{"action":"hold","layer":"ec2-instance-sp","family":"m5","rationale":"no rate","data_sources":["pricing"]}],"tranches":[{"commitment_rate":"1","id":"tr-1","run_id":"run-abc","status":"scheduled","fire_after":"2026-11-12T10:00:00Z","amount_usd_per_hour":"2.5","layer":"compute-sp","term":"1yr","payment_option":"no-upfront","step_index":0},{"commitment_rate":"1","id":"tr-2","run_id":"run-abc","status":"scheduled","fire_after":"2026-12-12T10:00:00Z","amount_usd_per_hour":"2.5","layer":"compute-sp","term":"1yr","payment_option":"no-upfront","step_index":1}],"holds":[{"action":"hold","layer":"ec2-instance-sp","family":"m5","rationale":"no rate","data_sources":["pricing"]}],"layer_summaries":[{"layer":"compute-sp","immediate_purchase_usd_per_hour":"2.5","scheduled_tranches_usd_per_hour":"2.5","total_planned_usd_per_hour":"5","tranche_count":2,"hold_count":0,"reshape_recommended":false},{"layer":"convertible-ri","immediate_purchase_usd_per_hour":"0","scheduled_tranches_usd_per_hour":"0","total_planned_usd_per_hour":"0","tranche_count":0,"hold_count":0,"reshape_recommended":true},{"layer":"ec2-instance-sp","family":"m5","immediate_purchase_usd_per_hour":"0","scheduled_tranches_usd_per_hour":"0","total_planned_usd_per_hour":"0","hold_reasons":["no rate"],"tranche_count":0,"hold_count":1,"reshape_recommended":false}],"baseline":{"low_water_usd_per_hour":"100","stable_usd_per_hour":null,"basis":"total","percentile":5,"lookback_days":30},"provenance":{"baseline_basis":"total","data_sources":["test-source","cloudwatch","pricing"],"action_count":3,"purchase_count":1,"reshape_count":1,"hold_count":1,"tranche_count":2},"is_no_op":false}`

func ladderPlanGoldenArgs() map[string]any {
	return map[string]any{
		"scope":               map[string]any{"provider": "aws", "account_id": "acct-test"},
		"now":                 "2026-11-12T10:00:00Z",
		"target_usd_per_hour": "100",
		"baseline": map[string]any{
			"low_water_usd_per_hour": 100.0,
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
	assert.JSONEq(t, ladderPlanGoldenJSON, string(got))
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
		"NaN low_water":  func(a *ladderPlanArgs) { v := math.NaN(); a.Baseline.LowWaterUSDPerHour = &v },
		"Inf stable":     func(a *ladderPlanArgs) { v := math.Inf(-1); a.Baseline.StableUSDPerHour = &v },
		"NaN family":     func(a *ladderPlanArgs) { a.Baseline.StableUSDPerHourByFamily = map[string]float64{"m5": math.NaN()} },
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
