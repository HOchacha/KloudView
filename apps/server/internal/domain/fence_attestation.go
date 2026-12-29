package domain

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// When the power cannot be cut, or cutting it cannot be proven, what is left is
// a person who went and looked. This product records that and never promotes
// it: a server two people say is off is attested, and attested is a different
// word from proven on every screen and in every record that carries it.
//
// Two people, because one person under pressure checking the wrong rack is the
// failure this guards against, and because an operator who could clear a fence
// alone could start a replacement beside a server that is still writing.

// What a person may say. Both mean the same thing -- this server cannot write
// -- by two different checks, and the record keeps which was made.
const (
	// AttestStateOff is somebody who saw the server itself stop.
	AttestStateOff = "off"
	// AttestStateIsolated is somebody who took the server's network and
	// storage away instead. The server may still be running, and it can no
	// longer reach anything that matters.
	AttestStateIsolated = "isolated"
)

func AttestStateAllowed(state string) bool {
	return state == AttestStateOff || state == AttestStateIsolated
}

// How a person knows. A closed list, so a record cannot carry a method nobody
// can read back, and so the console can ask the right second question.
const (
	AttestAtTheRack         = "at-the-rack"
	AttestPDU               = "pdu"
	AttestSwitchPort        = "switch-port"
	AttestStorageFabric     = "storage-fabric"
	AttestControllerConsole = "controller-console"
)

var attestMethods = []string{AttestAtTheRack, AttestPDU, AttestSwitchPort, AttestStorageFabric, AttestControllerConsole}

// AttestMethods lists the methods, in the order the console offers them.
func AttestMethods() []string { return slices.Clone(attestMethods) }

func AttestMethodAllowed(method string) bool { return slices.Contains(attestMethods, method) }

// FenceAttestationValidity is how long one person's word stands. Long enough
// for a second person to be found and for the procedure to reach the step that
// reads it, short enough that nobody acts on a look somebody took before the
// incident moved on.
const FenceAttestationValidity = 30 * time.Minute

// FenceAttestation is one person's word about one server, in one run.
type FenceAttestation struct {
	ID    string `json:"id"`
	RunID string `json:"runId"`
	// NodeID is the server this is about. A word is about one server: a person
	// who looked at a rack did not look at every server in it.
	NodeID string `json:"nodeId"`
	// State is AttestStateOff or AttestStateIsolated.
	State string `json:"state"`
	// Method is from the closed list above.
	Method string `json:"method"`
	// Checked is what they actually looked at, in their own words. It is the
	// part an auditor reads, so it is required and it is kept.
	Checked   string    `json:"checked"`
	By        string    `json:"by"`
	At        time.Time `json:"at"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// FenceAttestationKey names one person's word about one server in one run. The
// same person attesting twice replaces their own word rather than becoming a
// second person, which is the whole of why this key has who in it.
func FenceAttestationKey(runID, nodeID, by string) string {
	return runID + "|" + nodeID + "|" + by
}

// FenceAttestationsWanted is how many different people a server needs.
const FenceAttestationsWanted = 2

// FenceAttestationVerdict is where a server stands on people's word.
type FenceAttestationVerdict struct {
	// Attested is true once FenceAttestationsWanted different people have
	// given a word that has not run out.
	Attested bool `json:"attested"`
	// Proven is always false and is in the answer on purpose. A screen that
	// reads both fields cannot show a person's word as proof by accident, and
	// a reader who sees only one of them is told which one they are looking at.
	Proven bool `json:"proven"`
	// Words is the whole sentence a screen and a record both show.
	Words string `json:"words"`
	// Counted is the words this verdict rests on: the live, newest word from
	// each person, and nothing else. It exists so that "which words count" has
	// one answer, decided here where expiry and one-person-twice are already
	// decided. A caller that reads the whole list instead will count a word
	// that ran out an hour ago, or somebody's corrected first attempt.
	Counted []FenceAttestation
	// By is who has attested, in order, and Expired whose word has run out.
	By      []string `json:"by"`
	Expired []string `json:"expired,omitempty"`
	// ExpiresAt is when this attestation stops standing: the first of its
	// words to run out, because a pair is only as fresh as its oldest half.
	ExpiresAt time.Time `json:"expiresAt,omitzero"`
}

// ReadFenceAttestations is where one server stands on people's word, for one
// run, at one moment.
func ReadFenceAttestations(items []FenceAttestation, runID, nodeID string, now time.Time) FenceAttestationVerdict {
	verdict := FenceAttestationVerdict{By: []string{}}
	byPerson := map[string]FenceAttestation{}
	for _, item := range items {
		if item.RunID != runID || item.NodeID != nodeID {
			continue
		}
		if !item.ExpiresAt.After(now) {
			verdict.Expired = append(verdict.Expired, fmt.Sprintf("%s looked at %s and that word ran out at %s",
				item.By, item.At.UTC().Format(time.RFC3339), item.ExpiresAt.UTC().Format(time.RFC3339)))
			continue
		}
		// The newest word from one person is their word. An earlier one from
		// the same person is the same person.
		if held, ok := byPerson[item.By]; ok && held.At.After(item.At) {
			continue
		}
		byPerson[item.By] = item
	}
	sort.Strings(verdict.Expired)

	said := make([]FenceAttestation, 0, len(byPerson))
	for _, item := range byPerson {
		said = append(said, item)
	}
	sort.Slice(said, func(i, j int) bool { return said[i].By < said[j].By })
	verdict.Counted = said
	for _, item := range said {
		verdict.By = append(verdict.By, item.By)
		if verdict.ExpiresAt.IsZero() || item.ExpiresAt.Before(verdict.ExpiresAt) {
			verdict.ExpiresAt = item.ExpiresAt
		}
	}

	// A word that has run out is said in the same sentence as what is still
	// standing. Without it, somebody who gave their word half an hour ago reads
	// "it takes one person more" and cannot tell whether they are the one being
	// waited for.
	stale := ""
	if len(verdict.Expired) > 0 {
		stale = ". " + strings.Join(verdict.Expired, "; ") + ", so it no longer counts and has to be given again"
	}
	if len(said) == 0 {
		verdict.Words = fmt.Sprintf("nobody has looked at this server and said what they found; %d different people have to%s", FenceAttestationsWanted, stale)
		verdict.ExpiresAt = time.Time{}
		return verdict
	}
	accounts := make([]string, 0, len(said))
	for _, item := range said {
		accounts = append(accounts, fmt.Sprintf("%s says it is %s, checked %s (%s)", item.By, item.State, item.Method, item.Checked))
	}
	if len(said) < FenceAttestationsWanted {
		verdict.Words = fmt.Sprintf("%d of the %d people this needs have looked: %s%s. It takes one person more, and it is not proof when it comes",
			len(said), FenceAttestationsWanted, strings.Join(accounts, "; "), stale)
		return verdict
	}
	verdict.Attested = true
	verdict.Words = fmt.Sprintf("attested by %d people, which is not proven: %s%s. This server is taken to be unable to write because people say so, not because anything measured it; the word stands until %s",
		len(said), strings.Join(accounts, "; "), stale, verdict.ExpiresAt.UTC().Format(time.RFC3339))
	return verdict
}
