package selfupdate

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyRejectsAWrongChecksum(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(binary, []byte("original"), 0o755); err != nil {
		t.Fatal(err)
	}
	payload := "replacement"
	err := applyTo(binary, Release{SHA256: strings.Repeat("0", 64), Size: int64(len(payload))}, strings.NewReader(payload))
	if ReasonOf(err) != ReasonDigestMismatch {
		t.Fatalf("error = %v, want a %s refusal", err, ReasonDigestMismatch)
	}
	if data, _ := os.ReadFile(binary); string(data) != "original" {
		t.Fatalf("binary = %q, want it untouched", data)
	}
}

func TestApplyRejectsAShortDownload(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(binary, []byte("original"), 0o755); err != nil {
		t.Fatal(err)
	}
	payload := "replacement"
	sum := sha256.Sum256([]byte(payload))
	err := applyTo(binary, Release{SHA256: hex.EncodeToString(sum[:]), Size: 9999}, strings.NewReader(payload))
	if ReasonOf(err) != ReasonSizeMismatch {
		t.Fatalf("error = %v, want a %s refusal", err, ReasonSizeMismatch)
	}
	if data, _ := os.ReadFile(binary); string(data) != "original" {
		t.Fatalf("binary = %q, want it untouched", data)
	}
}

func TestApplyReplacesAndKeepsThePreviousBuild(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(binary, []byte("original"), 0o755); err != nil {
		t.Fatal(err)
	}
	payload := "replacement"
	sum := sha256.Sum256([]byte(payload))
	release := Release{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(payload))}
	if err := applyTo(binary, release, strings.NewReader(payload)); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(binary); string(data) != payload {
		t.Fatalf("binary = %q, want the replacement", data)
	}
	if data, _ := os.ReadFile(binary + ".previous"); string(data) != "original" {
		t.Fatalf("previous = %q, want the original build", data)
	}
	info, err := os.Stat(binary)
	if err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("replacement is not executable: %v %v", err, info.Mode())
	}
}

// The body arrives from the server and only the size is signed, so a server
// that answers the download with an endless stream must not be able to fill
// the disk the agent runs on. Reading one byte past the signed size is enough
// to know the body is not the build.
func TestApplyStopsReadingPastTheSignedSize(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(binary, []byte("original"), 0o755); err != nil {
		t.Fatal(err)
	}
	payload := []byte("replacement")
	sum := sha256.Sum256(payload)
	// Counts what the reader was actually asked for, which is what bounds the
	// write: an unbounded copy would drain all of it.
	endless := &countingReader{limit: 64 << 20}
	err := applyTo(binary, Release{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(payload))}, endless)
	if ReasonOf(err) != ReasonSizeMismatch {
		t.Fatalf("error = %v, want a %s refusal", err, ReasonSizeMismatch)
	}
	if endless.read > int64(len(payload))+1 {
		t.Fatalf("read %d bytes for a build signed as %d; the download is unbounded", endless.read, len(payload))
	}
	if data, _ := os.ReadFile(binary); string(data) != "original" {
		t.Fatalf("binary = %q, want it untouched", data)
	}
	if _, err := os.Stat(binary + ".new"); !os.IsNotExist(err) {
		t.Fatalf("the staged download was left behind: %v", err)
	}
}

// A refused update leaves nothing behind: not the binary, not the staged
// download, not a .previous that a restart would be confused by.
func TestEveryRefusalLeavesTheBinaryOnDiskUntouched(t *testing.T) {
	payload := []byte("replacement")
	sum := hex.EncodeToString(func() []byte { s := sha256.Sum256(payload); return s[:] }())
	cases := map[string]Release{
		"digest mismatch": {SHA256: strings.Repeat("f", 64), Size: int64(len(payload))},
		"size mismatch":   {SHA256: sum, Size: int64(len(payload)) + 5},
		"short body":      {SHA256: sum, Size: int64(len(payload)) - 1},
		"no size":         {SHA256: sum, Size: 0},
	}
	for name, release := range cases {
		dir := t.TempDir()
		binary := filepath.Join(dir, "agent")
		if err := os.WriteFile(binary, []byte("original"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := applyTo(binary, release, strings.NewReader(string(payload))); err == nil {
			t.Errorf("%s: applied", name)
			continue
		}
		if data, _ := os.ReadFile(binary); string(data) != "original" {
			t.Errorf("%s: binary = %q, want it untouched", name, data)
		}
		left, _ := filepath.Glob(filepath.Join(dir, "*"))
		if len(left) != 1 {
			t.Errorf("%s: directory holds %v, want the original binary alone", name, left)
		}
	}
}

// countingReader yields zeros for ever, up to a ceiling that keeps a broken
// bound from hanging the test, and records how much was taken.
type countingReader struct {
	read  int64
	limit int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	if c.read >= c.limit {
		return 0, io.EOF
	}
	n := len(p)
	if remaining := c.limit - c.read; int64(n) > remaining {
		n = int(remaining)
	}
	for i := range p[:n] {
		p[i] = 0
	}
	c.read += int64(n)
	return n, nil
}
