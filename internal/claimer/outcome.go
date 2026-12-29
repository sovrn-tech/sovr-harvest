package claimer

import (
	"log/slog"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/sovrn-tech/sovr-harvest/internal/metrics"
)

// Each attempt of an action ends in one outcome. The steps of an attempt only
// make the outcome. settle is the only code that records it: it counts the
// result, sets the schedule, and tracks the tx.

type outcomeKind int

const (
	// outcomeSkipped: the claimer sent nothing, on purpose.
	outcomeSkipped outcomeKind = iota
	// outcomeFailed: the claimer waits for a backoff before the next attempt.
	outcomeFailed
	// outcomePending: the tx can still get into a block. A later poll makes
	// its last outcome.
	outcomePending
	// outcomeSucceeded: the tx is in a block, and it did not fail.
	outcomeSucceeded
)

type outcome struct {
	kind   outcomeKind
	result string // the result label of the attempt; empty while pending
	stage  string // the stage label of errors_total, if the outcome has one
	err    error  // the error that Poll returns
	tx     *sentTx
	res    *sdk.TxResponse // set only if tx is in a block
	msg    string          // the log message, if settle logs the outcome
	attrs  []any           // the log attributes of msg
}

// skip is the outcome of an attempt that has nothing to send. why and attrs
// go into the log.
func skip(result, why string, attrs ...any) outcome {
	return outcome{kind: outcomeSkipped, result: result, msg: why, attrs: attrs}
}

// fail is the outcome of an attempt that cannot succeed now. stage is empty
// if the failure does not count in errors_total.
func fail(result, stage string, err error) outcome {
	return outcome{kind: outcomeFailed, result: result, stage: stage, err: err}
}

// failAt is the outcome of an error in one step of a tx.
func failAt(stage string, err error) outcome {
	return fail(metrics.ResultFailed, stage, err)
}

// settle records o, an outcome of the action a for val. It reports if the
// attempt used the one tx of this poll, which each outcome but a skip does.
// It returns the error of o.
func (c *Claimer) settle(a *action, val string, o outcome, log *slog.Logger) (bool, error) {
	// The chain takes the fee of each tx in a block, also of a failed tx.
	if o.res != nil {
		a.fees.WithLabelValues(val).Add(metrics.Float(o.tx.fee))
	}
	if o.stage != "" {
		c.m.Errors.WithLabelValues(val, o.stage).Inc()
	}
	if o.result != "" {
		a.attempts.WithLabelValues(val, o.result).Inc()
	}

	if o.kind == outcomePending {
		if o.tx.sent.IsZero() {
			o.tx.sent = c.now()
		}
		c.unconfirmed[val] = o.tx
		if o.msg != "" {
			log.Warn(o.msg, o.attrs...)
		}
		return true, o.err
	}
	if o.tx != nil {
		delete(c.unconfirmed, val)
	}

	st := a.sched[val]
	switch o.kind {
	case outcomeSkipped:
		// No tx failed. Without this reset, failures would stay above 0 until
		// the next successful tx if skips come after a failure. For example,
		// a person claims the rewards manually, and the rewards are then less
		// than min_claim.
		c.setFailures(a, val, 0)
		log.Info(o.msg, o.attrs...)
		return false, nil
	case outcomeFailed:
		c.setFailures(a, val, st.failures+1)
		st.next = c.now().Add(backoff(st.failures))
	case outcomeSucceeded:
		c.setFailures(a, val, 0)
		st.next = c.now().Add(a.interval + c.jitter(c.cfg.ClaimJitter.Duration))
		attrs := append(o.attrs, "block", o.res.Height, "gas_used", o.res.GasUsed)
		attrs = append(attrs, a.record(val, o.res, o.tx.value)...)
		log.Info(o.msg, append(attrs, "next_"+a.name, st.next.Format(time.RFC3339))...)
	}
	a.nextTime.WithLabelValues(val).Set(float64(st.next.Unix()))
	return true, o.err
}

func (c *Claimer) setFailures(a *action, val string, n int) {
	a.sched[val].failures = n
	a.failures.WithLabelValues(val).Set(float64(n))
}
