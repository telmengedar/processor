package boot

import (
	"fmt"

	"github.com/telmengedar/processor/internal/openaiprofile"
)

func loadOpenAIProfile(lookup lookupFunc, name, protocolName, urlName, keyName string) (*openaiprofile.Profile, error) {
	raw, exists := lookup(name)
	if !exists {
		return nil, nil
	}
	invalid := fmt.Errorf("%s is invalid or conflicts with model configuration", name)
	p, err := openaiprofile.Parse(raw)
	if err != nil {
		return nil, invalid
	}
	protocol, present := lookup(protocolName)
	if present && protocol != ProtocolOpenAICompat {
		return nil, invalid
	}
	endpoint, _ := lookup(urlName)
	key, _ := lookup(keyName)
	if p.Validate(endpoint, key) != nil {
		return nil, invalid
	}
	return p, nil
}
