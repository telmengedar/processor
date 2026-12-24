package boot

import (
	"fmt"
	"github.com/telmengedar/processor/internal/process"
	"os"
)

func LoadOperator() (process.OperatorProfile, string, bool, error) {
	raw, present := os.LookupEnv("PROCESSOR_OPERATOR_PROFILE")
	token, hasToken := os.LookupEnv("PROCESSOR_OPERATOR_TOKEN")
	if !present && !hasToken {
		return process.OperatorProfile{}, "", false, nil
	}
	if !present || !hasToken || raw == "" || token == "" {
		return process.OperatorProfile{}, "", false, fmt.Errorf("operator profile and caller credential must both be configured")
	}
	var profile process.OperatorProfile
	if process.DecodeOperatorJSON([]byte(raw), &profile) != nil {
		return profile, "", false, fmt.Errorf("invalid operator profile")
	}
	return profile, token, true, nil
}

// LoadOutboundCredentials reads the outbound credentials; each is empty when none is set.
func LoadOutboundCredentials() process.OutboundCredentials {
	test, _ := lookupEnv("PROCESSOR_OUTBOUND_TEST_TOKEN")
	live, _ := lookupEnv("PROCESSOR_OUTBOUND_REAL_TOKEN")
	approver, _ := lookupEnv("PROCESSOR_OUTBOUND_APPROVER_TOKEN")
	teams, _ := lookupEnv("PROCESSOR_OUTBOUND_TEAMS_TOKEN")
	return process.OutboundCredentials{Test: test, Real: live, Approver: approver, Teams: teams}
}
