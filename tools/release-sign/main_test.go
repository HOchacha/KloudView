package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := command(args, &out)
	return out.String(), err
}

func mustRun(t *testing.T, args ...string) string {
	t.Helper()
	out, err := run(t, args...)
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return out
}

// The vector published in docs/contracts/agent-server.json. The agent reads
// the same file. The two are separate programs that cannot import each other,
// so the vector is the only thing that keeps them signing and verifying the
// same bytes.
func vector(t *testing.T) map[string]any {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		data, err := os.ReadFile(filepath.Join(dir, "docs", "contracts", "agent-server.json"))
		if err == nil {
			var contract struct {
				ReleaseSignature map[string]any `json:"releaseSignature"`
			}
			if err := json.Unmarshal(data, &contract); err != nil {
				t.Fatal(err)
			}
			return contract.ReleaseSignature
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("docs/contracts/agent-server.json not found")
		}
		dir = parent
	}
}

// A seed is the one secret in this scheme. A file anyone on the machine can
// read is not a secret, and a keygen that overwrites one destroys the key
// every already-signed release was verified against.
func TestKeygenWritesAnOwnerOnlyFileAndNeverOverwritesOne(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key1.seed")
	out := mustRun(t, "keygen", "-out", path)
	if !strings.Contains(out, "public key") {
		t.Fatalf("keygen printed %q, want the public key to paste into keys.go", out)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("mode = %o, want 600", perm)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "keygen", "-out", path); err == nil {
		t.Error("keygen overwrote an existing key")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Error("the existing key was changed")
	}
}

func TestSignAndVerifyRoundTrip(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "key.seed")
	binary := filepath.Join(dir, "kloudview-agent-linux-amd64")
	signature := binary + ".sig"
	if err := os.WriteFile(binary, []byte("a build"), 0o755); err != nil {
		t.Fatal(err)
	}
	keygen := mustRun(t, "keygen", "-out", key)
	public := publicKeyFrom(t, keygen)

	mustRun(t, "sign", "-key", key, "-version", "v1.2.3", "-arch", "amd64", "-binary", binary, "-out", signature)
	mustRun(t, "verify", "-pubkey", public, "-version", "v1.2.3", "-arch", "amd64", "-binary", binary, "-sig", signature)

	// Exactly what the server publishes: base64 on one line.
	raw, err := os.ReadFile(signature)
	if err != nil {
		t.Fatal(err)
	}
	if text := string(raw); strings.Count(text, "\n") != 1 || !strings.HasSuffix(text, "\n") {
		t.Errorf("signature file = %q, want one base64 line", text)
	}
}

// Signing the same build twice must give the same bytes, or a reviewer cannot
// check a published signature against one they produced themselves.
func TestSigningIsDeterministic(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "key.seed")
	binary := filepath.Join(dir, "build")
	if err := os.WriteFile(binary, []byte("a build"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "keygen", "-out", key)
	first := filepath.Join(dir, "a.sig")
	second := filepath.Join(dir, "b.sig")
	mustRun(t, "sign", "-key", key, "-version", "v1.2.3", "-arch", "amd64", "-binary", binary, "-out", first)
	mustRun(t, "sign", "-key", key, "-version", "v1.2.3", "-arch", "amd64", "-binary", binary, "-out", second)
	a, _ := os.ReadFile(first)
	b, _ := os.ReadFile(second)
	if !bytes.Equal(a, b) {
		t.Fatalf("two signatures of one build differ: %q and %q", a, b)
	}
}

// The tool and the agent sign the same bytes, proved against the published
// vector rather than against each other.
func TestTheGoldenVectorIsReproduced(t *testing.T) {
	published := vector(t)
	dir := t.TempDir()
	key := filepath.Join(dir, "test.seed")
	if err := os.WriteFile(key, []byte(published["seed"].(string)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "build")
	if err := os.WriteFile(binary, []byte(published["binary"].(string)), 0o755); err != nil {
		t.Fatal(err)
	}
	signature := filepath.Join(dir, "build.sig")
	mustRun(t, "sign", "-key", key,
		"-version", published["version"].(string),
		"-os", published["os"].(string),
		"-arch", published["arch"].(string),
		"-binary", binary, "-out", signature)
	got, err := os.ReadFile(signature)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != published["signature"].(string) {
		t.Fatalf("signature = %q, want the published vector %q", strings.TrimSpace(string(got)), published["signature"])
	}
	mustRun(t, "verify", "-pubkey", published["publicKey"].(string),
		"-version", published["version"].(string),
		"-os", published["os"].(string),
		"-arch", published["arch"].(string),
		"-binary", binary, "-sig", signature)
}

// What a customer runs offline. Each field is covered by the signature, so
// verifying a build against the wrong claim has to fail rather than pass
// quietly.
func TestVerifyRefusesAnyMismatch(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "key.seed")
	binary := filepath.Join(dir, "build")
	signature := filepath.Join(dir, "build.sig")
	if err := os.WriteFile(binary, []byte("a build"), 0o755); err != nil {
		t.Fatal(err)
	}
	public := publicKeyFrom(t, mustRun(t, "keygen", "-out", key))
	mustRun(t, "sign", "-key", key, "-version", "v1.2.3", "-arch", "amd64", "-binary", binary, "-out", signature)

	other := filepath.Join(dir, "other")
	if err := os.WriteFile(other, []byte("another build"), 0o755); err != nil {
		t.Fatal(err)
	}
	otherKey := filepath.Join(dir, "other.seed")
	otherPublic := publicKeyFrom(t, mustRun(t, "keygen", "-out", otherKey))

	cases := map[string][]string{
		"tampered binary": {"verify", "-pubkey", public, "-version", "v1.2.3", "-arch", "amd64", "-binary", other, "-sig", signature},
		"wrong version":   {"verify", "-pubkey", public, "-version", "v1.2.4", "-arch", "amd64", "-binary", binary, "-sig", signature},
		"wrong arch":      {"verify", "-pubkey", public, "-version", "v1.2.3", "-arch", "arm64", "-binary", binary, "-sig", signature},
		"wrong key":       {"verify", "-pubkey", otherPublic, "-version", "v1.2.3", "-arch", "amd64", "-binary", binary, "-sig", signature},
		"no key at all":   {"verify", "-version", "v1.2.3", "-arch", "amd64", "-binary", binary, "-sig", signature},
	}
	for name, args := range cases {
		if out, err := run(t, args...); err == nil {
			t.Errorf("%s: verify passed\n%s", name, out)
		}
	}
}

// -keys reads the agent's committed key list, so an operator verifies against
// what the fleet actually trusts rather than against a key they were handed
// with the release.
func TestVerifyReadsTheAgentsCommittedKeys(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "key.seed")
	binary := filepath.Join(dir, "build")
	signature := filepath.Join(dir, "build.sig")
	if err := os.WriteFile(binary, []byte("a build"), 0o755); err != nil {
		t.Fatal(err)
	}
	public := publicKeyFrom(t, mustRun(t, "keygen", "-out", key))
	mustRun(t, "sign", "-key", key, "-version", "v1.2.3", "-arch", "amd64", "-binary", binary, "-out", signature)

	keysFile := filepath.Join(dir, "keys.go")
	source := "package selfupdate\n\n// Never paste the key the tests use.\nvar releaseKeys = []string{\n\t\"" +
		public + "\", // key1 (active)\n}\n"
	if err := os.WriteFile(keysFile, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "verify", "-keys", keysFile, "-version", "v1.2.3", "-arch", "amd64", "-binary", binary, "-sig", signature)

	// A commented-out key is not a trusted key.
	commented := filepath.Join(dir, "commented.go")
	if err := os.WriteFile(commented, []byte("package selfupdate\n\nvar releaseKeys = []string{\n\t// \""+public+"\",\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, "verify", "-keys", commented, "-version", "v1.2.3", "-arch", "amd64", "-binary", binary, "-sig", signature); err == nil {
		t.Errorf("a commented-out key was trusted\n%s", out)
	}
}

// The state this repository ships in. An operator pointing verify at it must
// be told there is no key to verify against, not handed a pass.
func TestVerifyingAgainstTheShippedKeyListSaysThereIsNoKey(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "key.seed")
	binary := filepath.Join(dir, "build")
	signature := filepath.Join(dir, "build.sig")
	if err := os.WriteFile(binary, []byte("a build"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "keygen", "-out", key)
	mustRun(t, "sign", "-key", key, "-version", "v1.2.3", "-arch", "amd64", "-binary", binary, "-out", signature)

	committed := filepath.Join(repoRoot(t), "apps", "agent", "internal", "selfupdate", "keys.go")
	out, err := run(t, "verify", "-keys", committed, "-version", "v1.2.3", "-arch", "amd64", "-binary", binary, "-sig", signature)
	if err == nil {
		t.Fatalf("verify passed against a key list with no keys in it\n%s", out)
	}
	if !strings.Contains(err.Error(), "no release key") {
		t.Errorf("error = %v, want it to say there is no release key", err)
	}
}

// The seed may come from the environment so a CI run never writes it to disk.
func TestTheKeyCanComeFromTheEnvironment(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "key.seed")
	binary := filepath.Join(dir, "build")
	if err := os.WriteFile(binary, []byte("a build"), 0o755); err != nil {
		t.Fatal(err)
	}
	public := publicKeyFrom(t, mustRun(t, "keygen", "-out", key))
	seed, err := os.ReadFile(key)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("KV_TEST_RELEASE_KEY", string(seed))
	signature := filepath.Join(dir, "build.sig")
	mustRun(t, "sign", "-key-env", "KV_TEST_RELEASE_KEY", "-version", "v1.2.3", "-arch", "amd64", "-binary", binary, "-out", signature)
	mustRun(t, "verify", "-pubkey", public, "-version", "v1.2.3", "-arch", "amd64", "-binary", binary, "-sig", signature)

	t.Setenv("KV_TEST_RELEASE_KEY", "")
	if _, err := run(t, "sign", "-key-env", "KV_TEST_RELEASE_KEY", "-version", "v1.2.3", "-arch", "amd64", "-binary", binary, "-out", filepath.Join(dir, "x.sig")); err == nil {
		t.Error("signing succeeded with an empty key in the environment")
	}
}

// A version the agent cannot parse is a version it will never install, so the
// tool refuses to produce a signature nobody can use.
func TestSignRefusesAVersionTheAgentWouldNotAccept(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "key.seed")
	binary := filepath.Join(dir, "build")
	if err := os.WriteFile(binary, []byte("a build"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "keygen", "-out", key)
	for _, version := range []string{"1.2.3", "v1.2", "v1.2.3-rc1", "v01.2.3", "latest", "v0.0.0-dryrun.abc1234"} {
		args := []string{"sign", "-key", key, "-version", version, "-arch", "amd64", "-binary", binary, "-out", filepath.Join(dir, "x.sig")}
		if out, err := run(t, args...); err == nil {
			t.Errorf("version %q was signed\n%s", version, out)
		}
	}
}

func publicKeyFrom(t *testing.T, keygenOutput string) string {
	t.Helper()
	for _, line := range strings.Split(keygenOutput, "\n") {
		if _, value, found := strings.Cut(line, "public key:"); found {
			return strings.TrimSpace(value)
		}
	}
	t.Fatalf("no public key in %q", keygenOutput)
	return ""
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "docs", "contracts", "agent-server.json")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("repository root not found")
		}
		dir = parent
	}
}
