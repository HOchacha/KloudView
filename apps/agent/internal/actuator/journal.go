package actuator

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// The journal is the account of what this host was asked to do and what came
// of it. It is root-owned, the agent account cannot read or write it, and a
// line goes down before the action rather than after: a log written only
// afterwards is missing in exactly the window that needs it, between the
// change taking effect and anybody hearing about it.
//
// It is one JSON object per line, appended and synced. A line that cannot be
// written refuses the action. That is deliberate: on a full disk this helper
// stops being able to account for itself, and a privileged action nobody can
// account for is worse than a recovery that stops and asks.

// journalEntry is one line. It carries which run and step the request belongs
// to, so a line here and a step in the server's record name each other.
type journalEntry struct {
	At      string            `json:"at"`
	Phase   string            `json:"phase"` // begin or end
	Action  string            `json:"action"`
	Key     string            `json:"key"`
	RunID   string            `json:"runId"`
	StepID  string            `json:"stepId"`
	Digest  string            `json:"declarationDigest,omitempty"`
	Status  string            `json:"status,omitempty"`
	Outcome string            `json:"outcome,omitempty"`
	Reason  string            `json:"reason,omitempty"`
	Repeat  bool              `json:"repeat,omitempty"`
	Facts   map[string]string `json:"facts,omitempty"`
}

// maxReasonBytes bounds what one line carries of a refusal. A reason is a
// sentence for a person; a journal that could be filled by a long one is a
// journal somebody else decides the size of.
const maxReasonBytes = 2 << 10

type journal struct {
	path string
	now  func() time.Time
	mu   sync.Mutex
}

// write appends one line and syncs it. O_APPEND is what makes two writers
// safe at the byte level, and the mutex is what keeps this process from
// interleaving two lines of its own.
func (j *journal) write(request Request, phase string, answer Response, digest string) error {
	entry := journalEntry{
		At: j.now().UTC().Format(time.RFC3339Nano), Phase: phase,
		Action: clip(request.Action), Key: request.Key,
		RunID: clip(request.RunID), StepID: clip(request.StepID), Digest: digest,
		Status: answer.Status, Outcome: answer.Outcome, Repeat: answer.Repeat,
		Facts: answer.Facts,
	}
	if len(answer.Reason) > maxReasonBytes {
		entry.Reason = answer.Reason[:maxReasonBytes] + "..."
	} else {
		entry.Reason = answer.Reason
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	file, err := os.OpenFile(j.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("%s could not be opened: %w", j.path, err)
	}
	defer file.Close()
	if _, err := file.Write(append(raw, '\n')); err != nil {
		return fmt.Errorf("%s could not be written: %w", j.path, err)
	}
	// Synced, because the one line that matters most is the one written just
	// before a host was changed and just before it lost power.
	if err := syncFile(file); err != nil {
		return fmt.Errorf("%s could not be synced: %w", j.path, err)
	}
	// And the directory with it. O_CREATE on the first line of a host's life
	// makes a directory entry, and an unsynced directory entry is a journal
	// that a power cut takes away whole, line and file together.
	if err := syncDirectory(filepath.Dir(j.path)); err != nil {
		return fmt.Errorf("%s could not be synced: %w", filepath.Dir(j.path), err)
	}
	return nil
}
