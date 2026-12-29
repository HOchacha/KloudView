package selfupdate

import (
	"testing"
)

// A server that keeps advertising a build this agent will not install must not
// cost a log line and a download every heartbeat. The agent beats every 10
// seconds by default, so a build refused once has to stay refused quietly.
func TestARefusedBuildIsReportedOnceAndNotFetchedAgain(t *testing.T) {
	public, private := keypair(t)
	_, attacker := keypair(t)
	updater := NewUpdater(trust(t, public))
	forged := signedRelease(t, attacker, "v1.1.0", []byte("replacement"))

	first := updater.Next("1.0.0", "1.1.0", []Release{forged})
	if first.Refusal != ReasonBadSignature {
		t.Fatalf("first beat = %+v, want a %s refusal to report", first, ReasonBadSignature)
	}
	for beat := 2; beat <= 4; beat++ {
		again := updater.Next("1.0.0", "1.1.0", []Release{forged})
		if again.Install || again.Refusal != "" {
			t.Fatalf("beat %d = %+v, want nothing: the refusal was already reported", beat, again)
		}
	}

	// A different build at the same version is a different claim and is judged
	// on its own, so a genuine release after a forged one still lands.
	genuine := signedRelease(t, private, "v1.1.0", []byte("the real replacement"))
	if decision := updater.Next("1.0.0", "1.1.0", []Release{genuine}); !decision.Install {
		t.Fatalf("a correctly signed build was suppressed: %+v", decision)
	}
}

// A build whose download does not match what was signed is refused after the
// transfer, so the memory has to be told about it explicitly or the agent
// fetches the whole binary again every beat.
func TestABuildRefusedAfterDownloadIsNotFetchedAgain(t *testing.T) {
	public, private := keypair(t)
	updater := NewUpdater(trust(t, public))
	release := signedRelease(t, private, "v1.1.0", []byte("replacement"))

	if decision := updater.Next("1.0.0", "1.1.0", []Release{release}); !decision.Install {
		t.Fatalf("decision = %+v, want the build fetched once", decision)
	}
	updater.Refuse("1.0.0", "1.1.0", release, ReasonDigestMismatch)
	if decision := updater.Next("1.0.0", "1.1.0", []Release{release}); decision.Install {
		t.Fatal("the build was fetched again after its download was refused")
	}
}

// Nothing is remembered about a build that merely failed to arrive: a server
// that was briefly unreachable must not freeze the agent on its old version.
func TestADownloadFailureIsNotRememberedAsARefusal(t *testing.T) {
	public, private := keypair(t)
	updater := NewUpdater(trust(t, public))
	release := signedRelease(t, private, "v1.1.0", []byte("replacement"))
	for beat := 1; beat <= 3; beat++ {
		if decision := updater.Next("1.0.0", "1.1.0", []Release{release}); !decision.Install {
			t.Fatalf("beat %d = %+v, want the build offered again", beat, decision)
		}
	}
}
