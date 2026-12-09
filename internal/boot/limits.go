package boot

import (
	"fmt"
	"strconv"
	"time"
)

const (
	envRunBound     = "PROCESSOR_RUN_BOUND"
	envModelTimeout = "PROCESSOR_MODEL_TIMEOUT"
	envContextBytes = "PROCESSOR_CONTEXT_BYTES"
)

// LimitsConfig is the deployment's override of the engine's fixed bounds; a zero member leaves that bound at the product's own.
type LimitsConfig struct {
	RunBound     time.Duration
	ModelTimeout time.Duration
	ContextBytes int
}

// LoadLimits returns the deployment's overrides of the run deadline, the model-call timeout and the judgement context ceiling; a variable that is set but empty, unparsable or not positive is a startup error.
func LoadLimits() (LimitsConfig, error) {
	return loadLimits(lookupEnv)
}

func loadLimits(lookup lookupFunc) (LimitsConfig, error) {
	runBound, err := positiveDurationEnv(lookup, envRunBound)
	if err != nil {
		return LimitsConfig{}, err
	}

	modelTimeout, err := positiveDurationEnv(lookup, envModelTimeout)
	if err != nil {
		return LimitsConfig{}, err
	}

	contextBytes, err := positiveIntEnv(lookup, envContextBytes)
	if err != nil {
		return LimitsConfig{}, err
	}

	return LimitsConfig{RunBound: runBound, ModelTimeout: modelTimeout, ContextBytes: contextBytes}, nil
}

func positiveDurationEnv(lookup lookupFunc, key string) (time.Duration, error) {
	val, err := optionalEnv(lookup, key)
	if err != nil || val == "" {
		return 0, err
	}
	d, err := time.ParseDuration(val)
	if err != nil {
		return 0, fmt.Errorf("%s is %q, which is not a duration such as 90s or 30m: %w", key, val, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("%s is %q, which is not a positive duration; leave it unset for the product's own bound", key, val)
	}
	return d, nil
}

func positiveIntEnv(lookup lookupFunc, key string) (int, error) {
	val, err := optionalEnv(lookup, key)
	if err != nil || val == "" {
		return 0, err
	}
	n, err := strconv.Atoi(val)
	if err != nil {
		return 0, fmt.Errorf("%s is %q, which is not a whole number of bytes: %w", key, val, err)
	}
	if n <= 0 {
		return 0, fmt.Errorf("%s is %q, which is not a positive number of bytes; leave it unset for the product's own bound", key, val)
	}
	return n, nil
}
