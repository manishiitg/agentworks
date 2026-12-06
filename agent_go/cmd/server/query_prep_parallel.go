package server

import (
	"sync"
	"time"
)

type retainedPolicyAndSecretsResult struct {
	compatible     bool
	runtimeChanged bool
	policyErr      error
	policyMS       int64
	turnSecrets    map[string]string
	secretsReady   bool
	secretsMS      int64
	wallMS         int64
}

// runRetainedPolicyAndSecretsPrep executes the read-only retained policy
// compatibility check and turn secret resolution concurrently when a turn is
// eligible for retained delivery on the same role. Both operations finish
// before the caller checks policyErr or applies session secrets, so policy
// admission stays strictly before HTTP 202 and denied/incompatible turns never
// mutate session secrets.
func runRetainedPolicyAndSecretsPrep(
	parallel bool,
	policyFn func() (bool, bool, error),
	secretsFn func() map[string]string,
) retainedPolicyAndSecretsResult {
	start := time.Now()
	var out retainedPolicyAndSecretsResult
	if !parallel {
		pStart := time.Now()
		out.compatible, out.runtimeChanged, out.policyErr = policyFn()
		out.policyMS = time.Since(pStart).Milliseconds()
		out.wallMS = time.Since(start).Milliseconds()
		return out
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		pStart := time.Now()
		out.compatible, out.runtimeChanged, out.policyErr = policyFn()
		out.policyMS = time.Since(pStart).Milliseconds()
	}()
	go func() {
		defer wg.Done()
		sStart := time.Now()
		out.turnSecrets = secretsFn()
		out.secretsMS = time.Since(sStart).Milliseconds()
		out.secretsReady = true
	}()
	wg.Wait()
	out.wallMS = time.Since(start).Milliseconds()
	return out
}
