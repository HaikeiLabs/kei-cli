package app

import (
	"bytes"
	"crypto/hpke"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HaikeiLabs/kei-connector-runtime/seal"
)

func TestTranscriptKeyCreateProvesPossessionAndStoresPrivateKeyLocally(t *testing.T) {
	keyID := "transcript-key-1"
	var publicKey string
	server, store := transcriptTestConsole(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/organizations/org-1/audit-encryption-keys" && r.URL.Path != "/api/v1/organizations/org-1/audit-encryption-keys/"+keyID+":verify" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/audit-encryption-keys") {
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["purpose"] != "transcript" {
				t.Errorf("purpose = %q", body["purpose"])
			}
			publicKey = body["public_key"]
			recipient, err := seal.ParseRecipientPublicKey(keyID, publicKey)
			if err != nil {
				t.Fatalf("catalog rejected non-PQ recipient: %v", err)
			}
			enc, sender, err := hpke.NewSender(recipient.Key, hpke.HKDFSHA256(), hpke.AES256GCM(), []byte("kei-seal/v1|"+keyID+"|proof-of-possession"))
			if err != nil {
				t.Fatal(err)
			}
			proof := bytes.Repeat([]byte{7}, 32)
			ciphertext, err := sender.Seal(nil, proof)
			if err != nil {
				t.Fatal(err)
			}
			challenge, _ := json.Marshal(map[string]any{"enc": base64.StdEncoding.EncodeToString(enc), "ciphertext": base64.StdEncoding.EncodeToString(ciphertext)})
			_, _ = w.Write([]byte(`{"key_id":"` + keyID + `","state":"PENDING_VERIFICATION","public_key":"` + publicKey + `","challenge":` + string(challenge) + `}`))
			return
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":verify") {
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			proof, err := base64.StdEncoding.DecodeString(body["challenge_response"])
			if err != nil || len(proof) != 32 {
				t.Errorf("challenge response malformed: %q", body["challenge_response"])
			}
			_, _ = w.Write([]byte(`{"key_id":"` + keyID + `","state":"ACTIVE"}`))
			return
		}
		t.Errorf("unexpected method %s", r.Method)
	})
	path := filepath.Join(t.TempDir(), "private.key")
	var stdout, stderr bytes.Buffer
	args := []string{"--purpose", "transcript", "--private-key-out", path}
	if code := runTranscriptKeyCreate(args, &stdout, &stderr, server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("private key mode = %o", info.Mode().Perm())
	}
	if info.Size() == 0 || strings.Contains(stdout.String(), string(mustReadFile(t, path))) {
		t.Fatal("private key was empty or printed to stdout")
	}
	if !strings.Contains(stdout.String(), "state: ACTIVE") || !strings.Contains(stdout.String(), keyID) {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestTranscriptKeyCreateWrongProofRemainsPending(t *testing.T) {
	const keyID = "pending-key"
	server, store := transcriptTestConsole(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/audit-encryption-keys") {
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			recipient, err := seal.ParseRecipientPublicKey(keyID, body["public_key"])
			if err != nil {
				t.Fatal(err)
			}
			enc, sender, err := hpke.NewSender(recipient.Key, hpke.HKDFSHA256(), hpke.AES256GCM(), []byte("kei-seal/v1|"+keyID+"|proof-of-possession"))
			if err != nil {
				t.Fatal(err)
			}
			ciphertext, err := sender.Seal(nil, bytes.Repeat([]byte{9}, 32))
			if err != nil {
				t.Fatal(err)
			}
			challenge, _ := json.Marshal(map[string]string{"enc": base64.StdEncoding.EncodeToString(enc), "ciphertext": base64.StdEncoding.EncodeToString(ciphertext)})
			_, _ = w.Write([]byte(`{"key_id":"` + keyID + `","state":"PENDING_VERIFICATION","challenge":` + string(challenge) + `}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, ":verify") {
			// The catalog rejects the submitted proof; its pending row remains unusable.
			http.Error(w, `{"error":{"code":400,"message":"transcript recipient proof is invalid"}}`, http.StatusBadRequest)
			return
		}
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
	})
	path := filepath.Join(t.TempDir(), "pending.key")
	var stdout, stderr bytes.Buffer
	code := runTranscriptKeyCreate([]string{"--private-key-out", path}, &stdout, &stderr, server.Client(), store)
	if code != 1 || !strings.Contains(stderr.String(), "proof") {
		t.Fatalf("exit=%d stderr=%q", code, stderr.String())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("private key file exists for unverified key: %v", err)
	}
}

func TestTranscriptKeyCreateRefusesNonPQKey(t *testing.T) {
	server, store := transcriptTestConsole(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"code":400,"message":"recipient key must be post-quantum","details":[{"reason":"RECIPIENT_NOT_PQ"}]}}`, http.StatusBadRequest)
	})
	path := filepath.Join(t.TempDir(), "private.key")
	var stdout, stderr bytes.Buffer
	code := runTranscriptKeyCreate([]string{"--private-key-out", path}, &stdout, &stderr, server.Client(), store)
	if code != 1 || !strings.Contains(stderr.String(), "post-quantum") {
		t.Fatalf("exit=%d stderr=%q", code, stderr.String())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("private key file exists after rejected key: %v", err)
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
