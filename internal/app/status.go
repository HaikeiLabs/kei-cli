package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

type runtimeInstallationStatus struct {
	ID              string         `json:"id"`
	AgentID         string         `json:"agent_id"`
	Platform        string         `json:"platform,omitempty"`
	DisplayName     string         `json:"display_name,omitempty"`
	Ephemeral       bool           `json:"ephemeral"`
	WorkspaceID     string         `json:"workspace_id,omitempty"`
	Status          string         `json:"status"`
	BindingStatus   string         `json:"binding_status"`
	Deployment      map[string]any `json:"deployment,omitempty"`
	RuntimeVersion  *string        `json:"runtime_version,omitempty"`
	LastHeartbeatAt *time.Time     `json:"last_heartbeat_at,omitempty"`
	// OwnerConnections is absent for chat bots, without a credential, and from
	// older servers.
	OwnerConnections *ownerConnections   `json:"owner_connections,omitempty"`
	PolicyBundle     *policyBundleHealth `json:"policy_bundle"`
}

// policyBundleHealth is the approved read-only projection from the shared T51
// health contract. Keep this consumer model aligned with that contract; the
// canonical schema and validation remain owned by the shared contract producer.
type policyBundleHealth struct {
	SchemaVersion  int        `json:"schema_version"`
	State          string     `json:"state"`
	BundleVersion  *int64     `json:"bundle_version"`
	PolicyRevision *int64     `json:"policy_revision"`
	BundleDigest   *string    `json:"bundle_digest"`
	CheckedAt      *time.Time `json:"checked_at"`
	AcceptedAt     *time.Time `json:"accepted_at"`
	ExpiresAt      *time.Time `json:"expires_at"`
	ReasonCode     *string    `json:"reason_code"`
	ReportedAt     *time.Time `json:"reported_at"`
}

// runBotStatusCommand prints installation state and safe deployment metadata.
// The runtime credential is never returned by the status endpoint.
// usageBotStatus is the kei help entry for kei bot status.
var usageBotStatus = registerUsage(usageAreaRuntimes, 120, "kei bot status [NAME|--installation ID]", "show a runtime installation's status")

func runBotStatusCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("bot", "status", "Show bot status: NAME, or the bot this machine is set up with", stdout, stderr).WithArgs("[NAME]")
	sel, code, ok := parseBotSelector(lc, args)
	if !ok {
		return code
	}
	session, ok := openAPISession("bot status", stderr, client, store)
	if !ok {
		return 1
	}
	id, code, ok := sel.find("bot status", session, stderr)
	if !ok {
		return code
	}
	status, err := getRuntimeInstallationStatus(context.Background(), client, session.baseURL, session.token, session.orgID, id)
	if err != nil {
		fmt.Fprintf(stderr, "bot status: %v\n", err)
		return 1
	}
	output := struct {
		*runtimeInstallationStatus
		InstallationID string `json:"installation_id"`
		AgentNextStep  string `json:"agent_next_step,omitempty"`
	}{runtimeInstallationStatus: status, InstallationID: status.ID}
	if status.AgentID == "" {
		output.AgentNextStep = "none yet; run kei bot credential"
	}
	if err := json.NewEncoder(stdout).Encode(output); err != nil {
		fmt.Fprintf(stderr, "bot status: write response: %v\n", err)
		return 1
	}
	return 0
}

func getRuntimeInstallationStatus(ctx context.Context, client *http.Client, baseURL, cliToken, orgID, installationID string) (*runtimeInstallationStatus, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/v1/organizations/"+url.PathEscape(orgID)+"/runtime-installations/"+url.PathEscape(installationID), nil)
	if err != nil {
		return nil, fmt.Errorf("build runtime status request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+cliToken)
	statusCode, body, err := doRequest(client, req, 32<<10) // TODO(HAI-362): explicit oversize error, AIP pagination, request_id on creates
	if err != nil {
		return nil, fmt.Errorf("get runtime status: %w", err)
	}
	if statusCode != http.StatusOK {
		return nil, fmt.Errorf("runtime status returned %d", statusCode)
	}
	var status runtimeInstallationStatus
	if err := json.Unmarshal(body, &status); err != nil {
		return nil, fmt.Errorf("decode runtime status: %w", err)
	}
	if status.ID == "" {
		return nil, errors.New("runtime status response is incomplete")
	}
	return &status, nil
}
