// Package selfupdate replaces the running agent binary with a build offered by
// the server, after verifying that an offline release key signed it.
//
// The server is not trusted here. It names a version, a digest and a length,
// and relays a signature it cannot produce; the agent rebuilds the signed
// bytes from those fields, verifies them against a key committed in keys.go,
// and only then fetches anything. So a server that is taken over can withhold
// an update or push a genuine newer one early, but it cannot install a binary
// of its own choosing.
package selfupdate

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Release is one build advertised by the server.
type Release struct {
	Arch   string `json:"arch"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	URL    string `json:"url"`
	// Signature is the offline release key's signature over this build, in
	// standard base64. The server stores and relays it and holds no key, so it
	// can neither make one nor check one. Empty means the build is unsigned,
	// which the agent refuses.
	Signature string `json:"signature,omitempty"`
}

// Apply replaces the running binary with body, which must be exactly the
// release that was signed. The caller exits afterwards so the service manager
// starts the new build.
func Apply(release Release, body io.Reader) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return err
	}
	return applyTo(executable, release, body)
}

// applyTo stages the download beside the binary, verifies its size and digest,
// and swaps it in, keeping the previous build for a manual revert.
func applyTo(executable string, release Release, body io.Reader) error {
	// The length is part of what was signed, so a build advertised without one
	// cannot be fetched safely: there would be nothing to stop the read.
	if release.Size <= 0 {
		return &Refusal{Reason: ReasonMalformed, Detail: "the build was advertised with no size"}
	}
	staged := executable + ".new"
	file, err := os.OpenFile(staged, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	digest := sha256.New()
	// Bounded by the signed length plus the one byte that proves the body is
	// longer than it. Without the bound a server answering this request with an
	// endless stream fills /var/lib/kloudview, which is the one writable place
	// the agent's sandbox leaves it.
	written, err := io.Copy(io.MultiWriter(file, digest), io.LimitReader(body, release.Size+1))
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(staged)
		return err
	}
	if written != release.Size {
		os.Remove(staged)
		return &Refusal{Reason: ReasonSizeMismatch, Detail: fmt.Sprintf("got %d bytes, want %d", written, release.Size)}
	}
	if sum := hex.EncodeToString(digest.Sum(nil)); sum != release.SHA256 {
		os.Remove(staged)
		return &Refusal{Reason: ReasonDigestMismatch, Detail: "got " + sum + ", want " + release.SHA256}
	}
	if err := os.Rename(executable, executable+".previous"); err != nil {
		os.Remove(staged)
		return err
	}
	if err := os.Rename(staged, executable); err != nil {
		os.Rename(executable+".previous", executable)
		return err
	}
	return nil
}
