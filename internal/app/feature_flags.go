package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

// featureFlagClient reads the catalog's complete, organization-evaluated flag
// map. It intentionally does not cache: flag changes must affect the next CLI
// command, and a missing key is disabled rather than implicitly enabled.
type featureFlagClient struct{ session *apiSession }

func (c featureFlagClient) evaluate() (map[string]bool, error) {
	path := "/api/v1/organizations/" + url.PathEscape(c.session.orgID) + "/feature-flags"
	_, payload, err := c.session.do(http.MethodGet, path, nil, nil)
	if err != nil {
		return nil, err
	}
	var response struct {
		Flags map[string]bool `json:"flags"`
	}
	if err := json.Unmarshal(payload, &response); err != nil {
		return nil, fmt.Errorf("decode feature flags: %w", err)
	}
	if response.Flags == nil {
		return nil, fmt.Errorf("decode feature flags: missing flags map")
	}
	return response.Flags, nil
}

func (c featureFlagClient) enabled(key string) (bool, error) {
	flags, err := c.evaluate()
	if err != nil {
		return false, err
	}
	return flags[key], nil
}
