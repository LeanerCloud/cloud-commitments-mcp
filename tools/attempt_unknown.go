package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/LeanerCloud/cloud-commitments-go/pkg/common"
	"github.com/LeanerCloud/cloud-commitments-go/pkg/provider"
)

// processUnknown is the in-memory record of tokens whose purchase ended with
// common.ErrOutcomeUnknown, used when EnvBudgetState is unset. Guarded by
// processAttemptsMu.
var processUnknown = map[string]time.Time{}

// markUnknownOutcome records that the purchase for token may have landed.
// The mark is never cleared: if the commitment exists it satisfies the
// request, and if it does not the operator retries with a fresh nonce. It
// expires with the attempt record after attemptRetention.
func markUnknownOutcome(token string) error {
	now := budgetNow().UTC()
	path := strings.TrimSpace(os.Getenv(EnvBudgetState))
	if path == "" {
		processAttemptsMu.Lock()
		defer processAttemptsMu.Unlock()
		processUnknown[token] = now
		return nil
	}
	return updateAttemptFile(path+".attempts", now, func(st *attemptState) bool {
		if st.Unknown == nil {
			st.Unknown = map[string]time.Time{}
		}
		st.Unknown[token] = now
		return true
	})
}

// noteUnknownOutcome marks token when err wraps ErrOutcomeUnknown and returns
// text for the caller when the mark could not be recorded (so the retry will
// not be blocked), else "".
func noteUnknownOutcome(token string, err error) string {
	if !errors.Is(err, common.ErrOutcomeUnknown) {
		return ""
	}
	if markErr := markUnknownOutcome(token); markErr != nil {
		return fmt.Sprintf(" (the unknown outcome could not be recorded, so a retry will not be blocked: %v)", markErr)
	}
	return ""
}

// noteTagMissing blocks a repeat of a purchase that succeeded but whose dedupe
// tag could not be written (a re-drive cannot find it by token and would buy
// again), reusing the unknown-outcome block, and returns the warning for the
// caller.
func noteTagMissing(token string) string {
	const msg = "The purchase SUCCEEDED, but its idempotency tag could not be written, so a repeat of this request cannot detect it. It must not be repeated."
	if err := markUnknownOutcome(token); err != nil {
		return msg + fmt.Sprintf(" Nothing will stop an identical repeat, because the block could not be recorded: %v", err)
	}
	return msg + " An identical call is now refused; use a fresh idempotency_nonce only to buy more."
}

// unknownOutcomeEnded returns when the unknown-outcome attempt on token ended.
func unknownOutcomeEnded(token string) (ended time.Time, found, durable bool, err error) {
	path := strings.TrimSpace(os.Getenv(EnvBudgetState))
	if path == "" {
		processAttemptsMu.Lock()
		defer processAttemptsMu.Unlock()
		ended, found = processUnknown[token]
		return ended, found, false, nil
	}
	err = updateAttemptFile(path+".attempts", budgetNow().UTC(), func(st *attemptState) bool {
		ended, found = st.Unknown[token]
		return false
	})
	return ended, found, true, err
}

// refuseUnknownOutcomeRedrive blocks a repeat of a request whose earlier
// attempt ended with an unknown outcome (EC2 and Redshift purchases have no
// server-side dedupe, so a retry can buy twice). When the client can
// reconcile, the refusal names the commitment it finds; either way the block
// stays, because only a fresh idempotency_nonce authorizes another purchase.
func refuseUnknownOutcomeRedrive(ctx context.Context, client provider.ServiceClient, rec common.Recommendation, opts common.PurchaseOptions) error {
	ended, found, durable, err := unknownOutcomeEnded(opts.IdempotencyToken)
	if err != nil {
		return fmt.Errorf("refusing real purchase: unknown-outcome state unusable: %w", err)
	}
	if !found {
		return nil
	}
	verdict := common.ReconcileResult{Verdict: common.ReconcileUnknown, Reason: "this client cannot look the purchase up"}
	if r, ok := client.(provider.PurchaseReconciler); ok {
		verdict = r.ReconcilePurchase(ctx, common.ReconcileRequest{AttemptEndedAt: ended, Options: opts, Recommendation: rec})
	}
	where := "persisted in " + EnvBudgetState
	if !durable {
		where = "kept in memory only (set " + EnvBudgetState + " to keep it across restarts)"
	}
	if verdict.IsFound() {
		return fmt.Errorf("refusing real purchase: an earlier attempt with this request ended with an unknown outcome or succeeded without its dedupe tag, and the commitment exists (%s). Do not repeat it; use a fresh idempotency_nonce only to buy more. This block is %s", verdict.CommitmentID, where)
	}
	detail := verdict.Reason
	if len(verdict.CandidateIDs) > 0 {
		detail += "; candidates: " + strings.Join(verdict.CandidateIDs, ", ")
	}
	return fmt.Errorf("refusing real purchase: an earlier attempt with this request ended with an unknown outcome, or succeeded without its dedupe tag, and the provider lookup could not confirm it (%s). If an earlier response reported success, it WAS bought: do not repeat it. Otherwise it may have been bought: check the provider console, and only if no matching commitment exists repeat with a fresh idempotency_nonce. This block is %s",
		detail, where)
}
