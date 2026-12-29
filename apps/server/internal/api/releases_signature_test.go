package api

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// The signature files sit beside the builds and share their prefix, so the
// part after it is only an architecture when it holds no dot. Without this an
// agent is told "amd64.sig" is an architecture and asks for a build under it.
func TestASignatureFileIsNeverListedAsAnArchitecture(t *testing.T) {
	server := New(store.NewMemory(), "token", "").WithAgentReleases(releaseDir(t, "0.2.5"), "0.2.5")
	manifest := server.agentReleases()
	if len(manifest.Releases) != 2 {
		t.Fatalf("releases = %+v, want the two builds alone", manifest.Releases)
	}
	for _, release := range manifest.Releases {
		if release.Arch != "amd64" && release.Arch != "arm64" {
			t.Errorf("architecture %q was advertised", release.Arch)
		}
	}
}

// The server stores no key and cannot produce or check a signature. All it
// does is carry one, unchanged, from the file the signing step wrote to the
// agent that verifies it.
func TestTheSignatureIsRelayedByteForByte(t *testing.T) {
	dir := releaseDir(t, "0.2.5")
	server := New(store.NewMemory(), "token", "").WithAgentReleases(dir, "0.2.5")
	for _, release := range server.agentReleases().Releases {
		want := "signature-of-" + release.Arch
		if release.Signature != want {
			t.Errorf("%s signature = %q, want %q", release.Arch, release.Signature, want)
		}
	}
}

// An agent refuses a build with no signature, so offering one buys nothing and
// costs a download on every host that has self-update on. The server withholds
// it and says why, the same way it withholds a build whose version disagrees
// with the target.
func TestAnUnsignedBuildIsWithheldWithTheUnsignedReason(t *testing.T) {
	server := New(store.NewMemory(), "token", "").WithAgentReleases(unsignedReleaseDir(t, "0.2.5"), "0.2.5")
	manifest := server.agentReleases()
	if len(manifest.offerable()) != 0 {
		t.Fatalf("an unsigned build was offered: %+v", manifest.offerable())
	}
	// The target still travels, so an agent already on it is left alone.
	if manifest.Version != "0.2.5" {
		t.Errorf("version = %q, want the configured target", manifest.Version)
	}
	state := server.rollout(time.Now().UTC())
	if !state.Withheld || !state.Unsigned {
		t.Fatalf("rollout = %+v, want it withheld and marked unsigned", state)
	}
	if state.Reason == "" {
		t.Error("the rollout gives no reason, so a held fleet looks like nothing having been released")
	}
}

// One signed architecture does not make the release signed. Agents on the
// other architecture would be offered a build they refuse.
func TestAPartlySignedReleaseIsWithheld(t *testing.T) {
	dir := releaseDir(t, "0.2.5")
	if err := os.Remove(filepath.Join(dir, releaseFilePrefix+"arm64"+releaseSignatureSuffix)); err != nil {
		t.Fatal(err)
	}
	server := New(store.NewMemory(), "token", "").WithAgentReleases(dir, "0.2.5")
	if manifest := server.agentReleases(); len(manifest.offerable()) != 0 {
		t.Fatalf("releases = %+v, want none while one build is unsigned", manifest.offerable())
	}
}

// First install is not an update: the installer fetches the binary over the
// same connection as the script that runs it, and there is no running agent to
// verify anything. Withholding unsigned builds when no target is configured
// would break installing an agent at all, and offers nobody an update, because
// an empty target is what tells every agent to leave itself alone.
func TestUnsignedBuildsAreStillServedWhenNoTargetIsConfigured(t *testing.T) {
	server := New(store.NewMemory(), "token", "").WithAgentReleases(unsignedReleaseDir(t, "0.2.5"), "")
	manifest := server.agentReleases()
	if len(manifest.offerable()) != 2 {
		t.Fatalf("releases = %+v, want both builds available to install", manifest.offerable())
	}
	if manifest.Version != "" {
		t.Errorf("version = %q, want no update advertised", manifest.Version)
	}
}

// What an agent is actually handed. The manifest is internal; this is the
// field the agent reads.
func TestTheHeartbeatCarriesTheSignature(t *testing.T) {
	dir := releaseDir(t, "0.2.0")
	published := time.Now().UTC().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(dir, releaseVersionFile), published, published); err != nil {
		t.Fatal(err)
	}
	server := New(store.NewMemory(), "test-token", "").WithAgentReleases(dir, "0.2.0")
	handler := server.Handler()
	enrolled := enrolAgent(t, handler)
	beat := beatOverProto(t, handler, enrolled, "https")
	if len(beat.Releases) == 0 {
		t.Fatal("no releases offered")
	}
	for _, release := range beat.Releases {
		signature, _ := release["signature"].(string)
		if signature != "signature-of-"+release["arch"].(string) {
			t.Errorf("release %v carries signature %q", release["arch"], signature)
		}
	}
}
