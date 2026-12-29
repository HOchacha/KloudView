package protection

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// pgBackRestStanza is as much of pgbackrest info --output=json as this
// agent reads. Unknown fields are kept rather than refused, the opposite of
// the declaration's rule and for the opposite reason: the declaration is a
// security boundary and this is a version boundary. pgBackRest adds fields
// between releases, and an agent that refused a document with a new field
// in it would report nothing at all on the day a site upgrades.
type pgBackRestStanza struct {
	Name   string              `json:"name"`
	Status pgBackRestStatus    `json:"status"`
	Backup []pgBackRestBackup  `json:"backup"`
	Repo   []pgBackRestRepo    `json:"repo"`
	DB     []pgBackRestHistory `json:"db"`
}

type pgBackRestStatus struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type pgBackRestRepo struct {
	Key    int              `json:"key"`
	Cipher string           `json:"cipher"`
	Status pgBackRestStatus `json:"status"`
}

type pgBackRestHistory struct {
	ID      int    `json:"id"`
	Version string `json:"version"`
}

type pgBackRestBackup struct {
	Label     string `json:"label"`
	Type      string `json:"type"`
	Timestamp struct {
		Start int64 `json:"start"`
		Stop  int64 `json:"stop"`
	} `json:"timestamp"`
	Info struct {
		Size       int64 `json:"size"`
		Delta      int64 `json:"delta"`
		Repository struct {
			Size  int64 `json:"size"`
			Delta int64 `json:"delta"`
		} `json:"repository"`
	} `json:"info"`
	Database struct {
		ID      int `json:"id"`
		RepoKey int `json:"repo-key"`
	} `json:"database"`
	// Error is a bool in the releases this was written against and was a
	// string in older ones, so it is read as whatever it is and turned into
	// words here rather than refused.
	Error any `json:"error"`
}

// readPgBackRest asks pgBackRest what it holds. info is the only command it
// is ever asked, and --output=json the only form: nothing here starts,
// expires, prunes or checks a backup, and there is no code path that could.
func (r BackupReader) readPgBackRest(ctx context.Context, declared DeclaredBackup) Backup {
	args := PgBackRestArgs(declared)
	backup := Backup{
		Observation: r.observe(declared.Name, ToolPgBackRest),
		Tool:        ToolPgBackRest,
		Copies:      []Copy{},
	}
	path, out, reason, detail := r.runTool(ctx, ToolPgBackRest, args)
	if path != "" {
		backup.Source = sanitizeText(strings.Join(append([]string{path}, args...), " "))
	}
	if reason != "" {
		return r.unreadable(backup, reason, detail)
	}
	var stanzas []pgBackRestStanza
	if err := json.Unmarshal(out, &stanzas); err != nil {
		return r.unreadable(backup, ReasonMalformed, "")
	}
	// A stanza the declaration did not name is another source's evidence.
	// Without --stanza, pgBackRest answers for every stanza it knows.
	if declared.Stanza != "" {
		stanzas = keepStanza(stanzas, declared.Stanza)
		if len(stanzas) == 0 {
			return r.unreadable(backup, ReasonNotConfigured, "pgbackrest knows no such stanza")
		}
	}
	var copies []Copy
	var repositories, toolErrors []string
	for _, stanza := range stanzas {
		if stanza.Status.Code != 0 {
			toolErrors = append(toolErrors, fmt.Sprintf("%s: %s", stanza.Name, stanza.Status.Message))
		}
		for _, repo := range stanza.Repo {
			repositories = append(repositories, fmt.Sprintf("repo%d", repo.Key))
			if repo.Status.Code != 0 && repo.Status.Message != stanza.Status.Message {
				toolErrors = append(toolErrors, fmt.Sprintf("%s repo%d: %s", stanza.Name, repo.Key, repo.Status.Message))
			}
		}
		for _, entry := range stanza.Backup {
			copies = append(copies, pgBackRestCopy(stanza, entry))
		}
	}
	backup.Repository = sanitizeText(strings.Join(repositories, ", "))
	backup.ToolError = sanitizeText(strings.Join(toolErrors, "; "))
	backup.Copies, backup.CopiesTruncated = newestCopies(copies)
	if backup.Copies == nil {
		backup.Copies = []Copy{}
	}
	return r.read(backup)
}

// PgBackRestArgs is the whole argument list, so a test can assert it and a
// future edit that slips another command in has to change a tested value.
func PgBackRestArgs(declared DeclaredBackup) []string {
	args := []string{"info", "--output=json"}
	if declared.Stanza != "" {
		args = append(args, "--stanza="+declared.Stanza)
	}
	if declared.ConfigPath != "" {
		args = append(args, "--config="+declared.ConfigPath)
	}
	return args
}

func keepStanza(stanzas []pgBackRestStanza, name string) []pgBackRestStanza {
	var kept []pgBackRestStanza
	for _, stanza := range stanzas {
		if stanza.Name == name {
			kept = append(kept, stanza)
		}
	}
	return kept
}

func pgBackRestCopy(stanza pgBackRestStanza, entry pgBackRestBackup) Copy {
	made := Copy{
		ID:         entry.Label,
		Type:       entry.Type,
		StartedAt:  unixTime(entry.Timestamp.Start),
		FinishedAt: unixTime(entry.Timestamp.Stop),
		Repository: fmt.Sprintf("repo%d", repoKey(stanza, entry)),
		Error:      pgBackRestError(entry.Error),
	}
	// The size reported is the space this copy takes in the repository,
	// which is what an operator plans a restore target and a retention
	// window around. info.size, the size of the cluster when the copy was
	// taken, has nowhere to go in Copy.
	if size := entry.Info.Repository.Size; size > 0 {
		made.SizeBytes = &size
	}
	return made
}

// repoKey is which repository a copy is in. pgBackRest only says per backup
// once it can hold several repositories; before that there was one.
func repoKey(stanza pgBackRestStanza, entry pgBackRestBackup) int {
	if entry.Database.RepoKey != 0 {
		return entry.Database.RepoKey
	}
	if len(stanza.Repo) == 1 {
		return stanza.Repo[0].Key
	}
	return 1
}

// pgBackRestError turns what pgBackRest says about one backup into words.
// A bare true says the run logged errors without saying which, and saying
// so plainly is better than reporting "true".
func pgBackRestError(raw any) string {
	switch value := raw.(type) {
	case bool:
		if value {
			return "pgbackrest recorded an error in this backup"
		}
	case string:
		return sanitizeText(value)
	case float64:
		if value != 0 {
			return "pgbackrest recorded error " + strconv.FormatFloat(value, 'f', -1, 64) + " in this backup"
		}
	}
	return ""
}

func unixTime(seconds int64) *time.Time {
	if seconds <= 0 {
		return nil
	}
	at := time.Unix(seconds, 0).UTC()
	return &at
}
