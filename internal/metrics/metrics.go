// Package metrics defines the Prometheus metrics exported by sovr-harvest.
package metrics

import (
	"math/big"
	"strings"
	"time"

	"cosmossdk.io/math"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

const ns = "sovr_harvest"

// The values of the result label of the attempt counters.
const (
	ResultSuccess                 = "success"
	ResultFailed                  = "failed"
	ResultBelowThreshold          = "below_threshold"
	ResultFeeTooHigh              = "fee_too_high"
	ResultInsufficientBalance     = "insufficient_balance"
	ResultNoGrant                 = "no_grant"
	ResultDryRun                  = "dry_run"
	ResultWithdrawAddressMismatch = "withdraw_address_mismatch"
	ResultValidatorNotBonded      = "validator_not_bonded"
	ResultGrantLimit              = "grant_limit"
)

// The values of the stage label of errors_total.
const (
	StageQuery           = "query"
	StageGrant           = "grant"
	StageWithdrawAddress = "withdraw_address"
	StageSimulate        = "simulate"
	StageSecret          = "secret"
	StageSign            = "sign"
	StageBroadcast       = "broadcast"
	StageConfirm         = "confirm"
	StagePanic           = "panic"
)

// The values of the source label.
const (
	SourceCommission     = "commission"
	SourceSelfDelegation = "self_delegation"
)

// The values of the role label of account_balance_usovr. The low balance alert
// in examples/alerts.yml selects RoleSigner.
const (
	RoleSigner   = "signer"
	RoleOperator = "operator"
)

// The values of the result label of polls_total and secret_fetch_total. Only
// RecordPoll and RecordSecretFetch set them.
const (
	outcomeOK    = "ok"
	outcomeError = "error"
)

var (
	sources  = []string{SourceCommission, SourceSelfDelegation}
	outcomes = []string{outcomeOK, outcomeError}
)

// All label values. With these lists, each series starts at zero before its
// first event, and the help texts show each value. If a counter first shows at
// 1, Prometheus shows no increase() for it. Then the first failure after a
// restart is not visible.
var (
	ClaimResults = []string{ResultSuccess, ResultFailed, ResultBelowThreshold, ResultFeeTooHigh, ResultInsufficientBalance, ResultNoGrant, ResultDryRun}
	ErrorStages  = []string{StageQuery, StageGrant, StageWithdrawAddress, StageSimulate, StageSecret, StageSign, StageBroadcast, StageConfirm, StagePanic}
	// RestakeResults has the claim results, and the results that only a
	// restake has.
	RestakeResults = append(append([]string{}, ClaimResults...), ResultWithdrawAddressMismatch, ResultValidatorNotBonded, ResultGrantLimit)
)

type Metrics struct {
	Registry *prometheus.Registry

	BuildInfo *prometheus.GaugeVec

	ChainHeight        prometheus.Gauge
	PendingRewards     *prometheus.GaugeVec // validator, source
	ClaimableRewards   *prometheus.GaugeVec // validator
	MinClaim           *prometheus.GaugeVec // validator
	OutstandingRewards *prometheus.GaugeVec // validator
	ValidatorBonded    *prometheus.GaugeVec // validator
	ValidatorJailed    *prometheus.GaugeVec // validator
	ValidatorTokens    *prometheus.GaugeVec // validator
	// WithdrawAddressMatchesOperator is 1 if the operator withdraw address is
	// the operator account. The claimer sets it when the query succeeds.
	WithdrawAddressMatchesOperator *prometheus.GaugeVec // validator
	AccountBalance                 *prometheus.GaugeVec // validator, address, role
	NextClaim                      *prometheus.GaugeVec // validator
	GrantExpiry                    *prometheus.GaugeVec // validator, msg_type

	Claimed       *prometheus.CounterVec // validator, source
	FeesPaid      *prometheus.CounterVec // validator
	ClaimAttempts *prometheus.CounterVec // validator, result
	ClaimFailures *prometheus.GaugeVec   // validator
	LastClaim     *prometheus.GaugeVec   // validator
	LastClaimGas  *prometheus.GaugeVec   // validator

	Restakeable     *prometheus.GaugeVec   // validator
	MinRestake      *prometheus.GaugeVec   // validator
	RestakeInterval *prometheus.GaugeVec   // validator
	Restaked        *prometheus.CounterVec // validator
	RestakeFeesPaid *prometheus.CounterVec // validator
	RestakeAttempts *prometheus.CounterVec // validator, result
	RestakeFailures *prometheus.GaugeVec   // validator
	LastRestake     *prometheus.GaugeVec   // validator
	NextRestake     *prometheus.GaugeVec   // validator

	Polls       *prometheus.CounterVec // result
	LastPoll    prometheus.Gauge
	LastPollOK  prometheus.Gauge
	Errors      *prometheus.CounterVec // validator, stage
	SecretFetch *prometheus.CounterVec // result
	SecretTime  prometheus.Histogram
}

// New returns the metrics, registered in a new registry. It sets build_info and
// makes the series that have no validator label.
func New(version, chainID string) *Metrics {
	v := []string{"validator"}
	m := &Metrics{
		Registry: prometheus.NewRegistry(),
		BuildInfo: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "build_info",
			Help: "Always 1. The labels show the build version and the configured chain."}, []string{"version", "chain_id"}),
		ChainHeight: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: ns, Name: "chain_height",
			Help: "Latest block height that the last poll saw."}),
		PendingRewards: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "pending_usovr",
			Help: "Rewards that you can withdraw now, by source (" + strings.Join(sources, ", ") + ")."}, []string{"validator", "source"}),
		ClaimableRewards: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "claimable_usovr",
			Help: "Pending rewards from the sources that this validator claims. A claim is due when this value gets to min_claim."}, v),
		MinClaim: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "min_claim_usovr",
			Help: "The min_claim value of the validator in the config."}, v),
		OutstandingRewards: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "validator_outstanding_usovr",
			Help: "All undistributed rewards for the validator. This includes the shares of other delegators."}, v),
		ValidatorBonded: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "validator_bonded",
			Help: "1 if the validator is in the bonded set."}, v),
		ValidatorJailed: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "validator_jailed",
			Help: "1 if the validator is jailed."}, v),
		ValidatorTokens: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "validator_tokens_usovr",
			Help: "Total tokens bonded to the validator."}, v),
		WithdrawAddressMatchesOperator: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "withdraw_address_matches_operator",
			Help: "1 if the withdraw address of the operator is the operator account, 0 if it is not. The claimer sets it when the withdraw address query succeeds. A restake stops on 0. A claim still sends the rewards to that address."}, v),
		AccountBalance: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "account_balance_usovr",
			Help: "Spendable balance by role: " + RoleSigner + " (signs and pays the claim fees) or " + RoleOperator + " (shown when an authz grantee signs)."}, []string{"validator", "address", "role"}),
		NextClaim: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "next_claim_timestamp_seconds",
			Help: "Earliest time that the claimer can send the next claim."}, v),
		GrantExpiry: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "authz_grant_expiry_timestamp_seconds",
			Help: "Expiry of the authz grant from the operator to the grantee, by msg type. +Inf means no expiry. 0 means no grant."}, []string{"validator", "msg_type"}),
		Claimed: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Name: "claimed_usovr_total",
			Help: "Rewards that this process claimed, from tx events, by source."}, []string{"validator", "source"}),
		FeesPaid: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Name: "fees_paid_usovr_total",
			Help: "Fees for the claim txs that this process sent."}, v),
		ClaimAttempts: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Name: "claim_attempts_total",
			Help: "Claim decisions by result: " + strings.Join(ClaimResults, ", ") + ". " + ResultFailed +
				" is a simulate, secret, sign, broadcast, or confirm error. After an unknown broadcast result, the claimer counts the attempt only when it knows the result."}, []string{"validator", "result"}),
		ClaimFailures: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "claim_consecutive_failures",
			Help: "Number of failed claim attempts in a row. A successful claim or a skipped claim sets it to 0."}, v),
		LastClaim: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "last_claim_timestamp_seconds",
			Help: "Time of the last confirmed claim tx that this process sent."}, v),
		LastClaimGas: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "last_claim_gas_used",
			Help: "Gas that the last confirmed claim tx used."}, v),
		Restakeable: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "restakeable_usovr",
			Help: "Amount that a restake can delegate now: the operator balance minus restake_reserve, and minus max_fee if the operator signs. 0 if the restake cannot run for a reason that is not the amount."}, v),
		MinRestake: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "min_restake_usovr",
			Help: "The min_restake value of the validator in the config."}, v),
		RestakeInterval: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "restake_interval_seconds",
			Help: "The restake_interval value in the config, for each validator with restake."}, v),
		Restaked: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Name: "restaked_usovr_total",
			Help: "Tokens that this process delegated to the validator from the operator account."}, v),
		RestakeFeesPaid: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Name: "restake_fees_paid_usovr_total",
			Help: "Fees for the restake txs that this process sent."}, v),
		RestakeAttempts: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Name: "restake_attempts_total",
			Help: "Restake decisions by result: " + strings.Join(RestakeResults, ", ") + "."}, []string{"validator", "result"}),
		RestakeFailures: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "restake_consecutive_failures",
			Help: "Number of failed restake attempts in a row. A successful restake or a skipped restake sets it to 0."}, v),
		LastRestake: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "last_restake_timestamp_seconds",
			Help: "Time of the last confirmed restake tx that this process sent."}, v),
		NextRestake: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: ns, Name: "next_restake_timestamp_seconds",
			Help: "Earliest time that the claimer can send the next restake."}, v),
		Polls: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Name: "polls_total",
			Help: "Poll cycles by result (" + strings.Join(outcomes, ", ") + ")."}, []string{"result"}),
		LastPoll: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: ns, Name: "last_poll_timestamp_seconds",
			Help: "Time of the last poll cycle."}),
		LastPollOK: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: ns, Name: "last_successful_poll_timestamp_seconds",
			Help: "Time of the last poll cycle with no errors."}),
		Errors: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Name: "errors_total",
			Help: "Errors by stage: " + strings.Join(ErrorStages, ", ") + "."}, []string{"validator", "stage"}),
		SecretFetch: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: ns, Name: "secret_fetch_total",
			Help: "1Password secret fetches by result (" + strings.Join(outcomes, ", ") + ")."}, []string{"result"}),
		SecretTime: prometheus.NewHistogram(prometheus.HistogramOpts{Namespace: ns, Name: "secret_fetch_duration_seconds",
			Help: "Time to get a secret from 1Password.", Buckets: []float64{.25, .5, 1, 2, 5, 10, 30}}),
	}
	m.Registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.BuildInfo, m.ChainHeight, m.PendingRewards, m.ClaimableRewards, m.MinClaim, m.OutstandingRewards, m.ValidatorBonded,
		m.ValidatorJailed, m.ValidatorTokens, m.WithdrawAddressMatchesOperator, m.AccountBalance, m.NextClaim, m.GrantExpiry, m.Claimed, m.FeesPaid,
		m.ClaimAttempts, m.ClaimFailures, m.LastClaim, m.LastClaimGas, m.Restakeable, m.MinRestake, m.RestakeInterval, m.Restaked,
		m.RestakeFeesPaid, m.RestakeAttempts, m.RestakeFailures, m.LastRestake, m.NextRestake, m.Polls, m.LastPoll, m.LastPollOK, m.Errors,
		m.SecretFetch, m.SecretTime,
	)
	m.BuildInfo.WithLabelValues(version, chainID).Set(1)
	for _, r := range outcomes {
		m.Polls.WithLabelValues(r)
		m.SecretFetch.WithLabelValues(r)
	}
	return m
}

// RecordPoll records one poll cycle that ended at the time at. err is the
// joined error of all validators, or nil.
func (m *Metrics) RecordPoll(at time.Time, err error) {
	m.LastPoll.Set(float64(at.Unix()))
	m.Polls.WithLabelValues(outcome(err)).Inc()
	if err == nil {
		m.LastPollOK.Set(float64(at.Unix()))
	}
}

// RecordSecretFetch records one secret fetch, its duration, and its error.
func (m *Metrics) RecordSecretFetch(took time.Duration, err error) {
	m.SecretTime.Observe(took.Seconds())
	m.SecretFetch.WithLabelValues(outcome(err)).Inc()
}

func outcome(err error) string {
	if err != nil {
		return outcomeError
	}
	return outcomeOK
}

// InitValidator makes the counter series of val, with the value zero.
func (m *Metrics) InitValidator(val string) {
	for _, r := range ClaimResults {
		m.ClaimAttempts.WithLabelValues(val, r)
	}
	for _, s := range ErrorStages {
		m.Errors.WithLabelValues(val, s)
	}
	for _, s := range sources {
		m.Claimed.WithLabelValues(val, s)
	}
	m.FeesPaid.WithLabelValues(val)
	m.ClaimFailures.WithLabelValues(val).Set(0)
	// 0 until a withdraw address query succeeds. The alert has a delay.
	m.WithdrawAddressMatchesOperator.WithLabelValues(val).Set(0)
}

// InitRestake makes the restake counter series of val, with the value zero.
func (m *Metrics) InitRestake(val string) {
	for _, r := range RestakeResults {
		m.RestakeAttempts.WithLabelValues(val, r)
	}
	m.Restaked.WithLabelValues(val)
	m.RestakeFeesPaid.WithLabelValues(val)
	m.RestakeFailures.WithLabelValues(val).Set(0)
}

// Float converts an integer amount to float64 for a gauge. The amounts are
// much less than 2^53. Thus, in practice, the conversion is exact. A nil Int
// is 0. The node can leave an amount field out, and a nil Int panics in
// BigInt.
func Float(i math.Int) float64 {
	if i.IsNil() {
		return 0
	}
	f, _ := new(big.Float).SetInt(i.BigInt()).Float64()
	return f
}

// Bool converts b to a gauge value: 1 for true, 0 for false.
func Bool(b bool) float64 {
	if b {
		return 1
	}
	return 0
}
