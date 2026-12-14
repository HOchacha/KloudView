package inventory

import (
	"os"
	"path/filepath"
	"testing"
)

// A node whose journal lives under /run loses the logs that say why it
// rebooted, so the console has to be able to tell it from one that keeps them.
func TestJournalStorage(t *testing.T) {
	const id = "e6928007107c4b24b6b9eb41484ab95a"
	cases := []struct {
		name    string
		journal []string
		want    string
	}{
		{"journal under /var/log/journal", []string{"var/log/journal"}, "persistent"},
		{"journal under /run only", []string{"run/log/journal"}, "volatile"},
		// Storage=volatile set after the node had kept its journal: the old
		// file stays under /var, but journald writes to /run.
		{"stale /var journal while writing to /run", []string{"var/log/journal", "run/log/journal"}, "volatile"},
		{"no journal at all", nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			for _, dir := range c.journal {
				path := filepath.Join(root, dir, id)
				if err := os.MkdirAll(path, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(path, "system.journal"), nil, 0o640); err != nil {
					t.Fatal(err)
				}
			}
			if got := journalStorage(root, id); got != c.want {
				t.Errorf("journalStorage = %q, want %q", got, c.want)
			}
		})
	}
	// Another machine's directory, such as one restored from a disk image,
	// says nothing about where this machine writes.
	root := t.TempDir()
	other := filepath.Join(root, "var/log/journal/0123456789abcdef0123456789abcdef")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "system.journal"), nil, 0o640); err != nil {
		t.Fatal(err)
	}
	if got := journalStorage(root, id); got != "" {
		t.Errorf("another machine's journal read as %q", got)
	}
	if got := journalStorage(root, ""); got != "" {
		t.Errorf("no machine id read as %q", got)
	}
}
