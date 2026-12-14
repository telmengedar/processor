package ports

import (
	"fmt"
	"log/slog"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/ollama"
	"github.com/telmengedar/processor/internal/openaicompat"
)

// Suppression is the control an adapter sends to keep the model's reasoning channel off, and where that control comes from.
type Suppression struct {
	Control  string
	Standing string
}

// ThinkingSuppression returns the control the protocol's adapter sends by default to keep the model's reasoning channel off.
func ThinkingSuppression(protocol string) (Suppression, error) {
	switch protocol {
	case boot.ProtocolOpenAICompat:
		return Suppression{Control: openaicompat.ThinkingSuppression, Standing: openaicompat.ThinkingSuppressionStanding}, nil
	case boot.ProtocolOllama:
		return Suppression{Control: ollama.ThinkingSuppression, Standing: ollama.ThinkingSuppressionStanding}, nil
	}
	return Suppression{}, fmt.Errorf("model protocol %q has no adapter in this binary, so no thinking-suppression control is in force", protocol)
}

// StateThinkingSuppression writes the one boot line naming the control the protocol's adapter sends on the named call path to keep the reasoning channel off.
func StateThinkingSuppression(logger *slog.Logger, path, protocol string) error {
	suppression, err := ThinkingSuppression(protocol)
	if err != nil {
		return err
	}
	message := "thinking suppressed on every model call"
	if path == "judgement" {
		message = "chat thinking off by default; per-config thinking=true enables native Ollama derivation and judgement"
	}
	logger.Info(message,
		"path", path, "protocol", protocol, "control", suppression.Control, "standing", suppression.Standing)
	return nil
}

func StateModelThinking(logger *slog.Logger, path string, cfg boot.ModelConfig) error {
	if cfg.OpenAIProfile == nil {
		return StateThinkingSuppression(logger, path, cfg.Protocol)
	}
	if cfg.Protocol != boot.ProtocolOpenAICompat {
		return fmt.Errorf("OpenAI profile requires openai-compat protocol")
	}
	effort := "omitted"
	if cfg.OpenAIProfile.ReasoningEffort() != "" {
		effort = "configured"
	}
	logger.Info("effective provider reasoning is unqualified", "path", path, "protocol", cfg.Protocol, "effort", effort)
	return nil
}
