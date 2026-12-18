# Changelog

All notable changes to the CUDly MCP server are documented in this file.
The format is based on [Keep a Changelog](https://keepachangelog.com/).

## [Unreleased]

### Added

- `cudly_ladder_plan`: read-only, closed-world commitment ladder plan assembler over `pkg/ladder.BuildPlan`, `ValidateRunCaps`, and `BuildPlanDTO`, accepting typed `PlanInput` fields and optional `run_caps` and returning canonical `PlanSummaryDTO` with decimal strings. All plan-input USD amounts (everything except `run_caps`), including baseline USD fields, are decimal or `a/b` rational strings of at most 64 characters (no `0x`, no underscores); `run_caps` values are JSON numbers.
- `cudly_archera_catalog_quote`: read-only Archera Beta v1 catalog quote tool for AWS EC2 Reserved Instance shapes over `pkg/insurance.QuoteCatalogRecommendation`. Disabled by default behind `CUDLY_MCP_ARCHERA_BETA_CATALOG=true` (requires `#798` live verification and privacy sign-off); when disabled, refuses with zero HTTP calls. Requires `ARCHERA_API_KEY` and `ARCHERA_ORG_ID` (`ARCHERA_PLAN_ID` not required) and sends no cloud account, platform, or user identifiers.

- Over-recommended purchase gate for count-based RI/CUD tools (`cudly_aws_*_ri_purchase`, `cudly_azure_compute_ri_purchase`, `cudly_gcp_computeengine_cud_purchase` `vcpu_count`): before executing a real purchase (`dry_run=false, confirm=true`), the server fetches live recommendations (failing closed on error or incomplete region/skipped results; unmatched items use `recommended=0`) and, when requested count exceeds recommended, requires typing `buy <requested> instead of <recommended>` via MCP form elicitation (SEP-2322 `InputRequests`). Clients without form elicitation refuse by default (pointing to CLI `--confirm-over-recommended` or web UI) unless the operator enables `CUDLY_MCP_ALLOW_COUNT_OVERRIDE_PARAM=1` and passes `count_override_confirmation`. Dry runs never look up recommendations or elicit. Savings Plan `hourly_commitment` and GCP CUD `memory_gb` remain deferred to a follow-up.

- A purchase response can carry a `warning`. When an EC2 purchase succeeds but
  its idempotency tag cannot be written, the response reports success with a
  warning that it must not be repeated, and an identical second call is
  refused (the same block as an unknown outcome).

- `cudly_search_recommendations` returns an `incomplete` object (`failed_regions`,
  `skipped_count`, `message`) when some GCP regions fail to collect, and keeps
  the recommendations from the regions that worked instead of failing the
  whole search. A GCP permission-denied project now fails the search with a
  typed error naming the missing role instead of returning an empty list. This
  follows the `cloud-commitments-go` bump to f4d3743da01a.

- `cudly_aws_ec2_ri_purchase`: a `partial-upfront` or `all-upfront` dry run
  looks up the offering (read-only) and returns its total upfront as
  `approved_upfront` and `approved_currency`. The confirming call must pass
  both back; it is refused without them, and the purchase is refused when the
  offering's upfront exceeds `approved_upfront` by more than 5% (go#611).
  `no-upfront` purchases are unchanged. Real upfront EC2 audit records now carry
  the approved upfront in `estimated_cost`.
- `cudly_aws_rds_ri_purchase`, `cudly_aws_opensearch_ri_purchase`,
  `cudly_aws_redshift_ri_purchase` and `cudly_aws_memorydb_ri_purchase` follow
  the same `approved_upfront`/`approved_currency` flow for `partial-upfront` and
  `all-upfront` (mcp#125); their upfront dry run looks up the offering
  (read-only, needs credentials) and no longer claims to never contact AWS. Real upfront audit records for these
  services carry the approved upfront in `estimated_cost`.
- Every real purchase passes `PurchaseOptions.RequestedAt`, the first-dispatch
  time of its idempotency key, recorded before the provider call and reused on
  retries (go#515: Redshift finds an earlier purchase by start time). With
  `CUDLY_MCP_BUDGET_STATE` set it is persisted in `<state>.attempts` (30-day
  retention; a corrupt or unwritable file refuses the purchase). Without it the
  time is per process, and Redshift purchases are refused because their dedupe
  must survive a restart.
- `cudly_aws_ec2_ri_purchase` takes an optional `offering_class` (`standard` or
  `convertible`, default `convertible`). It is echoed in the response and
  recorded in the audit log (`raw_recommendation`).
- `CUDLY_MCP_BUDGET_STATE`: optional state file that persists the cumulative
  purchase budget per UTC calendar month, survives restarts and is shared by
  processes using the same path (flock, atomic writes). A corrupt or unreadable
  file refuses real purchases. Unset keeps the in-memory budget. Reset by
  deleting the file with all servers stopped.
- The purchase audit log records `status: "refused"` (reason in `error_message`) and
  stderr logs `mcp purchase REFUSED` for every real purchase refused before the
  provider call: disabled, spend limits, missing scope, client resolution or
  pricing failure.
- `CUDLY_MCP_BUDGET_USD`: a cumulative per-process USD purchase budget. It
  is in memory (resets on restart, not shared, blind to purchases made
  elsewhere); unknown outcomes count as spent.
- `cudly_archera_recommendation_quote`: a read-only Archera quote for one AWS
  EC2 Instance Savings Plan recommendation from explicit identity inputs. A
  figure is returned only for one exact line-item match (`quote`); otherwise
  `unavailable`, `ambiguous` or `ineligible` with no figure. Exact decimal
  text, unknown as null, fixed-text errors, no purchase.
- `cudly_archera_comparison`: a read-only comparison of an Archera commitment
  plan (current offer and alternatives per line item, plus plan-wide
  hypotheticals), with exact decimal money, unknown as null, and both Archera
  disclosures. Off until the operator sets `ARCHERA_API_KEY`, `ARCHERA_ORG_ID`
  and `ARCHERA_PLAN_ID`; unconfigured calls error and send no request. It
  reads `https://api.archera.ai` only, never retries, and makes no purchase.

- `CUDLY_MCP_MAX_COMMITMENT_USD`: a per-call ceiling on the total USD one
  real purchase commits over its full term, priced from the provider's own
  offering lookup (Savings Plans: hourly commitment x 8760 x years). USD only;
  unpriceable purchases are refused.

### Security

- Bump Go to 1.26.10 to pick up the fix for GO-2026-6809 (crypto/x509), which `govulncheck` now reports against 1.26.9.
- A small `CUDLY_MCP_MAX_COUNT` no longer admits an enormous purchase (50 x
  `u-24tb1` is about $286M): the USD cap bounds the real total.

- `cudly_archera_comparison`: a transport error that echoed the API key with
  zero-width, bidi or control characters spliced into it could reassemble the
  plain key in the tool error, because the key was masked before those
  characters were stripped. Text is now stripped, then masked, then capped. A
  transport error wrapping a context error is sanitized the same way (it
  previously passed through unchanged), and error text is withheld when the
  key is still readable after ignoring combining marks, spaces, variation
  selectors, Hangul fillers and invalid bytes.

### Changed

- Bumped `cloud-commitments-go` (`pkg`, `providers/aws`, `providers/azure`, `providers/gcp`) to `c57833905ac7`.
- `cudly_archera_comparison`: aliased `pkg/insurance.ComparisonDTO`, `BuildComparisonWithPlan`, and string-cleaning helpers instead of maintaining duplicate local DTOs; now fetches `Plan` alongside `Comparison` to populate `is_calculating` and guards marshaled comparison responses against credential leaks with `archeraJSONHasKey`.

- A purchase response now has `status` (`purchased` or `adopted`). A purchase the
  provider adopted because the commitment already exists (an identical repeat
  call, or a retry after a lost response) is no longer reported as a new
  success: it carries `status: "adopted"`, `existing_commitment: true` and a
  `note` to check existing commitments before using a fresh `idempotency_nonce`;
  it has no `archera` offer, and the audit record has `status: "adopted"`
  instead of `"success"`. `success` means the commitment exists, not that this
  call spent money. `cudly_aws_savingsplans_purchase` repeats are not yet
  detected as adopted: the library does not flag token replays for Savings Plans.

- `cudly_aws_elasticache_ri_purchase`: a `partial-upfront` or `all-upfront` dry run looks up the
  offering (read-only, needs credentials) and returns its total upfront as `approved_upfront` and
  `approved_currency`. The confirming call must pass both back; it is refused without them, and the
  purchase is refused when the offering's upfront exceeds `approved_upfront` by more than 5%. Before,
  ElastiCache bought at whatever the offering cost, bounded only by `CUDLY_MCP_MAX_COMMITMENT_USD`.
  `no-upfront` purchases are unchanged.
- The search dedupe summary now says Savings Plan recommendations are not checked by this search,
  instead of claiming they have no resource type or region to match.
- Bump `cloud-commitments-go` (pkg, aws, azure, gcp) from f4d3743da01a to 1db6ae185c13. It brings: Savings
  Plan search results now carry a `resource_type` (`Compute` or `EC2Instance:<family>`) and EC2 Instance
  ones a `region`, so not_applied Savings Plan groups in the dedupe summary split per region; Azure purchases with an ambiguous failure and no
  idempotency token are reported as outcome unknown; GCP commitment listing tolerates commitments without a vCPU resource and
  pages past the old cap; GCP recommendations of an unsupported shape are skipped instead of aborting
  the region; and the ElastiCache approved-upfront check.

- `cudly_search_recommendations`: a GCP search where some recommendations could
  not be converted (and no region failed) no longer fails the search (it used
  to return an error). It now keeps the recommendations and reports
  `incomplete` with `skipped_count` and a message, without `failed_regions`.
  The result is not the full menu.

- Bumped the `cloud-commitments-go` pins to 39dc6e7. Azure Advisor
  recommendations are now priced through the Retail Prices Pricer and skipped
  when they cannot be priced; rows already covered by Consumption are dropped,
  so Azure search results can shrink. The approved-upfront guard errors the
  AWS RI purchase tools return now start with "refused before purchase: ".
- Bumped the `cloud-commitments-go` pins to 8785de4 for the EC2 approved-upfront
  guard (go#611). `provider.ProviderConfig` is now a deprecated alias of
  `provider.Config`; the call sites use `provider.Config`. Behavior pulled in:
  RDS, MemoryDB, OpenSearch and Redshift purchases gain the same guard (the
  tools now supply the approved upfront, see Added);
  Azure reservation and savings plan purchases check the billing currency
  (an empty recommendation currency means USD).
- Bumped the `cloud-commitments-go` pins to 1ce87bd. `computeengine.NewClient` no
  longer takes a context (go#575); the GCP test call sites follow. Behavior
  pulled in: Savings Plans in aws-cn are refused before any AWS call (go#566);
  Azure Savings Plans refuse a malformed idempotency token before the purchase
  PUT (e735fdb, go#495); Redshift purchases are deduped by DescribeReservedNodes
  and require `RequestedAt` (go#515, see Added); remaining AWS and MemoryDB
  pagination loops are capped (go#573); RDS reservations count against other
  sizes of the same family in dedupe (go#564).
- Bumped the `cloud-commitments-go` pins to main (9dae64b). `ARCHERA_API_KEY`
  must now be printable ASCII (0x21-0x7E): the client rejects any other byte
  and its error never echoes the key. Library decode errors now show only
  short identifier-shaped values and are capped.
- `.gitallowed` no longer allow-lists bare placeholder account IDs and UUIDs,
  which exempted any line containing them from every detector (#24). The one
  fixture the account-ID detector flags is allowed by a path- and line-anchored
  entry, and the allowlist self-test covers the bypass.
- The purchase audit log records a new status, `unknown`, for a purchase that
  failed with `common.ErrOutcomeUnknown` (a lost EC2 or Redshift response: the
  commitment may exist). The stderr line reads `OUTCOME UNKNOWN`. Consumers
  of the JSONL that switch on `status` must handle the new value.
- `cudly_search_recommendations` now checks results against commitments bought
  in the last 24 hours and returns a `dedupe` block: fully covered RDS,
  OpenSearch, Redshift and ElastiCache recommendations are suppressed and
  listed, possibly covered EC2, Azure, GCP and MemoryDB ones are flagged.
  The search now needs permission to list existing commitments and fails
  loudly, naming it, when it cannot.

### Breaking

- **`CUDLY_MCP_BUDGET_USD` is now required for every real purchase.**
  Unset, empty or invalid refuses the purchase before credentials are
  resolved. The MCPB bundle has a matching setting that must be filled in.
- **`CUDLY_MCP_MAX_COMMITMENT_USD` is now required for every real purchase.**
  Unset, empty or invalid refuses the purchase before credentials are
  resolved. The MCPB bundle has a matching setting that must be filled in before any real purchase. Executing a
  purchase now also needs credentials and network access for the provider's
  offering lookup.
- Real GCP CUD purchases are checked against the USD cap again. The
  `cloud-commitments-go` pin includes the CUD pricing fix (go#321), and the
  provider's total is the whole commitment (vCPUs and memory), so it is not
  multiplied by `vcpu_count`.

- **Real purchases now require operator spend caps.** With
  `CUDLY_MCP_ENABLE_REAL_PURCHASES=1`, every real purchase is refused unless
  the relevant cap is set to a valid value: `CUDLY_MCP_MAX_COUNT` (RIs, and
  vCPUs for GCP CUDs), `CUDLY_MCP_MAX_HOURLY_COMMITMENT` (Savings Plans) and
  `CUDLY_MCP_MAX_MEMORY_GB` (GCP CUDs). Caps are per call; the count and
  hourly caps are not USD caps (see `CUDLY_MCP_MAX_COMMITMENT_USD`). The MCPB bundle exposes them as optional settings. Previews are
  unaffected. Savings Plan previews now report `cost` (total commitment over
  the term), and Savings Plan audit lines now carry that figure as the
  estimated cost.

### Fixed

- A real purchase whose outcome is unknown (for example a lost EC2 purchase
  response) is no longer retryable with the same parameters: the identical call
  is refused before any provider call, naming the commitment when the provider
  lookup finds it. Only a fresh `idempotency_nonce` authorizes another purchase.
  The record lives in the `CUDLY_MCP_BUDGET_STATE` attempt file, or in memory
  only when that is unset (the refusal says which). Binaries from before this
  change reject an attempt file that has the new `unknown` key and refuse to
  purchase until it is removed. The tag-write-failure case is not covered yet.
- The cumulative budget (`CUDLY_MCP_BUDGET_USD`, in memory and in
  `CUDLY_MCP_BUDGET_STATE`) adds and compares whole cents instead of float64
  dollars, so a residual such as 0.1 + 0.2 = 0.30000000000000004 no longer
  refuses a purchase that exactly fits. Each purchase total rounds up to the cent
  and the budget rounds down, so spend is never undercounted. The state file
  format is unchanged; an older file's fraction of a cent reads rounded up, and a
  `null` amount is now corrupt instead of 0 (#82).
- A partial- or all-upfront dry run whose offering cannot be priced now writes an
  audit record (`status: "error"`, `dry_run: true`) instead of returning without
  one, as the README promises for previews (Refs #129).
- A real purchase the provider refuses before any purchase call (for example the
  EC2 approved-upfront price guard, which wraps
  `common.ErrRefusedBeforePurchase`) no longer stays counted in
  `CUDLY_MCP_BUDGET_USD`. Errors that may follow a real purchase, or that also
  wrap `ErrOutcomeUnknown`, stay counted.
- The search's dedupe failure suggests the missing IAM permission only when
  listing existing commitments was refused (AWS `AccessDenied`,
  `UnauthorizedOperation`; Azure or GCP 401/403). Other listing errors, such as
  a commitment with an unparseable date, show the underlying error without the
  permission hint. The search still fails on any listing error.
- The Claude Desktop settings for `budget_usd` and `max_commitment_usd` now
  use the inclusive min 0 (like the other float caps) instead of 1, so sub-dollar amounts are accepted, matching the server, which accepts any
  positive amount (mcp#82). Tests also pin that a panic or a cancelled context
  inside the provider purchase call keeps the budget reservation counted.
- `cudly_aws_ec2_ri_purchase` with `offering_class=standard` is now capped by
  `CUDLY_MCP_MAX_COMMITMENT_USD` and counted against `CUDLY_MCP_BUDGET_USD` at
  the standard offering's price (`GetOfferingDetailsForClass`, go#574), not the
  convertible one. A client that cannot price a class refuses a standard
  purchase instead of falling back to convertible pricing.
- The MCPB bundle no longer blocks sub-unit spend caps (for example 0.5 USD/h):
  the hourly-commitment and memory caps now declare `min` 0, and the server
  still rejects values `<= 0`.

- Bumped the four cloud-commitments-go modules to 8a3d92b, which brings these
  purchase safeguards: RDS purchases match the offering exactly and refuse
  Oracle and SQL Server (go#300); EC2 and Redshift purchases are sent once and
  a lost response reports "purchase outcome unknown" instead of retrying
  (go#297); EC2 rejects an empty or unknown tenancy or scope (go#210);
  OpenSearch matches reserved offerings exactly (go#191); re-driven purchases
  that adopt an existing commitment are flagged by the library (go#263, go#264;
  the MCP response shape is unchanged).
- The RDS purchase tool schema no longer advertises engines the library refuses.
- A `tools/call` with `"arguments": null` no longer crashes the server; it is
  treated as `{}` (#95).

- Align pre-commit gocyclo threshold (10) with CI pipeline
- Pin tool versions in GitHub Actions for reproducible builds
- The local git-secrets setup script aborted on its PEM pattern and, when
  patched past that, made every scan fail on an invalid regex; its keyword
  allowlist whitelisted whole lines containing common Go/Terraform tokens.
  Allowlisting now lives in `.gitallowed` as literal entries and the PEM
  detector covers PKCS#8 keys (#1972)
