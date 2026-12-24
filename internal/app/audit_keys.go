package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"filippo.io/age"
	"golang.org/x/term"
)

type auditEncryptionKey struct {
	Name        string     `json:"name"`
	KeyID       string     `json:"key_id"`
	PublicKey   string     `json:"public_key"`
	DisplayName string     `json:"display_name,omitempty"`
	State       string     `json:"state"`
	Kind        string     `json:"kind"`
	CreateTime  *time.Time `json:"create_time,omitempty"`
	DisableTime *time.Time `json:"disable_time,omitempty"`
}

type createAuditKeyRequest struct {
	DisplayName string `json:"display_name,omitempty"`
	PublicKey   string `json:"public_key"`
}

type auditKeyListResponse struct {
	Keys          []auditEncryptionKey `json:"audit_encryption_keys"`
	NextPageToken string               `json:"next_page_token"`
}

func defaultIdentityPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "kei", "audit-identity.txt"), nil
}

// rotationWarning is printed when the user creates or disables a key while
// other active keys exist, to clarify that only future records are affected.
// See ADR-030 (https://github.com/HaikeiLabs/kei/blob/main/docs/adr/030-audit-args-encryption.md) and HAI-348.
const rotationWarning = "Only future audit records will use the new key. Past records stay encrypted to previous keys; keep those private keys to read them."

// confirmRotation prints rotationWarning and prompts for y/N confirmation.
// Returns true if the user confirmed (or --yes was set), false if declined.
// When stdin is non-interactive (piped or otherwise not a terminal) and yes is
// false, prints rotationWarning to stderr and returns false.
func confirmRotation(stdin io.Reader, stderr io.Writer, yes bool) bool {
	if yes {
		return true
	}
	fmt.Fprintln(stderr, rotationWarning)
	if file, ok := stdin.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		fmt.Fprint(stderr, "Continue? [y/N] ")
		response, _ := bufio.NewReader(stdin).ReadString('\n')
		response = strings.TrimSpace(response)
		return strings.EqualFold(response, "y") || strings.EqualFold(response, "yes")
	}
	return false
}

// hasActiveKeys checks whether any audit encryption key has state "active"
// for the given organization. A non-OK answer is an error: treating a refusal
// as "no active keys" would skip the rotation warning.
func hasActiveKeys(client *http.Client, baseURL, token, orgID string) (bool, error) {
	target := auditEncryptionKeysURL(baseURL, orgID, "")
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, target, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		return false, &auditStatusError{status: resp.StatusCode, body: body}
	}
	var page auditKeyListResponse
	if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
		return false, err
	}
	for _, k := range page.Keys {
		if k.State == "active" {
			return true, nil
		}
	}
	return false, nil
}

// runAuditCommand dispatches audit subcommands.
// Behavior is specified in ADR-030:
// https://github.com/HaikeiLabs/kei/blob/main/docs/adr/030-audit-args-encryption.md
var auditGroup = commandGroup{
	name: "audit",
	commands: []groupCommand{
		{name: "query", summary: "Search audit records for a workspace"},
		{name: "export", summary: "Export a workspace's audit records"},
		{name: "keys", summary: "Manage audit encryption keys"},
		{name: "decrypt", summary: "Decrypt an audit record"},
	},
}

// usageAuditKeys holds the kei help entries for the kei audit keys
// subcommands in this file.
var usageAuditKeys = []usageEntry{
	registerUsage(usageAreaAudit, 30, "kei audit keys create [--purpose audit_args|transcript] [--identity-out PATH|--private-key-out PATH] [--name NAME] [--force]", "create an audit or transcript encryption recipient"),
	registerUsage(usageAreaAudit, 40, "kei audit keys list", "list audit-args encryption keys"),
	registerUsage(usageAreaAudit, 50, "kei audit keys disable KEY", "disable an audit-args encryption key"),
}

func runAuditCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := auditGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "query":
		return runAuditQueryCommand(rest, stdout, stderr, client, store)
	case "export":
		return runAuditExportCommand(rest, stdout, stderr, client, store)
	case "keys":
		return runAuditKeysCommand(rest, stdout, stderr, stdin, client, store)
	case "decrypt":
		return runAuditDecryptCommand(rest, stdout, stderr, client, store)
	default:
		panic("unexpected subcommand: " + sub)
	}
}

// runAuditKeysCommand dispatches audit keys subcommands.
// Behavior is specified in ADR-030:
// https://github.com/HaikeiLabs/kei/blob/main/docs/adr/030-audit-args-encryption.md
var auditKeysGroup = commandGroup{
	name: "audit keys",
	commands: []groupCommand{
		{name: "create", summary: "Create an audit encryption key"},
		{name: "list", summary: "List audit encryption keys"},
		{name: "disable", summary: "Disable an audit encryption key"},
	},
}

func runAuditKeysCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := auditKeysGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "create":
		for i, arg := range rest {
			if arg == "--purpose" && i+1 < len(rest) && rest[i+1] == "transcript" {
				return runTranscriptKeyCreate(rest, stdout, stderr, client, store)
			}
			if strings.HasPrefix(arg, "--purpose=transcript") {
				return runTranscriptKeyCreate(rest, stdout, stderr, client, store)
			}
		}
		return runAuditKeysCreateCommand(rest, stdout, stderr, stdin, client, store)
	case "list":
		return runAuditKeysListCommand(rest, stdout, stderr, client, store)
	case "disable":
		return runAuditKeysDisableCommand(rest, stdout, stderr, stdin, client, store)
	default:
		panic("unexpected subcommand: " + sub)
	}
}

// runAuditKeysCreateCommand generates an age X25519 key pair, uploads the
// public key to Kei, and writes the private identity file to disk.
// When at least one ACTIVE key already exists (a rotation), it prints
// rotationWarning and requires interactive y/N confirmation. Use --yes to
// skip the prompt in scripts.
// Behavior is specified in ADR-030:
// https://github.com/HaikeiLabs/kei/blob/main/docs/adr/030-audit-args-encryption.md
// See also HAI-348.
func runAuditKeysCreateCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("audit keys", "create", "Create an audit encryption key", stdout, stderr)
	identityOut := lc.fs.String("identity-out", "", "path to write the age identity file (default ~/.config/kei/audit-identity.txt)")
	name := lc.fs.String("name", "", "display name for the key")
	force := lc.fs.Bool("force", false, "overwrite existing identity file")
	yes := yesFlag(lc.fs)
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "audit keys create accepts no positional arguments")
		return 2
	}

	identityPath := *identityOut
	if identityPath == "" {
		var err error
		identityPath, err = defaultIdentityPath()
		if err != nil {
			fmt.Fprintf(stderr, "audit keys create: %v\n", err)
			return 1
		}
	}

	if _, err := os.Stat(identityPath); err == nil && !*force {
		fmt.Fprintf(stderr, "audit keys create: identity file %q already exists; use --force to overwrite\n", identityPath)
		return 2
	}

	identity, err := age.GenerateX25519Identity()
	if err != nil {
		fmt.Fprintf(stderr, "audit keys create: generate key: %v\n", err)
		return 1
	}

	baseURL, token, ok := loadCLIWebTokenAndBaseURL(store, stderr)
	if !ok {
		return 1
	}
	orgID, err := organizationIDFromCLIToken(token)
	if err != nil {
		fmt.Fprintf(stderr, "audit keys create: cannot determine organization; run kei login again\n")
		return 1
	}

	// If at least one active key exists, this is a rotation — warn and confirm.
	active, err := hasActiveKeys(client, baseURL, token, orgID)
	var statusErr *auditStatusError
	if errors.As(err, &statusErr) {
		safeFprintln(stderr, auditHTTPError("audit keys create", statusErr.status, statusErr.body))
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "audit keys create: %v\n", err)
		return 1
	}
	if active && !confirmRotation(stdin, stderr, *yes) {
		return 2
	}

	reqBody := createAuditKeyRequest{PublicKey: identity.Recipient().String()}
	if *name != "" {
		reqBody.DisplayName = *name
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		fmt.Fprintf(stderr, "audit keys create: %v\n", err)
		return 1
	}

	target := auditEncryptionKeysURL(baseURL, orgID, "")
	httpReq, err := http.NewRequestWithContext(context.Background(), http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		fmt.Fprintf(stderr, "audit keys create: %v\n", err)
		return 1
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+token)

	resp, err := client.Do(httpReq)
	if err != nil {
		fmt.Fprintf(stderr, "audit keys create: %v\n", err)
		return 1
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		respBody, _ := io.ReadAll(resp.Body)
		safeFprintln(stderr, auditHTTPError("audit keys create", resp.StatusCode, respBody))
		return 1
	}

	var key auditEncryptionKey
	if err := json.NewDecoder(resp.Body).Decode(&key); err != nil {
		fmt.Fprintf(stderr, "audit keys create: decode response: %v\n", err)
		return 1
	}

	if err := os.MkdirAll(filepath.Dir(identityPath), 0o700); err != nil {
		fmt.Fprintf(stderr, "audit keys create: create directory: %v\n", err)
		return 1
	}
	identityData := fmt.Sprintf("# age identity file for Kei audit decryption\n# key_id: %s\n# If you lose this file, audit records encrypted with this key\n# cannot be decrypted. Keep it private and backed up.\n%s\n", key.KeyID, identity.String())
	if err := os.WriteFile(identityPath, []byte(identityData), 0o600); err != nil {
		fmt.Fprintf(stderr, "audit keys create: write identity: %v\n", err)
		return 1
	}
	if err := os.Chmod(identityPath, 0o600); err != nil {
		fmt.Fprintf(stderr, "audit keys create: set permissions: %v\n", err)
		return 1
	}

	safeFprintf(stdout, "key_id: %s\npublic_key: %s\n", key.KeyID, key.PublicKey)
	return 0
}

// runAuditKeysListCommand lists audit encryption keys for the logged-in organization.
// Behavior is specified in ADR-030:
// https://github.com/HaikeiLabs/kei/blob/main/docs/adr/030-audit-args-encryption.md
func runAuditKeysListCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("audit keys", "list", "List audit encryption keys", stdout, stderr)
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "audit keys list takes no positional arguments")
		return 2
	}

	baseURL, token, ok := loadCLIWebTokenAndBaseURL(store, stderr)
	if !ok {
		return 1
	}
	orgID, err := organizationIDFromCLIToken(token)
	if err != nil {
		fmt.Fprintf(stderr, "audit keys list: cannot determine organization; run kei login again\n")
		return 1
	}

	target := auditEncryptionKeysURL(baseURL, orgID, "")
	httpReq, err := http.NewRequestWithContext(context.Background(), http.MethodGet, target, nil)
	if err != nil {
		fmt.Fprintf(stderr, "audit keys list: %v\n", err)
		return 1
	}
	httpReq.Header.Set("Authorization", "Bearer "+token)

	resp, err := client.Do(httpReq)
	if err != nil {
		fmt.Fprintf(stderr, "audit keys list: %v\n", err)
		return 1
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		safeFprintln(stderr, auditHTTPError("audit keys list", resp.StatusCode, respBody))
		return 1
	}

	var page auditKeyListResponse
	if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
		fmt.Fprintf(stderr, "audit keys list: decode response: %v\n", err)
		return 1
	}

	if len(page.Keys) == 0 {
		fmt.Fprintln(stdout, "No audit encryption keys found.")
		return 0
	}

	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "KEY ID\tPUBLIC KEY\tNAME\tSTATE\tKIND\tCREATED")
	for _, k := range page.Keys {
		created := "-"
		if k.CreateTime != nil {
			created = k.CreateTime.Format(time.RFC3339)
		}
		displayName := k.DisplayName
		if displayName == "" {
			displayName = k.Name
		}
		safeFprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", k.KeyID, k.PublicKey, displayName, k.State, k.Kind, created)
	}
	_ = tw.Flush()
	return 0
}

// runAuditKeysDisableCommand disables an audit encryption key so new records
// no longer use it. Previously encrypted records remain decryptable with the
// corresponding private identity. It prints rotationWarning and requires
// interactive y/N confirmation; use --yes to skip the prompt in scripts.
// Behavior is specified in ADR-030:
// https://github.com/HaikeiLabs/kei/blob/main/docs/adr/030-audit-args-encryption.md
// See also HAI-348.
func runAuditKeysDisableCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("audit keys", "disable", "Disable an audit encryption key", stdout, stderr).WithArgs("KEY_ID")
	yes := yesFlag(lc.fs)
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 1 {
		fmt.Fprintln(stderr, "audit keys disable requires exactly one argument: the key ID to disable")
		return 2
	}
	keyID := lc.fs.Arg(0)

	if !confirmRotation(stdin, stderr, *yes) {
		return 2
	}

	baseURL, token, ok := loadCLIWebTokenAndBaseURL(store, stderr)
	if !ok {
		return 1
	}
	orgID, err := organizationIDFromCLIToken(token)
	if err != nil {
		fmt.Fprintf(stderr, "audit keys disable: cannot determine organization; run kei login again\n")
		return 1
	}

	target := auditEncryptionKeysURL(baseURL, orgID, "/"+url.PathEscape(keyID)+":disable")
	httpReq, err := http.NewRequestWithContext(context.Background(), http.MethodPost, target, nil)
	if err != nil {
		fmt.Fprintf(stderr, "audit keys disable: %v\n", err)
		return 1
	}
	httpReq.Header.Set("Authorization", "Bearer "+token)

	resp, err := client.Do(httpReq)
	if err != nil {
		fmt.Fprintf(stderr, "audit keys disable: %v\n", err)
		return 1
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		safeFprintln(stderr, auditHTTPError("audit keys disable", resp.StatusCode, respBody))
		return 1
	}

	var key auditEncryptionKey
	if err := json.NewDecoder(resp.Body).Decode(&key); err != nil {
		fmt.Fprintf(stderr, "audit keys disable: decode response: %v\n", err)
		return 1
	}

	fmt.Fprintf(stdout, "Audit encryption key %q disabled.\n", keyID)
	return 0
}
