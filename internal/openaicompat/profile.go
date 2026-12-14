package openaicompat

import (
	"net/http"

	"github.com/telmengedar/processor/internal/openaiprofile"
)

func (c *Client) WithProfile(p *openaiprofile.Profile) (*Client, error) {
	if p == nil {
		return c, nil
	}
	if err := p.Validate(c.baseURL, c.apiKey); err != nil {
		return nil, err
	}
	copy := *c
	copy.profile = p
	h := *c.client()
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	copy.httpClient = &h
	return &copy, nil
}
