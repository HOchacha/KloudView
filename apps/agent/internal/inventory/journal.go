package inventory

import (
	"os"
	"path/filepath"
)

// journalStorage says where journald writes this machine's journal: under
// /run, which a reboot empties, or under /var/log/journal, which keeps the
// logs that say why the machine went down. Empty when neither holds one, so
// the console shows unknown rather than guessing.
//
// The runtime journal is checked first: once journald moves to /var it
// removes the runtime one, so a journal under /run means journald is still
// writing there, whatever an earlier boot left under /var.
func journalStorage(root, machineID string) string {
	if machineID == "" {
		return ""
	}
	for _, place := range []struct{ dir, storage string }{
		{"run/log/journal", "volatile"},
		{"var/log/journal", "persistent"},
	} {
		if _, err := os.Stat(filepath.Join(root, place.dir, machineID, "system.journal")); err == nil {
			return place.storage
		}
	}
	return ""
}
