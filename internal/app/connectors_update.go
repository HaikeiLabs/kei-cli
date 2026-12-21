package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/HaikeiLabs/kei-connector-contracts/contract"
)

type connectorCapabilityState struct {
	ID           string            `json:"id"`
	Provider     contract.Provider `json:"provider"`
	Capabilities []json.RawMessage `json:"capabilities"`
}

type connectorCapabilityName struct {
	Name string `json:"name"`
}

type connectorCapabilitiesResult struct {
	ID           string   `json:"id"`
	Capabilities []string `json:"capabilities"`
}

// usageConnectorsUpdate is the kei help entry for kei connectors update.
var usageConnectorsUpdate = registerUsage(usageAreaConnectors, 30, "kei connectors update CONNECTOR --workspace WORKSPACE [--capabilities A,B|--add-capabilities A,B|--remove-capabilities A,B] --yes", "change declared operations, not policy grants")

func runConnectorsUpdate(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("connectors", "update", "Update declared connector capabilities", stdout, stderr).WithArgs("CONNECTOR")
	workspace := workspaceFlag(lc.fs)
	replace := lc.fs.String("capabilities", "", "replace all declared capabilities (comma-separated names)")
	add := lc.fs.String("add-capabilities", "", "add declared capabilities (comma-separated names)")
	remove := lc.fs.String("remove-capabilities", "", "remove declared capabilities (comma-separated names)")
	yes := yesFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)

	id, rc, ok := parseConnectorLeaf(lc, args)
	if !ok {
		return rc
	}
	ws, ok := requireConnectorWorkspace("update", *workspace, stderr)
	if !ok || !requireConnectorArg("update", id, stderr) {
		return 2
	}
	if *replace != "" && (*add != "" || *remove != "") {
		fmt.Fprintln(stderr, "connectors update: --capabilities cannot be combined with --add-capabilities or --remove-capabilities")
		return 2
	}
	if *replace == "" && *add == "" && *remove == "" {
		fmt.Fprintln(stderr, "connectors update requires --capabilities, --add-capabilities, or --remove-capabilities")
		return 2
	}

	replaceNames, err := parseCapabilityNames(*replace)
	if err != nil {
		fmt.Fprintf(stderr, "connectors update: --capabilities: %v\n", err)
		return 2
	}
	addNames, err := parseCapabilityNames(*add)
	if err != nil {
		fmt.Fprintf(stderr, "connectors update: --add-capabilities: %v\n", err)
		return 2
	}
	removeNames, err := parseCapabilityNames(*remove)
	if err != nil {
		fmt.Fprintf(stderr, "connectors update: --remove-capabilities: %v\n", err)
		return 2
	}
	if (*replace != "" && len(replaceNames) == 0) || (*add != "" && len(addNames) == 0) || (*remove != "" && len(removeNames) == 0) {
		fmt.Fprintln(stderr, "connectors update: capability lists must contain at least one name")
		return 2
	}
	for _, name := range addNames {
		if slices.Contains(removeNames, name) {
			fmt.Fprintf(stderr, "connectors update: capability %q cannot be both added and removed\n", name)
			return 2
		}
	}

	session, ok := openConnectorSession("update", ws, stderr, client, store)
	if !ok {
		return 1
	}
	if id, ok = resolveConnectorArg("update", session, id, stderr); !ok {
		return 1
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "connectors update: %v\n", err)
		return 1
	}
	payload, err := session.do(http.MethodGet, "/"+url.PathEscape(id), nil)
	if err != nil {
		return fail(err)
	}
	var current connectorCapabilityState
	if err := json.Unmarshal(payload, &current); err != nil {
		return fail(fmt.Errorf("decode connector: %w", err))
	}
	if current.ID != id {
		return fail(errors.New("connector response ID does not match the requested connector"))
	}

	currentNames, err := connectorCapabilityNames(current.Capabilities)
	if err != nil {
		return fail(fmt.Errorf("decode current capabilities: %w", err))
	}
	desired, err := buildUpdatedCapabilities(session, current, currentNames, replaceNames, addNames, removeNames)
	if err != nil {
		return fail(err)
	}
	desiredNames, err := connectorCapabilityNames(desired)
	if err != nil {
		return fail(fmt.Errorf("build updated capabilities: %w", err))
	}
	if len(desired) == 0 {
		fmt.Fprintln(stderr, "connectors update: a connector must retain at least one declared capability")
		return 2
	}
	if sameCapabilities(current.Capabilities, desired) {
		fmt.Fprintf(stdout, "Connector %s already has the requested declared capabilities.\n", id)
		return 0
	}

	added, removed := capabilityDifference(currentNames, desiredNames)
	if !*yes {
		fmt.Fprintf(stderr, "connectors update would add [%s] and remove [%s] from the declared executable surface; pass --yes to confirm\n", strings.Join(added, ", "), strings.Join(removed, ", "))
		return 2
	}

	body := struct {
		Capabilities []json.RawMessage `json:"capabilities"`
	}{Capabilities: desired}
	query := url.Values{"update_mask": {"capabilities"}}
	if _, err := session.doPathWithQuery(http.MethodPatch, "/api/v1/data-connectors/"+url.PathEscape(id), query, body); err != nil {
		return fail(err)
	}

	if *jsonOutput {
		_ = json.NewEncoder(stdout).Encode(connectorCapabilitiesResult{ID: id, Capabilities: desiredNames})
		return 0
	}
	fmt.Fprintf(stdout, "Updated declared capabilities for connector %s (%d capabilities). Policies and bindings were not changed.\n", id, len(desiredNames))
	return 0
}

func parseCapabilityNames(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	names := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		name := strings.TrimSpace(part)
		if name == "" {
			return nil, errors.New("capability names must not be empty")
		}
		if _, exists := seen[name]; exists {
			return nil, fmt.Errorf("capability %q is duplicated", name)
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	return names, nil
}

func connectorCapabilityNames(capabilities []json.RawMessage) ([]string, error) {
	names := make([]string, 0, len(capabilities))
	for i, raw := range capabilities {
		var capability connectorCapabilityName
		if err := json.Unmarshal(raw, &capability); err != nil {
			return nil, fmt.Errorf("capabilities[%d] is invalid: %w", i, err)
		}
		if capability.Name == "" {
			return nil, fmt.Errorf("capabilities[%d] has no name", i)
		}
		names = append(names, capability.Name)
	}
	return names, nil
}

func buildUpdatedCapabilities(session *connectorSession, current connectorCapabilityState, currentNames, replaceNames, addNames, removeNames []string) ([]json.RawMessage, error) {
	currentByName := make(map[string]json.RawMessage, len(current.Capabilities))
	for i, name := range currentNames {
		if _, exists := currentByName[name]; exists {
			return nil, fmt.Errorf("connector has duplicate declared capability %q; update it in the console", name)
		}
		currentByName[name] = current.Capabilities[i]
	}

	requested := append([]string(nil), replaceNames...)
	if len(replaceNames) == 0 {
		removed := make(map[string]struct{}, len(removeNames))
		for _, name := range removeNames {
			removed[name] = struct{}{}
		}
		for _, name := range currentNames {
			if _, remove := removed[name]; !remove {
				requested = append(requested, name)
			}
		}
		for _, name := range addNames {
			if !slices.Contains(requested, name) {
				requested = append(requested, name)
			}
		}
	}

	needsCatalog := false
	for _, name := range requested {
		if _, exists := currentByName[name]; !exists {
			needsCatalog = true
			break
		}
	}
	var operationCapabilities map[string]json.RawMessage
	if needsCatalog {
		detail, err := session.catalogProvider(current.Provider)
		if err != nil {
			return nil, fmt.Errorf("read operation capabilities for provider %q: %w", current.Provider, err)
		}
		operationCapabilities = make(map[string]json.RawMessage, len(detail.OperationCapabilities))
		for i, raw := range detail.OperationCapabilities {
			var capability connectorCapabilityName
			if err := json.Unmarshal(raw, &capability); err != nil || capability.Name == "" {
				return nil, fmt.Errorf("catalog operation capability %d is invalid", i)
			}
			operationCapabilities[capability.Name] = raw
		}
	}

	desired := make([]json.RawMessage, 0, len(requested))
	for _, name := range requested {
		if raw, exists := currentByName[name]; exists {
			desired = append(desired, raw)
			continue
		}
		raw, exists := operationCapabilities[name]
		if !exists {
			return nil, fmt.Errorf("capability %q is not declared by provider %q; the catalog must expose it as an operation capability", name, current.Provider)
		}
		desired = append(desired, raw)
	}
	return desired, nil
}

func sameCapabilities(left, right []json.RawMessage) bool {
	if len(left) != len(right) {
		return false
	}
	leftNames, err := connectorCapabilityNames(left)
	if err != nil {
		return false
	}
	rightNames, err := connectorCapabilityNames(right)
	if err != nil {
		return false
	}
	return slices.Equal(leftNames, rightNames)
}

func capabilityDifference(before, after []string) (added, removed []string) {
	for _, name := range after {
		if !slices.Contains(before, name) {
			added = append(added, name)
		}
	}
	for _, name := range before {
		if !slices.Contains(after, name) {
			removed = append(removed, name)
		}
	}
	return added, removed
}
