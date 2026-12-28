package app

import (
	"crypto/hpke"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/HaikeiLabs/kei-connector-runtime/seal"
	"github.com/google/uuid"
)

type transcriptKeyChallenge struct {
	Enc        string `json:"enc"`
	Ciphertext string `json:"ciphertext"`
}

// runTranscriptKeyCreate generates a kei-seal hybrid recipient key and proves
// possession before treating it as active. The private bytes are written only
// to an owner-readable local file; they are never sent to the catalog or stdout.
func runTranscriptKeyCreate(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("audit keys", "create", "Create a post-quantum transcript recipient key", stdout, stderr)
	purpose := lc.fs.String("purpose", "transcript", "key purpose (must be transcript)")
	privateOut := lc.fs.String("private-key-out", "", "private key output path (created mode 0600)")
	name := lc.fs.String("name", "", "display name for the transcript key")
	if rc, ok := parseLeaf(lc, args); !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "audit keys create --purpose transcript accepts no positional arguments")
		return 2
	}
	if *purpose != "transcript" {
		fmt.Fprintln(stderr, "audit keys create --purpose must be transcript")
		return 2
	}
	path := strings.TrimSpace(*privateOut)
	if path == "" {
		configDir, err := os.UserConfigDir()
		if err != nil {
			fmt.Fprintf(stderr, "audit keys create: resolve config directory: %v\n", err)
			return 1
		}
		path = filepath.Join(configDir, "kei", "transcript-recipient-"+uuid.NewString()+".key")
	}
	if _, err := os.Stat(path); err == nil {
		fmt.Fprintf(stderr, "private key file %q already exists; choose another path\n", path)
		return 2
	}
	publicRaw, privateRaw, err := seal.GenerateRecipientKey()
	if err != nil {
		fmt.Fprintf(stderr, "audit keys create: generate PQ recipient: %v\n", err)
		return 1
	}
	publicKey, err := seal.EncodeRecipientPublicKey(publicRaw)
	if err != nil {
		fmt.Fprintf(stderr, "audit keys create: encode PQ recipient: %v\n", err)
		return 1
	}
	session, ok := openAPISession("audit keys create", stderr, client, store)
	if !ok {
		return 1
	}
	body := map[string]string{"public_key": publicKey, "purpose": "transcript", "display_name": strings.TrimSpace(*name)}
	_, payload, err := session.do(http.MethodPost, "/api/v1/organizations/"+url.PathEscape(session.orgID)+"/audit-encryption-keys", nil, body)
	if err != nil {
		return transcriptFailed("audit keys create", err, stderr)
	}
	var created struct {
		KeyID     string                  `json:"key_id"`
		State     string                  `json:"state"`
		PublicKey string                  `json:"public_key"`
		Challenge *transcriptKeyChallenge `json:"challenge"`
	}
	if err := json.Unmarshal(payload, &created); err != nil {
		fmt.Fprintf(stderr, "audit keys create: decode response: %v\n", err)
		return 1
	}
	if created.KeyID == "" || created.Challenge == nil {
		fmt.Fprintln(stderr, "audit keys create: catalog did not return a proof challenge; key remains unusable")
		return 1
	}
	if created.PublicKey != "" && created.PublicKey != publicKey {
		fmt.Fprintln(stderr, "audit keys create: catalog returned a different public key")
		return 1
	}
	enc, err := base64.StdEncoding.Strict().DecodeString(created.Challenge.Enc)
	if err != nil {
		fmt.Fprintln(stderr, "audit keys create: invalid challenge encapsulation")
		return 1
	}
	ciphertext, err := base64.StdEncoding.Strict().DecodeString(created.Challenge.Ciphertext)
	if err != nil {
		fmt.Fprintln(stderr, "audit keys create: invalid challenge ciphertext")
		return 1
	}
	private, err := hpke.MLKEM768P256().NewPrivateKey(privateRaw)
	if err != nil {
		fmt.Fprintf(stderr, "audit keys create: parse private key: %v\n", err)
		return 1
	}
	recipient, err := hpke.NewRecipient(enc, private, hpke.HKDFSHA256(), hpke.AES256GCM(), []byte("kei-seal/v1|"+created.KeyID+"|proof-of-possession"))
	if err != nil {
		fmt.Fprintf(stderr, "audit keys create: open proof challenge: %v\n", err)
		return 1
	}
	proof, err := recipient.Open(nil, ciphertext)
	if err != nil || len(proof) != 32 {
		fmt.Fprintf(stderr, "audit keys create: proof challenge could not be opened; key remains pending (error: %v, proof length: %d)\n", err, len(proof))
		return 1
	}
	proofB64 := base64.StdEncoding.EncodeToString(proof)
	_, verifiedPayload, err := session.do(http.MethodPost, "/api/v1/organizations/"+url.PathEscape(session.orgID)+"/audit-encryption-keys/"+url.PathEscape(created.KeyID)+":verify", nil, map[string]string{"challenge_response": proofB64})
	if err != nil {
		return transcriptFailed("audit keys create proof", err, stderr)
	}
	var active struct {
		KeyID string `json:"key_id"`
		State string `json:"state"`
	}
	if err := json.Unmarshal(verifiedPayload, &active); err != nil || active.KeyID != created.KeyID || !strings.EqualFold(active.State, "active") {
		fmt.Fprintf(stderr, "audit keys create: proof did not activate the key (state %q); private key was not saved\n", active.State)
		return 1
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		fmt.Fprintf(stderr, "audit keys create: create private-key directory: %v\n", err)
		return 1
	}
	if err := os.WriteFile(path, privateRaw, 0o600); err != nil {
		fmt.Fprintf(stderr, "audit keys create: write private key: %v\n", err)
		return 1
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = os.Remove(path)
		fmt.Fprintf(stderr, "audit keys create: secure private key: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "key_id: %s\nstate: ACTIVE\npublic_key: %s\nprivate_key_file: %s\n", terminalSafe(created.KeyID), terminalSafe(publicKey), terminalSafe(path))
	fmt.Fprintln(stderr, "Move this private key file into your customer-controlled secret manager and remove the local copy after verifying the stored copy.")
	return 0
}
