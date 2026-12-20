package ports

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/loop"
	"github.com/telmengedar/processor/internal/ollama"
	"github.com/telmengedar/processor/internal/openaicompat"
)

// SilenceBound returns the longest silence the protocol's adapter tolerates from its endpoint of its own accord.
func SilenceBound(protocol string) (time.Duration, error) {
	switch protocol {
	case boot.ProtocolOpenAICompat:
		return openaicompat.DefaultTimeout, nil
	case boot.ProtocolOllama:
		return ollama.DefaultTimeout, nil
	}
	return 0, fmt.Errorf("model protocol %q has no adapter in this binary, so no silence bound is in force", protocol)
}

// Affordability resolves the deployment's declared floors and the call sites a run issues under protocol, whose silence bound modelTimeout replaces where it is not zero.
func Affordability(protocol string, declared boot.FloorsConfig, runBound, modelTimeout time.Duration) (loop.Floors, []loop.CallSite, error) {
	silenceBound, err := SilenceBound(protocol)
	if err != nil {
		return loop.Floors{}, nil, err
	}
	if modelTimeout > 0 {
		silenceBound = modelTimeout
	}

	floors := loop.Floors{}
	if declared.TokensPerSecond != nil {
		floors.TokensPerSecond = *declared.TokensPerSecond
	}
	if declared.PromptBytesPerSecond != nil {
		floors.PromptBytesPerSecond = *declared.PromptBytesPerSecond
	}

	return floors.Resolved(), loop.CallSites(silenceBound, runBound), nil
}

const (
	streamedBoundStatement = "a judgement call's prompt is priced against the longest silence the endpoint may keep before its first byte, which is not the call's total duration, so a call that keeps producing output is never cut"
	profiledBoundStatement = "the judgement model is profiled, so its endpoint answers unstreamed and sends nothing before its reply is complete: the bound its prompt is priced against is the longest wait for the whole reply, and a generation that outlasts it is cut"
)

// StateAffordability writes the boot lines that report, per call site, what its budget costs at the declared floors and how much of the bound that binds it is left over, and whether that bound is a silence or the wait for a whole reply (profiled).
func StateAffordability(logger *slog.Logger, floors loop.Floors, sites []loop.CallSite, profiled bool) {
	resolved := floors.Resolved()
	statement := streamedBoundStatement
	if profiled {
		statement = profiledBoundStatement
	}
	logger.Info("model rate floors declared: these are the deployment's assertions about its endpoint, not measurements of it; generation is priced only where a call site carries an output limit, and processor sets none; "+statement,
		"tokensPerSecond", resolved.TokensPerSecond, "promptBytesPerSecond", resolved.PromptBytesPerSecond, "safetyFactor", loop.AffordabilitySafety)

	for _, headroom := range loop.Afford(sites, resolved) {
		if headroom.Affordable() {
			logger.Info("call site affordable at the declared floors",
				"site", headroom.Name, "budget", budgetField(headroom), "promptCeiling", headroom.PromptCeiling,
				"bound", headroom.Bound, "generation", round(headroom.Generation), "prompt", round(headroom.Prompt),
				"allowed", round(headroom.Allowed), "headroom", round(headroom.Spare))
			continue
		}

		attrs := []any{
			"site", headroom.Name, "budget", budgetField(headroom), "promptCeiling", headroom.PromptCeiling,
			"bound", headroom.Bound, "generation", round(headroom.Generation), "prompt", round(headroom.Prompt),
			"allowed", round(headroom.Allowed), "shortfall", round(-headroom.Spare),
		}
		if headroom.Budget > 0 {
			attrs = append(attrs, "declaredTokensPerSecond", resolved.TokensPerSecond, "requiredTokensPerSecond", headroom.RequiredTokensPerSecond)
		}
		attrs = append(attrs, "declaredPromptBytesPerSecond", resolved.PromptBytesPerSecond, "requiredPromptBytesPerSecond", headroom.RequiredPromptBytesPerSecond)

		logger.Warn(unaffordableSentence(headroom), attrs...)
	}
}

func unaffordableSentence(headroom loop.Headroom) string {
	prefix := fmt.Sprintf("call site %q is not affordable at the declared floors", headroom.Name)

	switch {
	case headroom.Budget == 0 && headroom.RequiredPromptBytesPerSecond > 0:
		return fmt.Sprintf("%s: it carries no output limit, so only its prompt is priced, and this host would have to process the prompt at %.0f bytes per second",
			prefix, headroom.RequiredPromptBytesPerSecond)
	case headroom.Budget == 0:
		return fmt.Sprintf("%s: it carries no output limit, and no prompt rate affords the prompt within the bound", prefix)
	case headroom.RequiredTokensPerSecond > 0 && headroom.RequiredPromptBytesPerSecond > 0:
		return fmt.Sprintf("%s: this host would have to deliver at least %.1f tokens per second, or process the prompt at %.0f bytes per second",
			prefix, headroom.RequiredTokensPerSecond, headroom.RequiredPromptBytesPerSecond)
	case headroom.RequiredTokensPerSecond > 0:
		return fmt.Sprintf("%s: this host would have to deliver at least %.1f tokens per second, and no prompt rate affords it on its own",
			prefix, headroom.RequiredTokensPerSecond)
	case headroom.RequiredPromptBytesPerSecond > 0:
		return fmt.Sprintf("%s: no generation rate affords it on its own, because the prompt alone claims the bound; this host would have to process the prompt at %.0f bytes per second",
			prefix, headroom.RequiredPromptBytesPerSecond)
	default:
		return fmt.Sprintf("%s: neither a faster generation rate nor a faster prompt rate affords it alone, because each half already claims the whole bound",
			prefix)
	}
}

func budgetField(headroom loop.Headroom) any {
	if headroom.Budget == 0 {
		return "unlimited"
	}
	return headroom.Budget
}

func round(d time.Duration) time.Duration {
	return d.Round(time.Millisecond)
}
