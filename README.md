# CUDly MCP Server

`cudly-mcp` exposes CUDly's reserved-capacity search and purchase tools (AWS EC2/RDS/ElastiCache/OpenSearch/Redshift/MemoryDB/Savings Plans, Azure VM Reservations, GCP Compute Engine CUDs) to any MCP client -- Claude Code, Claude Desktop, or another MCP-speaking agent -- as a local process. It is a thin wrapper around the shared Go packages in [cloud-commitments-go](https://github.com/LeanerCloud/cloud-commitments-go); it never shells out to the CLI, and it is not deployed anywhere (see [Deployment model](#deployment-model)).

Every purchase tool is dry-run by default (`dry_run=true`) and requires an explicit `confirm=true` alongside `dry_run=false` before it spends money. A real purchase additionally requires the operator to have started the server with `CUDLY_MCP_ENABLE_REAL_PURCHASES=1` -- unset by default, so a fresh install cannot spend money until the operator opts in. See [Safety model](#safety-model).

## Install

Use Go 1.26.12, as declared by this module. The shared Go modules are published and pinned in `go.mod`, so this checkout builds on its own. From this checkout:

```bash
make build
./bin/cudly-mcp
```

`make build` creates `bin/cudly-mcp` from `./cmd/cudly-mcp`.

For local development, run the module directly or install the module's binary:

```bash
go install ./cmd/cudly-mcp
```

This installs the `cudly-mcp` binary to `$(go env GOBIN)` (or `$(go env GOPATH)/bin` if `GOBIN` is unset); make sure that directory is on your `PATH` so `cudly-mcp` resolves without a full path.

Or run directly without installing a binary:

```bash
go run ./cmd/cudly-mcp
```

This checkout has its own `go.mod` and no published release artifact. The shared Go modules are resolved from the versions pinned there.

## Configure credentials

The server takes no CUDly-specific configuration of its own. Each provider tool authenticates the same way the corresponding CUDly CLI path does, and every tool call also accepts a per-call override (`aws_profile`, `azure_subscription_id`, `gcp_project_id`) so one running server instance can serve requests against different accounts/subscriptions/projects without a restart.

### AWS

One of, in the usual SDK precedence order:

- `AWS_PROFILE` (matches a profile in `~/.aws/config` / `~/.aws/credentials`)
- `AWS_ACCESS_KEY_ID` + `AWS_SECRET_ACCESS_KEY` (+ optional `AWS_SESSION_TOKEN`)
- An IAM role (EC2 instance profile, ECS task role, etc.)

Per-call override: pass `aws_profile` on any AWS tool call to use a specific named profile for that call only.

### Azure

One of:

- A service principal via `AZURE_CLIENT_ID`, `AZURE_CLIENT_SECRET`, `AZURE_TENANT_ID`
- Local `az login` state (picked up by `azidentity.NewDefaultAzureCredential`)

Set `AZURE_SUBSCRIPTION_ID` to select the subscription, or pass `azure_subscription_id` on a per-call basis to override it.

### GCP

One of:

- `GOOGLE_APPLICATION_CREDENTIALS` pointing at a service-account JSON key file
- Application Default Credentials (`gcloud auth application-default login`)

Pass `gcp_project_id` on a per-call basis to override the ambient project. For real CUD purchases you can instead set `CUDLY_GCP_PROJECT_ID` in the environment that launches the process; it is used when `gcp_project_id` is omitted.

## Launch

```bash
cudly-mcp
```

The server speaks MCP over stdio and logs diagnostics to stderr; it does not print anything to stdout other than protocol traffic, so it is safe to launch directly from an MCP client's process-spawning config (below) rather than through a wrapper script.

By default, `cudly-mcp` cannot execute real purchases: `dry_run=false, confirm=true` calls are refused until you set `CUDLY_MCP_ENABLE_REAL_PURCHASES=1` in the environment that launches the process. Add it to the `env` block in [Register with an MCP client](#register-with-an-mcp-client) once you are ready to let this server spend money. See [Safety model](#safety-model) for the full rule.

## Register with an MCP client

Add an entry to your client's MCP server config. For Claude Code, this is `~/.claude/mcp.json`. If you used `make build`, set `command` to the absolute path of `./bin/cudly-mcp`. If you used `go install`, use the absolute path it reported: `$(go env GOBIN)/cudly-mcp` if `GOBIN` is set, otherwise `$(go env GOPATH)/bin/cudly-mcp` (`$(go env GOBIN)` expands to an empty string when `GOBIN` is unset, so that path alone is not a valid binary location):

```json
{
  "mcpServers": {
    "cudly": {
      "command": "/absolute/path/to/cudly-mcp",
      "env": {
        "AWS_PROFILE": "my-aws-profile",
        "AZURE_SUBSCRIPTION_ID": "00000000-0000-0000-0000-000000000000"
      }
    }
  }
}
```

`env` is optional -- omit it entirely to rely on whatever ambient credentials are already active in the shell that launches the client, or set only the provider(s) you actually use.

## Use with OpenAI Codex CLI

Codex CLI reads MCP server definitions from `~/.codex/config.toml`, under a `[mcp_servers.<name>]` table -- same `command`/`args`/`env` shape as Claude Code's `mcpServers` JSON, different file format. A project-scoped `.codex/config.toml` works the same way, but only if you have marked that project directory as trusted in Codex CLI -- an untrusted project's `.codex/` layer is silently ignored, so if `cudly` doesn't show up, register it in `~/.codex/config.toml` instead (or trust the project).

```toml
[mcp_servers.cudly]
command = "/absolute/path/to/cudly-mcp"
args = []

[mcp_servers.cudly.env]
AWS_PROFILE = "my-aws-profile"
AZURE_SUBSCRIPTION_ID = "00000000-0000-0000-0000-000000000000"
```

`CUDLY_MCP_ENABLE_REAL_PURCHASES` is deliberately omitted from this example -- leave it unset until you have exercised the dry-run path against this client and are ready to let it spend money; see [Safety model](#safety-model).

## Worked example

A typical session searches for a recommendation, previews the purchase, then executes it:

1. **Search**: call `cudly_search_recommendations` with `provider="aws"`, `service="ec2"`, `region="us-east-1"` to see what AWS Cost Explorer currently recommends reserving.
2. **Preview**: take a result's `region`/`resource_type`/`count` and call `cudly_aws_ec2_ri_purchase` with those values and `term_years`/`payment_option` of your choice. Leave `dry_run` at its default (`true`) -- the response validates your parameters without contacting AWS or spending anything, and reports `cost`/`on_demand_cost`/`estimated_savings`/`savings_percentage` only when a real figure is actually known (omitted otherwise, never a fabricated `0`). Today only Savings Plan previews are priced (`cost` is the total commitment over the term, `hourly_commitment` x 8760 x `term_years`, computed locally); RI and CUD previews carry no price because the preview never contacts the provider, with one exception: a `partial-upfront` or `all-upfront` preview of an EC2, RDS, ElastiCache, OpenSearch, Redshift or MemoryDB RI looks up the offering in AWS (a read-only offerings lookup, so it needs credentials but not `CUDLY_MCP_ENABLE_REAL_PURCHASES` or the spend caps) and returns its total upfront for `count` instances as `approved_upfront` and `approved_currency` (always `USD`). If the lookup fails, the preview fails.
3. **Execute**: once the preview looks right, call the same tool again with `dry_run=false, confirm=true`. This is the only combination that performs a real purchase, and only when the operator has also enabled `CUDLY_MCP_ENABLE_REAL_PURCHASES=1` on the server process; any other combination either previews or returns an explicit refusal error (see [Safety model](#safety-model)). For a `partial-upfront` or `all-upfront` EC2, RDS, ElastiCache, OpenSearch, Redshift or MemoryDB RI, copy `approved_upfront` and `approved_currency` from the preview's response into this call unchanged: a confirming call without both is refused before any credential or AWS call, and the purchase is refused without buying when the offering it would buy now costs more than 5% above `approved_upfront` (the `cloud-commitments-go` price guard, go#611). `no-upfront` purchases take neither field.

Every other provider's purchase tool (`cudly_aws_savingsplans_purchase`, `cudly_aws_rds_ri_purchase`, `cudly_azure_compute_ri_purchase`, `cudly_gcp_computeengine_cud_purchase`, ...) follows the identical dry_run-then-confirm pattern. Call `cudly_list_commitment_actions` at any point for the full, always-current list of tools, which ones can spend real money today, and 2-3 example prompts per tool.

## Safety model

- `dry_run` defaults to `true` on every purchase tool. A dry-run call never contacts the cloud provider and never spends money -- it only validates your parameters. It reports pricing (`cost`/`on_demand_cost`/`estimated_savings`/`savings_percentage`) only when a real figure is genuinely known; those fields are omitted, not zeroed, when it isn't. Only Savings Plan previews are priced (total commitment over the term, computed locally); RI and CUD previews show no price. The one exception is the `partial-upfront`/`all-upfront` preview of an EC2, RDS, ElastiCache, OpenSearch, Redshift or MemoryDB RI, which makes a read-only AWS offering lookup and returns `approved_upfront`/`approved_currency` (see the [Worked example](#worked-example)); it still never spends money.
- A real `partial-upfront` or `all-upfront` EC2, RDS, ElastiCache, OpenSearch, Redshift or MemoryDB RI purchase requires `approved_upfront` and `approved_currency` copied from its preview. They are passed to the provider as the approved upfront, and the provider refuses to buy an offering whose upfront (`FixedPrice` x `count`) exceeds it by more than 5%, so a rise of more than 5% between preview and purchase is refused (compared to the cent). The figure is caller-supplied: it bounds price drift, not a deliberately inflated figure, which the USD cap and budget below still bound. `approved_upfront` must be a positive number and `approved_currency` must be `USD`; both are rejected for `no-upfront`.
- `dry_run=true` always previews, including when `confirm=true`. A real purchase requires **both** `dry_run=false` **and** `confirm=true`; `dry_run=false` with `confirm=false` is refused with a structured error, not silently downgraded to a preview.
- A real purchase **also** requires the operator to have set `CUDLY_MCP_ENABLE_REAL_PURCHASES=1` (or `true`, case-insensitive) in the environment `cudly-mcp` was launched with. This is layered underneath `confirm`: `confirm` only proves the model asked to spend money, it does not prove the operator running this server wants it able to. The gate is unset (disabled) by default -- unset, empty, `0`, `false`, or any other value all disable real purchases -- so a fresh install cannot spend money until the operator explicitly opts in. When disabled, a `dry_run=false, confirm=true` call is refused before any provider or credential is touched, naming the flag to set. Dry runs are unaffected by this flag; they never spend regardless of its value.
- **Over-recommended quantity gate:** before executing a real count-based RI or CUD purchase (`cudly_aws_*_ri_purchase`, `cudly_azure_compute_ri_purchase`, `cudly_gcp_computeengine_cud_purchase` `vcpu_count`), the server fetches live recommendations for that exact product, region, term, payment option, and service details (failing closed on lookup or incomplete-region errors). Dry runs never run this lookup and never elicit. If no matching live recommendation exists, the recommended count is `0`. When the requested count exceeds the live recommended count (tolerance 0), the server requires the human to type the exact phrase `buy <requested> instead of <recommended>`:
  - **Primary path (MCP form elicitation):** when the client advertises form elicitation capability, the server returns a SEP-2322 `InputRequests` form prompt asking the user directly for the phrase (clients on older protocol versions are handled transparently by `go-sdk`'s server middleware via `elicitation/create`). Declining, cancelling, failing, omitting a string field, or typing any mismatch refuses without spending budget or touching `PurchaseCommitment`. The parameter fallback cannot bypass elicitation when form elicitation is supported.
  - **Opt-in fallback (`CUDLY_MCP_ALLOW_COUNT_OVERRIDE_PARAM`):** when the client does not support form elicitation, over-recommended purchases are refused by default, naming the required phrase and directing the user to the CLI (`--confirm-over-recommended`) or web UI. Operators who intentionally run a non-elicitation client can set `CUDLY_MCP_ALLOW_COUNT_OVERRIDE_PARAM=1` (or `true`) and pass `count_override_confirmation` with the exact phrase.
  - **Scope note:** `cudly_aws_savingsplans_purchase` (`hourly_commitment`) and GCP CUD `memory_gb` are not gated by this check yet and remain bounded by `CUDLY_MCP_MAX_HOURLY_COMMITMENT` and `CUDLY_MCP_MAX_MEMORY_GB`.
- A real purchase also requires **operator-set spend caps**, read from the server's environment (never from tool arguments, which the model controls). Unset, empty or invalid caps refuse the purchase, naming the variable; there is no default and no "unlimited". `CUDLY_MCP_MAX_COMMITMENT_USD` (positive number, USD) is required for every real purchase and bounds the **total USD one call commits over the full term**: it is read from the provider's own offering lookup just before buying (Savings Plans: hourly commitment x 8760 x years, computed locally), so executing needs credentials and network access for that lookup. Only USD is supported; a purchase whose price is missing, zero, non-USD or errors is refused rather than assumed cheap. A GCP CUD is priced as the whole commitment from its vCPUs and memory (SKU prices from the Cloud Billing catalog), not multiplied by `vcpu_count`. The Azure figure is the Retail Prices list price, not a negotiated rate. The lookup and the purchase are separate calls, so the price can change between them. `CUDLY_MCP_MAX_COUNT` (positive integer) bounds `count` for every RI purchase and `vcpu_count` for GCP CUDs. `CUDLY_MCP_MAX_HOURLY_COMMITMENT` (positive number, USD/hour) bounds Savings Plan `hourly_commitment`. `CUDLY_MCP_MAX_MEMORY_GB` (positive number) bounds `memory_gb` for GCP CUDs. Previews need no caps. `CUDLY_MCP_BUDGET_USD` (positive number, USD) is also required and is a **cumulative** budget: the USD totals of all real purchases in this server process may not exceed it, so a fresh `idempotency_nonce`, region or profile cannot repeat a purchase past it. **Limits you must understand:** the other caps apply **per call**. By default the budget is held in memory, so it resets when the server restarts and is not shared across processes or MCP clients; set `CUDLY_MCP_BUDGET_STATE` to persist it (see [Persisted budget](#persisted-budget)). Either way it cannot see purchases made in the cloud console, CLI or web. A purchase whose outcome is unknown, or that fails after the provider was called, counts as spent. Two cases are released: a clean no-op, and a purchase the provider refused before any purchase call (for example the approved-upfront price guard), which it marks with `common.ErrRefusedBeforePurchase`. An existing commitment the library adopts on an idempotent retry is released, but the retry still needs headroom for its own total at the time of the call. Choose the USD cap as the most one call may ever spend. The budget counts whole cents: each purchase total rounds up to the cent and the budget rounds down, so rounding never admits more than the budget.
- A real purchase requires the **target account to be named**: `aws_profile` (AWS), `azure_subscription_id` (Azure) or `gcp_project_id` (GCP), either as the tool argument or via the matching environment variable (`AWS_PROFILE`, `AZURE_SUBSCRIPTION_ID`, `CUDLY_GCP_PROJECT_ID`). **For GCP the fallback is `CUDLY_GCP_PROJECT_ID`**, which the tool passes to the provider as the explicit project. It is deliberately not `GOOGLE_CLOUD_PROJECT`: a hosting runtime may set that to the project it runs in, not the one you mean to buy for. With neither set, the real purchase is refused before any credential is touched, naming the argument to pass. Without this, the provider would otherwise fall back to the *first active project* in your `ListProjects` response, which is not a defensible default for spending money. **Dry runs do not require it** -- you can price a purchase without naming an account. This is not bookkeeping: the account is folded into the idempotency token, so leaving it to ambient credentials on one call and naming it explicitly on the next derives two *different* tokens for the *same* account. Every provider's dedupe is token-keyed, so the second call's lookup would miss and buy a second commitment. Refusing an undeterminable account makes that aliasing unreachable. Naming an account explicitly and inheriting the same value from the environment always agree, so they still dedupe normally.
- Every money-affecting parameter (region, resource type, count, term, payment option, and any provider-specific dimension such as RDS's `az_config`) is validated against an explicit enum or non-empty check before anything is built or sent. There is no silent default for a value that materially changes what gets purchased.
- Every real purchase is tagged with a source identifying it came from this MCP server (never a user-suppliable string) and a deterministic idempotency token derived from the request's own parameters. By default, retrying an identical tool call -- however long after the original, and regardless of any clock boundary -- always derives the same token, so the provider dedupes the retry instead of buying twice; this is a fail-safe default, since the worst case of a false dedupe is a skipped intentional repeat, never a double purchase. To deliberately make a second, otherwise-identical purchase (e.g. "buy 3 RIs now" and "buy 3 more next week"), pass a fresh `idempotency_nonce` value on the second call; passing the same nonce on a retry of that same call still dedupes correctly.
- Provider/SDK failures surface their full error text back to the caller; nothing is swallowed.
- A **completed** real purchase carries an `archera` block in the response: an optional underutilization-insurance offer (Archera covers the gap if committed capacity goes unused), the signup link, the enrollment window in days, and both partnership disclosures. It is attached only when the purchase actually succeeded, never to a dry run or a failed purchase, because neither started an enrollment window. Archera sponsors CUDly's development from a fraction of their insurance premiums, and CUDly works fully without it; both facts travel with the link in every response so a client rendering this payload cannot present the offer as a neutral recommendation.
- Every real purchase writes an `mcp purchase ATTEMPT` line and a matching `mcp purchase OK` / `mcp purchase FAILED` line to **stderr**, recording provider, target account, region, resource, count, term, payment option, the resulting commitment ID, and a masked idempotency token. Dry runs emit no purchase diagnostic to stderr because they spend nothing, but when auditing is enabled and the append succeeds, they are persisted in the JSONL audit log as `status: "skipped"`. Capture your MCP client's stderr if you want the diagnostic trail retained. Nothing is written to stdout, which the MCP stdio transport owns for JSON-RPC framing.

- `cudly_archera_comparison` is read-only and has no purchase path: it issues GET requests to `https://api.archera.ai` and nothing else. It is off by default. It needs `ARCHERA_API_KEY`, `ARCHERA_ORG_ID` and `ARCHERA_PLAN_ID` (UUIDs) in the server's environment, read on every call and never accepted as tool arguments; with any of them unset or blank the call returns an error naming the missing variables and sends no request. It fetches both the comparison and the plan metadata (populating `is_calculating`). The key goes only into the `x-api-key` header, is never logged or returned, and vendor error text is not echoed. It is not gated by `CUDLY_MCP_ENABLE_REAL_PURCHASES` or the spend caps, writes no audit record, and never retries: on HTTP 429 the error reports the vendor's `Retry-After` (capped at 24 hours). Money is exact decimal text, `null` means unknown (never zero), the API states no currency, and the response carries both Archera disclosures. A comparison is a hypothetical rollup, not a bindable quote.

- `cudly_archera_catalog_quote` is a read-only Archera Beta v1 catalog quote tool for AWS EC2 Reserved Instance shapes (`region`, `instance_type`, `count`, `term_years`, `payment_option`, `platform`, `tenancy`). It is **disabled by default**: calls refuse with zero HTTP requests until the operator sets `CUDLY_MCP_ARCHERA_BETA_CATALOG=true` (signaling acceptance of the spec-derived Beta v1 contract pending `#798` live verification and privacy sign-off) alongside `ARCHERA_API_KEY` and `ARCHERA_ORG_ID` (`ARCHERA_PLAN_ID` is not required). It sends no cloud account, platform, or user identifiers, reads `https://api.archera.ai` only, and is not a bindable quote.

- `cudly_ladder_plan` is a read-only, closed-world plan assembler over `pkg/ladder.BuildPlan`, `ValidateRunCaps`, and `BuildPlanDTO`. It accepts typed `PlanInput` fields (`scope`, RFC3339 `now`, optional `target_usd_per_hour`, `baseline`, `result`, `tranches`, and optional `run_caps`). All plan-input USD amounts (everything except `run_caps`), including the baseline USD fields, are strings: decimals or rationals such as `a/b`, at most 64 characters, with no `0x` prefix and no underscores. `run_caps` values are JSON numbers. It returns the canonical `PlanSummaryDTO` with decimal strings (never fractions). It performs no I/O, makes no network or cloud calls, and executes no purchases.

`cudly_archera_line_items` explicitly discovers UUIDs to pass unchanged to a later
`cudly_archera_comparison` call. It uses the same operator environment and fixed
HTTPS origin, reads configuration per call, performs GETs only, and never writes
a purchase audit record. Starting the server and listing its tools do not fetch
Archera data. Listing never calls comparison or purchases automatically.

`cudly_archera_recommendation_quote` quotes one stored AWS EC2 Instance Savings
Plan recommendation from explicit identity inputs (source account, offering ID,
plan type, region, instance family, term, payment, hourly commitment as a
decimal string, recommendation UUID). Payment uses Archera spellings (`no_upfront`,
`partial_upfront`, `all_upfront`) and term is `1yr` or `3yr`, unlike the search and
purchase tools. It returns `quote` with exact decimal
figures only when exactly one Archera line item matches every field exactly,
and otherwise `unavailable`, `ambiguous` or `ineligible` with no figure. It uses
the same operator environment, fixed origin and error handling as the other
Archera tools, makes GET requests only and is not a bindable quote.

The only arguments are `offset` (integer, default 0, nonnegative) and `limit`
(integer, default 100, range 1..200; explicit zero is invalid). Every invocation
fetches every vendor page before sorting UUIDs case-insensitively (raw ID breaks ties) and returning
the local window. Even `limit: 1` fetches the complete plan. Offset equal to the
total returns an empty array; offset beyond it fails. `next_offset` is null at
the end. Following it repeats the full read, with no atomic snapshot guarantee.

The response includes total, offset, limit, next_offset, line_items, a scope note
and both partnership disclosures. Each row exposes line_item_id, offer_id,
is_selected, selected_quantity, selected_commitment, contract_term,
payment_option, provider, commitment_type (the contract specification's value),
region, instance_family, native_plan_type and native_duration_seconds. Quantities
and finite decimals are exact strings, including explicit zero. Missing offer
dimensions are null. No currency, inferred matching, recommendation association
or cross-account association is supplied. Account, organization, plan and raw
vendor/catalog identifiers are omitted. Vendor text is cleaned, bounded and key
masked; IDs are preserved or the whole result is rejected if unsafe to display.

The complete fetch has one 30-second deadline and the shared 8 MiB response
budget. Invalid pagination, duplicate UUIDs, malformed pages, cancellation or a
late-page failure return an error with no partial rows. Redirects and automatic
retries are disabled; rate-limit errors report bounded Retry-After. Serialized
output is capped at 512 KiB; choose a smaller local limit if that cap is reached.

### What this server does NOT give you

Understand these before enabling real purchases, especially in a shared or production account:

- **No scheduled/4-eyes approval workflow.** The web UI routes a purchase through `purchase_executions` with a scheduled date and, under 4-eyes mode, a second approver who cannot be the creator. This server has no such workflow: once `CUDLY_MCP_ENABLE_REAL_PURCHASES=1` is set, `dry_run=false` plus `confirm=true` in a single tool call executes immediately. `confirm` is still a guardrail against an accidental call rather than an authorization control -- it is supplied by the model driving the client, not the operator -- but `CUDLY_MCP_ENABLE_REAL_PURCHASES` is the operator-side authorization control layered underneath it: it must be explicitly enabled before *any* tool call, confirmed or not, can spend money on this server.
- **The persisted audit record is a local JSONL file, not CUDly's purchase history.** When auditing is enabled and a write succeeds, each purchase attempt -- including previews -- is appended as one `common.AuditRecord` JSON line to the path from [Audit log](#audit-log) below. An MCP purchase still does not appear in the CLI/web paths' `purchase_history`, so reconcile against the provider's console/billing data or this file rather than against CUDly's own database.
- **Credentials are whatever launched the process.** `aws_profile` / `azure_subscription_id` / `gcp_project_id` are per-call arguments chosen by the model, so any account reachable from the ambient credentials is reachable from any tool call. Scope the credentials you launch `cudly-mcp` with to what you are willing to let it spend, rather than relying on the tool arguments to constrain it.

### Persisted budget

Set `CUDLY_MCP_BUDGET_STATE` to a file path to keep the cumulative budget across restarts and share it between server processes. Unset or blank keeps the in-memory, per-process budget described above.

- **Window:** one calendar month in UTC. The first purchase check in a new month starts `spent_usd` again from 0; there is no other automatic reset. Reservations still unsettled carry into the new month and keep counting until settled or reset. A file dated after the current UTC month (clock skew) refuses purchases and is not rewritten.
- **File:** JSON, written atomically (temp file, fsync, rename) under an exclusive lock on `<path>.lock`, so concurrent servers cannot overspend together. The parent directory is created `0700` and the files `0600`, as for the audit log. Locking needs Linux or macOS; elsewhere a configured file refuses purchases.
- **Format:** `{"month": "2026-10", "reservations": [{"id": "...", "usd": 40}], "spent_usd": 60, "version": 1}`. A reservation is written before the purchase call and settled after. One still present (a crash or timeout mid-purchase) counts as spent. Amounts are written as exact cents; a fraction of a cent (from a file written by an older release) reads rounded up, and `null`, a quoted or a negative amount makes the file corrupt.
- **Fail closed:** a missing file is a fresh budget. A file that is corrupt, has an unknown version, or cannot be read or locked within 10 seconds refuses every real purchase, with the refusal recorded in the audit log. It is never overwritten.
- **Stale temp files:** a crash between creating the temp file and the rename can leave a `<name>.tmp-*` file next to the state file. It is safe to delete.
- **Reset:** stop every server that uses the file, then delete the file (or edit `spent_usd` and `reservations`) and restart. Do this after confirming whether an unsettled reservation actually bought anything.

## Audit log

Auditing is **on by default**. When auditing is enabled and a write succeeds, each purchase attempt -- previews and refusals included -- appends one `common.AuditRecord` JSON line to a local file, independent of the stderr trail in [Safety model](#safety-model) above.

- **Default path**: `$XDG_STATE_HOME/cudly/mcp-audit.jsonl`, falling back to `~/.local/state/cudly/mcp-audit.jsonl` when `XDG_STATE_HOME` is unset, empty, or relative.
- **`CUDLY_MCP_AUDIT_LOG`** overrides the path. Setting it to an **empty or whitespace-only string disables the log entirely** -- that is the explicit opt-out; leaving the variable unset is not the same thing and still uses the default path.
- A preview (`dry_run=true`) is recorded with `status: "skipped"`, `dry_run: true` -- it spent nothing, but it was still a decision worth reconstructing later.
- A partial- or all-upfront preview whose offering cannot be priced (the lookup fails, or it reports no usable USD upfront) is recorded `"error"`, `dry_run: true`, with the reason (including any provider error text) in `error_message`, as for other provider errors; it writes no `REFUSED` line, and the tool call still returns the error.
- When a credential scope is supplied, `credential_scope` records that routing identifier: an AWS profile, Azure subscription, or GCP project. It identifies how CUDly selected the target; it is not a verified provider account ID. Previews may omit it because they do not require a target.
- A real purchase that a gate refuses before any provider purchase call is recorded `"refused"`, with the refusal text in `error_message` and the requested provider, service, region, resource, count, term and `credential_scope` on the record. This covers real purchases disabled, the count, hourly, memory, USD and cumulative budget limits, over-recommended live-lookup failures and declined/mismatched/unsupported override confirmations, a missing credential scope, a failed credential/client resolution, a missing `ResolveClient` (internal error) and an unpriceable offering. Each refusal writes exactly one record and one `mcp purchase REFUSED` line on stderr. Argument-validation errors (including an upfront EC2, RDS, ElastiCache, OpenSearch, Redshift or MemoryDB RI purchase missing `approved_upfront`/`approved_currency`) and an unconfirmed `dry_run=false` call are not refusals and write nothing. A purchase the provider refuses for exceeding `approved_upfront` is recorded as a provider error (`status: "error"`), but the library marks it as refused before any purchase call, so the reserved amount is released from `CUDLY_MCP_BUDGET_USD`.
- A real purchase is recorded `"success"` only when the provider reports `Success: true` with no embedded error. A failed provider call, `Success: false`, or a result containing an error is recorded as `"error"`, except a failure that wraps the library's outcome-unknown error (an EC2 or Redshift purchase whose response was lost), which is recorded as `"unknown"`: the request may have reached the cloud and the commitment may exist, so reconcile with `DescribeReservedInstances` / `DescribeReservedNodes` before retrying. The stderr line for it reads `mcp purchase OUTCOME UNKNOWN` instead of `FAILED`.
- A real purchase response carries `status`: `"purchased"` (this call created the commitment) or `"adopted"`. `success: true` means the requested commitment exists, not that this call spent money, so read `status`. A call is `adopted` when the provider returns a commitment that already exists for the same idempotency token: bought by an earlier call (an identical repeat, even months later), or by this call after a lost response. The response then has `existing_commitment: true`, the existing `commitment_id` and a `note` saying nothing beyond that one commitment was bought and to check existing commitments before calling again with a fresh `idempotency_nonce`. It carries no `archera` offer, is audited `status: "adopted"` (not `"success"`), logs `mcp purchase ADOPTED` on stderr instead of `mcp purchase OK`, and its reservation is released from `CUDLY_MCP_BUDGET_USD`. **Gap:** `cudly_aws_savingsplans_purchase` repeats are not yet detected as adopted: the library returns the original plan for a repeated client token without flagging it, so an identical Savings Plan repeat is still reported `purchased`.
- After an `unknown` outcome, or after a purchase that succeeded but whose dedupe tag could not be written (the response is a success with a `warning` saying so, and stderr logs `mcp purchase OK without dedupe tag`), an identical purchase call (same token) is refused before any provider call, naming the commitment when the EC2 or Redshift lookup finds it; only a fresh `idempotency_nonce` authorizes another purchase. The record is kept in the `CUDLY_MCP_BUDGET_STATE` attempt file, or in memory only (lost on restart) when it is unset. An older binary reads a state file containing the new `unknown` key as corrupt and fails closed.
- Every purchase in one server process shares a single `run_id`, so a log spanning many purchases can be grouped by session.
- **A write failure never changes the purchase result.** It logs a warning to stderr naming the path and error; the tool response returned to the caller is unaffected.
- The path is probed for read, append, and directory durability at server startup. MCP creates missing parent directories as owner-only `0700` subject to umask, then opens and syncs every directory edge from the filesystem root. Each ancestor therefore needs search and read permission, every creation parent also needs write permission, and the filesystem must support directory `fsync`. A path that fails these checks stops server construction instead of silently dropping every record for the session.

## Caveats and known gaps

These are pre-existing behaviours in the underlying purchase clients, not something introduced by or specific to the MCP server -- flagged here so you know what to expect:

- **Azure VM Reservations have no partial-upfront billing plan.** Azure honors exactly two billing plans, all-upfront and no-upfront (billed monthly, same total price -- Azure charges no premium for spreading payments), and `cudly_azure_compute_ri_purchase` defaults `payment_option` to no-upfront when omitted. `payment_option=partial-upfront` has no Azure equivalent and is rejected with an explicit error rather than silently purchased under all-upfront or no-upfront instead.
- **An Azure purchase with no `payment_option` now fails loud instead of silently billing all-upfront.** `reservations.BillingPlanForPaymentOption` used to fall through an empty payment option to Azure's own implicit default, which is Upfront -- charging the entire commitment immediately even though nobody asked for that schedule. It now returns an explicit error naming the missing value. This is reachable outside the MCP server: the platform migration `000032` added `recommendations.payment_option` as `TEXT NOT NULL` defaulting to the empty string, and the platform's `internal/purchase/execution.go` passes `rec.Payment` through without a non-empty check, so **scheduled purchases created from rows predating that migration will now fail rather than silently charge upfront.** That is the intended trade (an unrequested full-upfront charge is worse than a refusal), but it is a live behaviour change: if a scheduled Azure execution starts failing with "no payment option was supplied", set the row's `payment_option` explicitly and re-run. The MCP tool itself is unaffected -- `cudly_azure_compute_ri_purchase` defaults `payment_option` to no-upfront before the client is reached.
- **GCP Compute Engine CUDs commit resources, not instances.** `cudly_gcp_computeengine_cud_purchase` takes `vcpu_count` and `memory_gb` directly (a CUD is a vCPU+memory commitment), not an instance count -- there is no implicit vCPU-per-instance conversion.
- **AWS Savings Plans searches require term/payment/lookback; `cudly_search_recommendations` defaults them.** Unlike EC2/RDS reservation searches, `GetSavingsPlansPurchaseRecommendation` rejects the call unless all three are set. When `service` targets a Savings Plans search on AWS, the tool fills in unset fields with `term_years=1` (1yr), `payment_option=no-upfront`, `lookback_period=30d` -- an explicitly supplied value is never overridden. A Savings Plans search therefore resolves to exactly one (term, payment, lookback) triple and issues exactly one Cost Explorer call.
- **Reservation searches fan out over every term and payment option when you omit them.** `GetReservationPurchaseRecommendation` accepts exactly one `TermInYears` and one `PaymentOption` per request and returns recommendations only for that cell -- there is no "give me every variant" mode. So when `term_years` and/or `payment_option` are omitted on an EC2/RDS/ElastiCache/etc search, the tool expands the omitted dimension to its full menu and issues one call per combination (6 when both are omitted, 2 or 3 when one is), returning the concatenated results. Each returned recommendation carries the `term`/`payment_option` of the request that produced it, so its money figures are attributable to a specific offer. If any one combination fails, the whole search fails rather than returning a partial menu -- five of six offers is indistinguishable from "these are all your options". Note that `lookback_period` is NOT fanned out: omitting it leaves Cost Explorer's own server-side default (7 days) in place, since the lookback window is the usage evidence behind an offer rather than another offer to choose from. The fan-out multiplies the API bill along with the coverage: `cudly_search_recommendations` buys no commitment, but Cost Explorer bills per request, so an omitted-term/omitted-payment search costs six requests rather than one (more with pagination). The tool description states this too, so a model does not treat searching as free and re-run it in a loop.
- **`cudly_search_recommendations` checks results against recent commitments, with limits.** After fetching recommendations, the tool lists the commitments already bought (active, payment-pending or queued, started within the last 24 hours) for each service and region, using the credentials of the search. A recommendation fully covered by them is removed from `recommendations` and listed in `dedupe.suppressed` (service, region, resource type, account, term, payment option, count, reason). Suppression applies only to RDS, OpenSearch, Redshift and ElastiCache (when the commitment's engine is known) and only for recommendations in the credentials' own AWS account. For EC2, Azure, GCP and MemoryDB the matching key is too coarse to hide anything, so a possibly covered recommendation stays and appears in `dedupe.flagged` as `possibly_covered`; a partly covered one is returned unchanged (same count, cost and savings) with `covered_count`. Savings Plans are not checked. The six term/payment variants of one demand are all treated alike. Limits: purchases in other accounts, and anything older than 24 hours, are not seen; RDS size flexibility is not detected, so a covered recommendation can still be shown; the key ignores term and payment option. If listing commitments fails (for example for lack of `rds:DescribeReservedDBInstances`), the whole search fails and names the permission, rather than returning unchecked results. The key gaps are tracked in <https://github.com/LeanerCloud/cloud-commitments-go/issues/323>.
- **A GCP search can return an `incomplete` object.** When some GCP regions fail to collect, or some recommendations cannot be converted, `cudly_search_recommendations` keeps the recommendations that worked and adds `incomplete` (`failed_regions`, absent when only recommendations were skipped; `skipped_count` for recommendations dropped as unconvertible, count only; and a `message`). The result is not the full menu, and `count: 0` with `incomplete` present does not mean there is nothing to buy. A permission failure (missing `roles/compute.viewer`) or any other hard error still fails the search.
- **`region` on `cudly_search_recommendations` is a client-side post-filter for AWS reservation/Savings Plans searches.** `GetReservationPurchaseRecommendation` and `GetSavingsPlansPurchaseRecommendation` are account-level Cost Explorer calls with no region parameter -- AWS returns recommendations from every region the account has usage in. The tool filters the returned recommendations down to `region`/`include_regions` (minus `exclude_regions`) after the call; when no region constraint is supplied, all regions are returned as before.

## Deployment model

`cudly-mcp` is a local/desktop process, not a deployed service: it is intentionally kept out of the platform component's `iac/`, `terraform/`, and `internal/api` Lambda packaging paths. Run it on the same machine as your MCP client.

## Troubleshooting

- **"provider ... is not configured" / credential errors**: confirm the relevant environment variable(s) from [Configure credentials](#configure-credentials) are set in the shell (or the client's `env` block) that launches `cudly-mcp`, or pass the matching per-call override (`aws_profile` / `azure_subscription_id` / `gcp_project_id`).
- **Azure/GCP purchase calls appear to hang**: Azure Reservations and GCP Compute Commitments both provision asynchronously after the purchase call returns; a `success=true` response means the purchase request was accepted, not necessarily that the resource is already active in the portal/console. Re-run `cudly_search_recommendations` or check the provider console if you need to confirm activation state.
- **Rate limits / throttling from the cloud provider**: retry the same tool call with the same parameters -- the idempotency token guarantees a retry cannot double-purchase no matter how long you wait before retrying (see [Safety model](#safety-model)). If you genuinely want a second, separate purchase with the same parameters instead of a retry, pass a fresh `idempotency_nonce` value.
- **"invalid ... must be one of ..." errors**: every enum-typed parameter (term, payment option, engine, az_config, sp_type, scope, tenancy, platform) is validated against an explicit allow-list; call `cudly_list_commitment_actions` or re-check this README's per-tool schema for the exact accepted values.

## About

Built by [LeanerCloud](https://leanercloud.com), a group of AWS cost
optimization and FinOps specialists, also authors of [AutoSpotting](https://autospotting.io).

Development is sponsored by [Archera](https://www.archera.ai/cudly), which
funds it from insurance purchases made through that page. Archera can insure
the Savings Plans, Reserved Instances and CUD purchases you make with this tool.

If this tool saves you time and money, please give us a ⭐ so others can also find it.

## License and attribution

CUDly is maintained by [LeanerCloud](https://github.com/LeanerCloud) and licensed under the [Open Software License 3.0](LICENSE). See the repository license and attribution files for third-party notices.
