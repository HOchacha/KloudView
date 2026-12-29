package selfupdate

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The golden vector in docs/contracts/agent-server.json. The signing tool
// reads the same file, so the two sides cannot drift apart silently: they are
// separate programs that never import each other.
type goldenVector struct {
	Seed      string `json:"seed"`
	PublicKey string `json:"publicKey"`
	Version   string `json:"version"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	SHA256    string `json:"sha256"`
	Size      int64  `json:"size"`
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
	Binary    string `json:"binary"`
}

func golden(t *testing.T) goldenVector {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		candidate := filepath.Join(dir, "docs", "contracts", "agent-server.json")
		if data, err := os.ReadFile(candidate); err == nil {
			var contract struct {
				ReleaseSignature goldenVector `json:"releaseSignature"`
			}
			if err := json.Unmarshal(data, &contract); err != nil {
				t.Fatal(err)
			}
			return contract.ReleaseSignature
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Fatal("docs/contracts/agent-server.json not found; the release signature contract is unverified")
	return goldenVector{}
}

// trust is a key set built in the test, so no test ever needs a real release
// key and no real key is needed to prove the agent checks signatures.
func trust(t *testing.T, keys ...ed25519.PublicKey) ReleaseKeys {
	t.Helper()
	encoded := make([]string, 0, len(keys))
	for _, key := range keys {
		encoded = append(encoded, base64.StdEncoding.EncodeToString(key))
	}
	parsed, err := ParseKeys(encoded)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

// signedRelease is a build this arch could install, signed by key.
func signedRelease(t *testing.T, key ed25519.PrivateKey, version string, body []byte) Release {
	t.Helper()
	sum := sha256.Sum256(body)
	release := Release{
		Arch:   runtime.GOARCH,
		SHA256: hex.EncodeToString(sum[:]),
		Size:   int64(len(body)),
		URL:    "/api/v1/agent-releases/" + runtime.GOARCH,
	}
	signed, err := payload(version, runtime.GOOS, release.Arch, release.SHA256, release.Size)
	if err != nil {
		t.Fatal(err)
	}
	release.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(key, signed))
	return release
}

func keypair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return public, private
}

// The bytes a release key signs are fixed by docs/contracts/agent-server.json.
// A change to the format that is not a change to that file breaks every
// already-signed release, so the agent is pinned to the published vector.
func TestTheGoldenVectorVerifies(t *testing.T) {
	vector := golden(t)
	seed, err := base64.StdEncoding.DecodeString(vector.Seed)
	if err != nil {
		t.Fatal(err)
	}
	key := ed25519.NewKeyFromSeed(seed)
	public := key.Public().(ed25519.PublicKey)
	if got := base64.StdEncoding.EncodeToString(public); got != vector.PublicKey {
		t.Fatalf("publicKey = %s, want %s", got, vector.PublicKey)
	}

	built, err := payload(vector.Version, vector.OS, vector.Arch, vector.SHA256, vector.Size)
	if err != nil {
		t.Fatal(err)
	}
	if string(built) != vector.Payload {
		t.Fatalf("payload = %q, want %q", built, vector.Payload)
	}
	signature, err := base64.StdEncoding.DecodeString(vector.Signature)
	if err != nil {
		t.Fatal(err)
	}
	if !ed25519.Verify(public, built, signature) {
		t.Fatal("the published signature does not verify over the payload this build rebuilds")
	}
	// The vector describes a real body, so a verifier can be exercised end to
	// end without a binary of its own.
	sum := sha256.Sum256([]byte(vector.Binary))
	if hex.EncodeToString(sum[:]) != vector.SHA256 || int64(len(vector.Binary)) != vector.Size {
		t.Fatalf("binary %q does not match the vector's sha256 and size", vector.Binary)
	}
}

// The test key must never be a key a shipped agent accepts. It is published in
// a docs file that anyone can read, so a build trusting it would install
// anything.
func TestTheTestVectorKeyIsNotTrusted(t *testing.T) {
	vector := golden(t)
	for _, key := range releaseKeys {
		if key == vector.PublicKey {
			t.Fatal("the test vector's public key is embedded in releaseKeys; a production build would install anything signed with a key published in docs/")
		}
	}
	keys, err := EmbeddedKeys()
	if err != nil {
		t.Fatalf("the committed release keys do not parse: %v", err)
	}
	seed, err := base64.StdEncoding.DecodeString(vector.Seed)
	if err != nil {
		t.Fatal(err)
	}
	private := ed25519.NewKeyFromSeed(seed)
	release := signedRelease(t, private, "v9.9.9", []byte("payload"))
	if decision := keys.Plan("1.0.0", "9.9.9", []Release{release}); decision.Install {
		t.Fatal("a build signed with the documented test key was accepted")
	}
}

// A build with no release key cannot check a signature, so it installs nothing
// and says why. This is the state the repository ships in: no production key
// has been generated.
func TestABuildWithNoReleaseKeyRefusesEveryUpdate(t *testing.T) {
	_, private := keypair(t)
	keys, err := EmbeddedKeys()
	if err != nil {
		t.Fatal(err)
	}
	if !keys.Empty() {
		t.Skip("a release key is embedded; this build can check signatures")
	}
	release := signedRelease(t, private, "v1.1.0", []byte("replacement"))
	decision := keys.Plan("1.0.0", "1.1.0", []Release{release})
	if decision.Install {
		t.Fatal("an update was accepted by a build that trusts no key")
	}
	if decision.Refusal != ReasonNoReleaseKey {
		t.Fatalf("refusal = %q, want %q", decision.Refusal, ReasonNoReleaseKey)
	}
}

func TestASignedBuildFromEitherKeyIsInstalled(t *testing.T) {
	active, activeKey := keypair(t)
	standby, standbyKey := keypair(t)
	keys := trust(t, active, standby)
	for name, key := range map[string]ed25519.PrivateKey{"active": activeKey, "standby": standbyKey} {
		release := signedRelease(t, key, "v1.1.0", []byte("replacement"))
		decision := keys.Plan("1.0.0", "1.1.0", []Release{release})
		if !decision.Install {
			t.Fatalf("%s key: refusal = %q, want the build installed", name, decision.Refusal)
		}
		if decision.Release.SHA256 != release.SHA256 {
			t.Fatalf("%s key: release = %+v", name, decision.Release)
		}
	}
}

func TestAnUnknownKeyIsRefused(t *testing.T) {
	active, _ := keypair(t)
	_, attacker := keypair(t)
	release := signedRelease(t, attacker, "v1.1.0", []byte("replacement"))
	decision := trust(t, active).Plan("1.0.0", "1.1.0", []Release{release})
	if decision.Install || decision.Refusal != ReasonBadSignature {
		t.Fatalf("decision = %+v, want a %s refusal", decision, ReasonBadSignature)
	}
}

// Every field the agent rebuilds is covered by the signature. A server that
// edits one after signing is caught, which is the whole point: the digest and
// the size arrive from the same place as the binary.
func TestChangingAnySignedFieldIsRefused(t *testing.T) {
	public, private := keypair(t)
	keys := trust(t, public)
	other := "arm64"
	if runtime.GOARCH == other {
		other = "amd64"
	}
	cases := map[string]struct {
		target string
		edit   func(*Release)
	}{
		"version":  {"1.1.1", nil},
		"arch":     {"1.1.0", func(r *Release) { r.Arch = other }},
		"sha256":   {"1.1.0", func(r *Release) { r.SHA256 = strings.Repeat("0", 64) }},
		"size":     {"1.1.0", func(r *Release) { r.Size = r.Size + 1 }},
		"url only": {"1.1.0", func(r *Release) { r.URL = "http://192.0.2.10/evil" }},
	}
	for name, test := range cases {
		release := signedRelease(t, private, "v1.1.0", []byte("replacement"))
		if test.edit != nil {
			test.edit(&release)
		}
		decision := keys.Plan("1.0.0", test.target, []Release{release})
		switch name {
		case "url only":
			// The URL is not signed: the agent asks its own server for the
			// build and checks what comes back against the signed digest, so
			// where it was fetched from changes nothing.
			if !decision.Install {
				t.Errorf("%s: refusal = %q, want the build installed", name, decision.Refusal)
			}
		case "arch":
			// A build for another machine is simply not this agent's.
			if decision.Install {
				t.Errorf("%s: a build for %s was accepted", name, other)
			}
		default:
			if decision.Install || decision.Refusal != ReasonBadSignature {
				t.Errorf("%s: decision = %+v, want a %s refusal", name, decision, ReasonBadSignature)
			}
		}
	}
}

// A refusal has to name the build it turned down. "A build was refused" with no
// digest leaves an operator unable to say which binary the server was offering.
func TestARefusedBuildIsNamedInTheDecision(t *testing.T) {
	public, _ := keypair(t)
	_, attacker := keypair(t)
	forged := signedRelease(t, attacker, "v1.1.0", []byte("replacement"))
	decision := trust(t, public).Plan("1.0.0", "1.1.0", []Release{forged})
	if decision.Release.SHA256 != forged.SHA256 || decision.Release.Arch != forged.Arch {
		t.Fatalf("refusal carries %+v, want the build that was refused", decision.Release)
	}
}

func TestAMissingSignatureIsRefused(t *testing.T) {
	public, private := keypair(t)
	release := signedRelease(t, private, "v1.1.0", []byte("replacement"))
	release.Signature = ""
	decision := trust(t, public).Plan("1.0.0", "1.1.0", []Release{release})
	if decision.Install || decision.Refusal != ReasonUnsigned {
		t.Fatalf("decision = %+v, want a %s refusal", decision, ReasonUnsigned)
	}
}

// The running version is the floor. A tag is signed once and never
// republished, so the version is a counter the server cannot wind back: a
// compromised server replaying a genuine older release is refused.
func TestADowngradeIsRefusedEvenWhenProperlySigned(t *testing.T) {
	public, private := keypair(t)
	release := signedRelease(t, private, "v1.0.0", []byte("the genuine older build"))
	decision := trust(t, public).Plan("1.1.0", "1.0.0", []Release{release})
	if decision.Install || decision.Refusal != ReasonDowngrade {
		t.Fatalf("decision = %+v, want a %s refusal", decision, ReasonDowngrade)
	}
}

// A development build has no place on the version line, so it cannot tell a
// downgrade from an upgrade and refuses rather than guess.
func TestAnUnparsableCurrentVersionRefuses(t *testing.T) {
	public, private := keypair(t)
	keys := trust(t, public)
	for _, current := range []string{"dev", "v0.0.0-dryrun.abc1234", "1.0", "0.1.0.1", "v01.2.3"} {
		release := signedRelease(t, private, "v1.1.0", []byte("replacement"))
		decision := keys.Plan(current, "1.1.0", []Release{release})
		if decision.Install || decision.Refusal != ReasonUnparsableCurrent {
			t.Errorf("current %q: decision = %+v, want a %s refusal", current, decision, ReasonUnparsableCurrent)
		}
	}
}

func TestAnUnparsableTargetIsMalformed(t *testing.T) {
	public, private := keypair(t)
	keys := trust(t, public)
	for _, target := range []string{"1.1", "v1.1.0-rc1", "latest", "1.1.0 "} {
		release := signedRelease(t, private, "v1.1.0", []byte("replacement"))
		decision := keys.Plan("1.0.0", target, []Release{release})
		if decision.Install || decision.Refusal != ReasonMalformed {
			t.Errorf("target %q: decision = %+v, want a %s refusal", target, decision, ReasonMalformed)
		}
	}
}

// A size the signature does not cover would leave the download unbounded, so
// a build advertised without one is malformed rather than merely unchecked.
// The same goes for a digest the agent cannot compare: these are the fields
// the download is checked against.
func TestAnUncheckableBuildIsMalformed(t *testing.T) {
	public, private := keypair(t)
	keys := trust(t, public)
	cases := map[string]func(*Release){
		"no size":          func(r *Release) { r.Size = 0 },
		"negative size":    func(r *Release) { r.Size = -1 },
		"no digest":        func(r *Release) { r.SHA256 = "" },
		"short digest":     func(r *Release) { r.SHA256 = "abc" },
		"uppercase digest": func(r *Release) { r.SHA256 = strings.ToUpper(r.SHA256) },
		"unreadable sig":   func(r *Release) { r.Signature = "not base64!!" },
		"short sig":        func(r *Release) { r.Signature = base64.StdEncoding.EncodeToString([]byte("too short")) },
	}
	for name, edit := range cases {
		release := signedRelease(t, private, "v1.1.0", []byte("replacement"))
		edit(&release)
		decision := keys.Plan("1.0.0", "1.1.0", []Release{release})
		if decision.Install || decision.Refusal != ReasonMalformed {
			t.Errorf("%s: decision = %+v, want a %s refusal", name, decision, ReasonMalformed)
		}
	}
}

// The same version written two ways is the same build, not an update: a
// reinstall is an out-of-band action, not something a heartbeat triggers.
func TestTheSameVersionIsANoOp(t *testing.T) {
	public, private := keypair(t)
	keys := trust(t, public)
	for _, pair := range [][2]string{{"1.1.0", "1.1.0"}, {"v1.1.0", "1.1.0"}, {"1.1.0", "v1.1.0"}} {
		release := signedRelease(t, private, "v1.1.0", []byte("replacement"))
		decision := keys.Plan(pair[0], pair[1], []Release{release})
		if decision.Install || decision.Refusal != "" {
			t.Errorf("%v: decision = %+v, want nothing to do", pair, decision)
		}
	}
}

func TestNothingIsPlannedWithoutATargetOrAMatchingBuild(t *testing.T) {
	public, private := keypair(t)
	keys := trust(t, public)
	release := signedRelease(t, private, "v1.1.0", []byte("replacement"))
	elsewhere := release
	elsewhere.Arch = "s390x"
	cases := map[string][]Release{"no build at all": nil, "another architecture": {elsewhere}}
	for name, releases := range cases {
		if decision := keys.Plan("1.0.0", "1.1.0", releases); decision.Install {
			t.Errorf("%s: a build was planned", name)
		}
	}
	if decision := keys.Plan("1.0.0", "", []Release{release}); decision.Install || decision.Refusal != "" {
		t.Errorf("no target: decision = %+v, want nothing to do", decision)
	}
}
