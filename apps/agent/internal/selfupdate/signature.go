package selfupdate

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
)

// Why an update was not installed. These are the words the log line carries,
// so an operator reading a host's journal and an operator reading this file
// see the same vocabulary.
const (
	// ReasonNoReleaseKey means this build embeds no release key, so it cannot
	// check any signature and installs nothing.
	ReasonNoReleaseKey = "no_release_key"
	// ReasonUnsigned means the server advertised a build with no signature.
	ReasonUnsigned = "unsigned"
	// ReasonBadSignature means the signature did not verify under any key this
	// build trusts: either the wrong key signed it, or a signed field was
	// edited afterwards.
	ReasonBadSignature = "bad_signature"
	// ReasonDowngrade means the target is older than the running version.
	ReasonDowngrade = "downgrade"
	// ReasonMalformed means a field the agent must rebuild or check does not
	// have the shape the contract gives it.
	ReasonMalformed = "malformed"
	// ReasonUnparsableCurrent means the running build has no place on the
	// version line, so an upgrade cannot be told from a downgrade.
	ReasonUnparsableCurrent = "unparsable_current"
	// ReasonSizeMismatch means the download was not the length that was signed.
	ReasonSizeMismatch = "size_mismatch"
	// ReasonDigestMismatch means the download did not hash to the signed digest.
	ReasonDigestMismatch = "digest_mismatch"
)

// payloadPrefix opens every signed payload, so a signature over one kind of
// statement can never be read as a signature over another.
const payloadPrefix = "kloudview-agent-release-v1"

// Refusal is an update this agent would not install, carrying the reason the
// log line names. Found after the download, unlike the refusals Plan reports.
type Refusal struct {
	Reason string
	Detail string
}

func (r *Refusal) Error() string {
	if r.Detail == "" {
		return "agent update refused: " + r.Reason
	}
	return "agent update refused: " + r.Reason + ": " + r.Detail
}

// ReasonOf reports the refusal reason err carries, or "" when the failure was
// something else, such as a disk that would not take the write.
func ReasonOf(err error) string {
	var refusal *Refusal
	if errors.As(err, &refusal) {
		return refusal.Reason
	}
	return ""
}

// ReleaseKeys is the set of release-signing keys a build accepts. It is a
// value rather than a global so a test can prove what an agent does with a key
// it trusts without any real key existing, and so the empty set -- what this
// repository ships -- is an ordinary case rather than a special one.
type ReleaseKeys struct {
	keys []ed25519.PublicKey
}

// EmbeddedKeys is what this build trusts, from keys.go.
func EmbeddedKeys() (ReleaseKeys, error) {
	return ParseKeys(releaseKeys)
}

// ParseKeys reads standard-base64 ed25519 public keys. A key that does not
// decode is an error rather than a skipped entry: silently trusting one key
// where two were meant is how a standby key goes missing unnoticed.
func ParseKeys(encoded []string) (ReleaseKeys, error) {
	var set ReleaseKeys
	for i, text := range encoded {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
		if err != nil {
			return ReleaseKeys{}, fmt.Errorf("release key %d is not base64: %w", i+1, err)
		}
		if len(raw) != ed25519.PublicKeySize {
			return ReleaseKeys{}, fmt.Errorf("release key %d is %d bytes, want %d", i+1, len(raw), ed25519.PublicKeySize)
		}
		set.keys = append(set.keys, ed25519.PublicKey(raw))
	}
	return set, nil
}

// Empty reports whether this build can check a signature at all.
func (k ReleaseKeys) Empty() bool { return len(k.keys) == 0 }

// Decision is what to do with the build a heartbeat advertised.
type Decision struct {
	// Release is the build to install, meaningful only when Install is set.
	Release Release
	Install bool
	// Refusal names why an advertised build will not be installed, in the
	// words the log line uses. Empty when there was simply nothing to install:
	// no target, no build for this machine, or the version already running.
	Refusal string
}

// Plan decides whether to install the build the server advertised. Everything
// it checks happens before a byte is downloaded, so a build it refuses costs
// one heartbeat rather than a transfer.
func (k ReleaseKeys) Plan(currentVersion, targetVersion string, releases []Release) Decision {
	if targetVersion == "" {
		return Decision{}
	}
	current, ok := parseVersion(currentVersion)
	if !ok {
		return Decision{Refusal: ReasonUnparsableCurrent}
	}
	target, ok := parseVersion(targetVersion)
	if !ok {
		return Decision{Refusal: ReasonMalformed}
	}
	switch {
	case target == current:
		// The same build, however the two strings were written. A reinstall is
		// an out-of-band action, not something a heartbeat asks for.
		return Decision{}
	case target.before(current):
		// The running version is the floor. A tag is signed once and the
		// workflow refuses to republish one, so the version is a counter a
		// server cannot wind back, and no state needs keeping on the host.
		return Decision{Refusal: ReasonDowngrade}
	}
	for _, release := range releases {
		if release.Arch != runtime.GOARCH {
			continue
		}
		return k.accept(target, release)
	}
	return Decision{}
}

// accept verifies one build for this machine against the keys this build
// trusts. Every answer carries the release, refusals included: the log line an
// operator reads has to name the build that was turned down, or they cannot
// tell which binary the server was offering.
func (k ReleaseKeys) accept(target version, release Release) Decision {
	if k.Empty() {
		return Decision{Release: release, Refusal: ReasonNoReleaseKey}
	}
	if release.Signature == "" {
		return Decision{Release: release, Refusal: ReasonUnsigned}
	}
	// Rebuilt here rather than taken from the server: the agent signs nothing
	// and trusts nothing it was handed, including the statement of what was
	// signed. os and arch come from this build, not from the response.
	signed, err := payload(target.String(), runtime.GOOS, release.Arch, release.SHA256, release.Size)
	if err != nil {
		return Decision{Release: release, Refusal: ReasonMalformed}
	}
	signature, err := base64.StdEncoding.DecodeString(release.Signature)
	if err != nil || len(signature) != ed25519.SignatureSize {
		return Decision{Release: release, Refusal: ReasonMalformed}
	}
	for _, key := range k.keys {
		if ed25519.Verify(key, signed, signature) {
			return Decision{Release: release, Install: true}
		}
	}
	return Decision{Release: release, Refusal: ReasonBadSignature}
}

// payload is the exact byte string a release key signs. Every field is checked
// for shape first, so nothing a server sends can steer the bytes that get
// verified: a size with a leading zero or an arch with a slash in it would
// otherwise produce a payload no key holder ever saw.
// docs/contracts/agent-server.json holds the format and a worked example.
func payload(version, goos, goarch, digest string, size int64) ([]byte, error) {
	if _, ok := parseVersion(version); !ok || !strings.HasPrefix(version, "v") {
		return nil, fmt.Errorf("version %q is not vX.Y.Z", version)
	}
	if !isLowerAlnum(goos) {
		return nil, fmt.Errorf("os %q is not lowercase letters and digits", goos)
	}
	if !isLowerAlnum(goarch) {
		return nil, fmt.Errorf("arch %q is not lowercase letters and digits", goarch)
	}
	if !isHexDigest(digest) {
		return nil, fmt.Errorf("sha256 %q is not 64 lowercase hex digits", digest)
	}
	if size <= 0 {
		return nil, fmt.Errorf("size %d is not a length", size)
	}
	var out strings.Builder
	out.WriteString(payloadPrefix + "\n")
	out.WriteString("version=" + version + "\n")
	out.WriteString("os=" + goos + "\n")
	out.WriteString("arch=" + goarch + "\n")
	out.WriteString("sha256=" + digest + "\n")
	out.WriteString("size=" + strconv.FormatInt(size, 10) + "\n")
	return []byte(out.String()), nil
}

func isLowerAlnum(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

func isHexDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// version is a release version. It is both the rollback floor and part of what
// gets signed, so the forms it accepts are the forms a signature can cover: no
// pre-release suffix, no leading zeros, nothing a dry-run build stamps.
type version struct{ major, minor, patch int }

func parseVersion(s string) (version, bool) {
	s = strings.TrimPrefix(s, "v")
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return version{}, false
	}
	var out [3]int
	for i, part := range parts {
		// Digits only, and no leading zero: "01" and "+1" would otherwise be
		// two more ways to write a version the signature spells one way.
		if part == "" || !isDigits(part) || (len(part) > 1 && part[0] == '0') {
			return version{}, false
		}
		n, err := strconv.Atoi(part)
		if err != nil {
			return version{}, false
		}
		out[i] = n
	}
	return version{out[0], out[1], out[2]}, true
}

func (v version) before(other version) bool {
	if v.major != other.major {
		return v.major < other.major
	}
	if v.minor != other.minor {
		return v.minor < other.minor
	}
	return v.patch < other.patch
}

// String is the canonical form the payload carries, whatever form the version
// arrived in.
func (v version) String() string {
	return "v" + strconv.Itoa(v.major) + "." + strconv.Itoa(v.minor) + "." + strconv.Itoa(v.patch)
}
