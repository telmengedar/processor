package boot

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestOllamaContextTokensValidateExactPositiveIntegerRegistry(t *testing.T) {
	for _, raw := range []string{
		"", " ", "{\"\xff\":1}", "null", "[]", "true", `{"m":1} {}`, `{"m":1} junk`,
		`{"m":1, "m":2}`, `{"m":1,"\u006d":2}`, `{"m":1,}`, `{"m":`,
		`{"":1}`, `{" m":1}`, `{"m ":1}`, `{"m\n":1}`, `{"m":null}`,
		`{"m":false}`, `{"m":"65536"}`, `{"m":1.0}`, `{"m":1e3}`,
		`{"m":0}`, `{"m":-1}`, `{"m":[]}`, `{"m":{}}`,
		`{"m":999999999999999999999999999999999999}`,
	} {
		t.Run(raw, func(t *testing.T) {
			_, err := loadOllamaContextTokens(fixedLookup(map[string]string{envOllamaContextTokens: raw}))
			if err == nil || !strings.Contains(err.Error(), envOllamaContextTokens) {
				t.Fatalf("invalid registry accepted or variable unnamed: %v", err)
			}
			if strings.Contains(err.Error(), raw) && len(raw) > 10 {
				t.Fatal("error echoed the supplied registry")
			}
		})
	}
	maxInt := int(^uint(0) >> 1)
	for _, raw := range []string{`{}`, `{"qwen4:35b-a3b-q4_K_M":65536,"other:Case":131072}`, `{"m":` + strconv.Itoa(maxInt) + `}`} {
		got, err := loadOllamaContextTokens(fixedLookup(map[string]string{envOllamaContextTokens: raw}))
		if err != nil || got == nil {
			t.Fatalf("valid registry %s: %v", raw, err)
		}
	}
	got, err := loadOllamaContextTokens(fixedLookup(nil))
	if got != nil || err != nil {
		t.Fatalf("absent registry = %v, %v", got, err)
	}
}

func TestBothModelProfilesLoadSharedContextRegistryWithoutChangingModelSelection(t *testing.T) {
	want := map[string]int{"judge": 65536, "condense": 32768}
	for _, protocol := range []string{ProtocolOllama, ProtocolOpenAICompat} {
		env := validEnv(map[string]string{
			envModelProtocol: protocol, envModelID: "judge",
			envCondenseModelURL: "http://condense.invalid", envCondenseModelID: "condense",
			envCondenseModelProtocol: ProtocolOllama,
			envOllamaContextTokens:   `{"judge":65536,"condense":32768}`,
		})
		judge, err := loadModel(fixedLookup(env))
		if err != nil || !reflect.DeepEqual(judge.ContextTokens, want) || judge.ID != "judge" || judge.Protocol != protocol {
			t.Fatalf("judgement profile changed: %+v, %v", judge, err)
		}
		condense, configured, err := loadCondenseModel(fixedLookup(env))
		if err != nil || !configured || condense.ID != "condense" || !reflect.DeepEqual(condense.ContextTokens, want) {
			t.Fatalf("condense profile changed: %+v, %v, %v", condense, configured, err)
		}
		env[envOllamaContextTokens] = `{"judge":0}`
		if _, err := loadModel(fixedLookup(env)); err == nil {
			t.Fatal("invalid registry accepted by judgement loader")
		}
		if _, _, err := loadCondenseModel(fixedLookup(env)); err == nil {
			t.Fatal("invalid registry accepted by condense loader")
		}
		delete(env, envCondenseModelURL)
		if _, _, err := loadCondenseModel(fixedLookup(env)); err == nil {
			t.Fatal("invalid shared registry ignored when condense is unconfigured")
		}
	}
}
