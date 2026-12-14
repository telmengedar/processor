package boot

import (
	"strings"
	"testing"
)

func TestOpenAIProfileBootValidation(t *testing.T) {
	for _, condense := range []bool{false, true} {
		prefix := "PROCESSOR_MODEL_"
		if condense {
			prefix = "PROCESSOR_CONDENSE_MODEL_"
		}
		for _, tc := range []struct {
			name   string
			delta  map[string]string
			remove string
			valid  bool
		}{
			{"minimal", map[string]string{"OPENAI_PROFILE": `{"version":1}`}, "", true},
			{"omitted", nil, "", true},
			{"no auth", map[string]string{"OPENAI_PROFILE": `{"version":1,"auth":"none"}`}, "", true},
			{"bearer", map[string]string{"OPENAI_PROFILE": `{"version":1,"auth":"bearer"}`, "KEY": "synthetic-private"}, "", true},
			{"empty", map[string]string{"OPENAI_PROFILE": ""}, "", false},
			{"unknown", map[string]string{"OPENAI_PROFILE": `{"version":1,"secret":"synthetic-private"}`}, "", false},
			{"conflict", map[string]string{"OPENAI_PROFILE": `{"version":1,"auth":"none"}`, "KEY": "synthetic-private"}, "", false},
			{"bearer missing", map[string]string{"OPENAI_PROFILE": `{"version":1,"auth":"bearer"}`}, "", false},
			{"explicit empty key", map[string]string{"OPENAI_PROFILE": `{"version":1,"auth":"none"}`, "KEY": ""}, "", false},
			{"protocol", map[string]string{"OPENAI_PROFILE": `{"version":1}`, "PROTOCOL": "ollama"}, "", false},
			{"userinfo", map[string]string{"OPENAI_PROFILE": `{"version":1}`, "URL": "https://user:synthetic-private@invalid.invalid"}, "", false},
			{"query", map[string]string{"OPENAI_PROFILE": `{"version":1}`, "URL": "https://invalid.invalid?synthetic-private"}, "", false},
			{"header", map[string]string{"OPENAI_PROFILE": `{"version":1}`, "KEY": "synthetic-private\r\n"}, "", false},
			{"missing endpoint", map[string]string{"OPENAI_PROFILE": `{"version":1}`}, "URL", false},
		} {
			t.Run(prefix+tc.name, func(t *testing.T) {
				env := validEnv(nil)
				env[prefix+"URL"] = "https://configured.invalid/v1"
				env[prefix+"ID"] = "model"
				for k, v := range tc.delta {
					env[prefix+k] = v
				}
				if tc.remove != "" {
					delete(env, prefix+tc.remove)
				}
				var cfg ModelConfig
				var err error
				if condense {
					cfg, _, err = loadCondenseModel(fixedLookup(env))
				} else {
					cfg, err = loadModel(fixedLookup(env))
				}
				if (err == nil) != tc.valid {
					t.Fatalf("valid=%v err=%v", tc.valid, err)
				}
				if err != nil && (strings.Contains(err.Error(), "synthetic-private") || strings.Contains(err.Error(), "invalid.invalid")) {
					t.Fatal("boot leaked input")
				}
				_, present := env[prefix+"OPENAI_PROFILE"]
				if err == nil && (cfg.OpenAIProfile != nil) != present {
					t.Fatal("profile reader ignored")
				}
			})
		}
	}
}

func TestOpenAIProfileCondenseReaderDoesNotInheritJudgementProfile(t *testing.T) {
	env := validEnv(map[string]string{envModelOpenAIProfile: `{"version":1,"metadata":{"label":"judgement"}}`})
	cfg, err := loadModel(fixedLookup(env))
	if err != nil || cfg.OpenAIProfile == nil {
		t.Fatal("judgement reader missing")
	}
	c, present, err := loadCondenseModel(fixedLookup(env))
	if err != nil || present || c.OpenAIProfile != nil {
		t.Fatal("implicit condense config")
	}
	env[envCondenseModelURL] = "https://fill.invalid/v1"
	env[envCondenseModelID] = "fill"
	c, present, err = loadCondenseModel(fixedLookup(env))
	if err != nil || !present || c.OpenAIProfile != nil {
		t.Fatal("explicit condense inherited profile")
	}
	delete(env, envCondenseModelURL)
	env[envCondenseModelOpenAIProfile] = `{"version":1}`
	if _, _, err = loadCondenseModel(fixedLookup(env)); err == nil {
		t.Fatal("dangling condense profile accepted")
	}
}
