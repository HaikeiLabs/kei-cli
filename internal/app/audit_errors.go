package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// auditEncryptionKeysURL is the org's audit-encryption-keys AIP collection,
// or an item or custom method below it when suffix is given ("/{id}",
// "/{id}:disable"). The console lets the CLI bearer reach only this
// kebab-case spelling; any other path answers 401 for want of a browser
// session, which the CLI used to report as "not logged in".
func auditEncryptionKeysURL(baseURL, orgID, suffix string) string {
	return baseURL + "/api/v1/organizations/" + url.PathEscape(orgID) + "/audit-encryption-keys" + suffix
}

// apiErrorReason returns the google.rpc.ErrorInfo reason of an AIP error
// body, or "" when the body carries none.
func apiErrorReason(payload []byte) string {
	var wrapped struct {
		Error struct {
			Details []struct {
				Type   string `json:"@type"`
				Reason string `json:"reason"`
			} `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal(payload, &wrapped) != nil {
		return ""
	}
	for _, d := range wrapped.Error.Details {
		if strings.HasSuffix(d.Type, "google.rpc.ErrorInfo") {
			return d.Reason
		}
	}
	return ""
}

// auditHTTPError describes a non-2xx answer from an audit route. Only a
// rejected CLI token sends the operator back to kei login; every other answer
// names the server's reason and status, so a refusal that has nothing to do
// with the login (a wrong route, a missing role) is not misreported.
func auditHTTPError(command string, status int, payload []byte) string {
	reason := apiErrorReason(payload)
	switch {
	case status == http.StatusUnauthorized && reason == "INVALID_CLI_TOKEN":
		return fmt.Sprintf("%s: your kei login is expired or invalid for this host (HTTP 401); run kei login again", command)
	case status == http.StatusForbidden && reason == "ORGANIZATION_ADMINISTRATOR_ROLE_IS_REQUIRED":
		return fmt.Sprintf("%s: an organization owner or admin role is required (HTTP 403); ask an owner or admin to run it", command)
	}
	return fmt.Sprintf("%s: server refused the request (HTTP %d): %s", command, status, apiErrorMessage(payload))
}

// auditStatusError carries a non-OK answer up to the command that reports it.
type auditStatusError struct {
	status int
	body   []byte
}

func (e *auditStatusError) Error() string {
	return fmt.Sprintf("server refused the request (HTTP %d): %s", e.status, apiErrorMessage(e.body))
}
