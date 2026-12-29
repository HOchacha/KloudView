package protection

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"time"
)

// ResultFileVersion is the only result file version this agent reads. A
// file that says anything else is malformed and not guessed at: the whole
// point of the version is that a reader never half-reads a document written
// against a format it does not have.
const ResultFileVersion = 1

// VerificationResults are what a result file may say about reading a copy
// back. none is a copy nobody has verified, which is a fact and not a
// failure; the field being absent altogether means the tool says nothing
// about verification at all.
var VerificationResults = []string{"passed", "failed", "none"}

// resultFileDocument is the small versioned JSON document any backup tool
// or script writes after a run, for the products KloudView does not read
// directly. Unknown fields are refused: the version is how the format
// grows, and a field this agent does not know is a file written against a
// format this agent does not have.
//
//	{
//	  "version": 1,
//	  "source": "tape-nightly",
//	  "id": "JOB-20261227-0001",
//	  "type": "full",
//	  "startedAt": "2026-12-27T22:00:11Z",
//	  "finishedAt": "2026-12-27T22:41:03Z",
//	  "result": "ok",
//	  "error": "",
//	  "sizeBytes": 824633720832,
//	  "covers": {"paths": ["/export/share"], "database": "corebank"},
//	  "location": {"site": "dr-site-b", "medium": "tape"},
//	  "deletable": false,
//	  "verification": {"result": "passed", "at": "2026-12-27T23:05:00Z"}
//	}
//
// source must be the name the declaration gave this source. A file that
// names another source is refused, because a declaration pointing at the
// wrong file would otherwise report one backup's evidence under another
// backup's name.
type resultFileDocument struct {
	Version    int        `json:"version"`
	Source     string     `json:"source"`
	ID         string     `json:"id"`
	Type       string     `json:"type"`
	StartedAt  *time.Time `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt"`
	Result     string     `json:"result"`
	Error      string     `json:"error"`
	SizeBytes  *int64     `json:"sizeBytes"`
	Covers     struct {
		Paths    []string `json:"paths"`
		Database string   `json:"database"`
	} `json:"covers"`
	Location struct {
		Site   string `json:"site"`
		Medium string `json:"medium"`
	} `json:"location"`
	Deletable    *bool `json:"deletable"`
	Verification *struct {
		Result string     `json:"result"`
		At     *time.Time `json:"at"`
	} `json:"verification"`
}

// readResultFile reads what a backup tool or script wrote after its run. No
// command is run for one of these: the file is the evidence.
func (r BackupReader) readResultFile(declared DeclaredBackup) Backup {
	backup := Backup{
		Observation: r.observe(declared.Name, declared.Path),
		Tool:        ToolResultFile,
		Copies:      []Copy{},
	}
	raw, reason := readCappedFile(declared.Path, MaxResultFileBytes)
	if reason != "" {
		return r.unreadable(backup, reason, "")
	}
	document, err := decodeResultFile(raw, declared.Name)
	if err != nil {
		// Nothing from the document goes in the detail. A result file is
		// written by somebody else's script and this agent has no idea what
		// is in it.
		return r.unreadable(backup, ReasonMalformed, "")
	}
	// What the file says went wrong belongs to the run it describes, which
	// is the copy. ToolError is for something wrong with the source as a
	// whole, and a result file has nothing to say about that: it is one
	// run's own account of itself.
	backup.Copies = []Copy{resultFileCopy(document)}
	backup.File = r.resultFileState(document, declared.MaxAgeSeconds)
	return r.read(backup)
}

func decodeResultFile(raw []byte, name string) (resultFileDocument, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var document resultFileDocument
	if err := decoder.Decode(&document); err != nil {
		return resultFileDocument{}, errors.New("not a document this agent reads")
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return resultFileDocument{}, errors.New("followed by more data")
	}
	if document.Version != ResultFileVersion {
		return resultFileDocument{}, errors.New("not a version this agent reads")
	}
	if document.Source != name {
		return resultFileDocument{}, errors.New("names another source")
	}
	if len(document.Covers.Paths) > MaxPaths {
		return resultFileDocument{}, errors.New("covers more paths than the report holds")
	}
	for _, path := range document.Covers.Paths {
		if !filepath.IsAbs(path) {
			return resultFileDocument{}, errors.New("covers a path that is not absolute")
		}
	}
	if document.Verification != nil && !slices.Contains(VerificationResults, document.Verification.Result) {
		return resultFileDocument{}, errors.New("gives a verification result this agent does not read")
	}
	return document, nil
}

func resultFileCopy(document resultFileDocument) Copy {
	made := Copy{
		ID:         sanitizeText(document.ID),
		Type:       sanitizeText(document.Type),
		StartedAt:  document.StartedAt,
		FinishedAt: document.FinishedAt,
		SizeBytes:  document.SizeBytes,
		Result:     sanitizeText(document.Result),
		Error:      sanitizeText(document.Error),
		Covers: Covers{
			Paths:    boundedPaths(document.Covers.Paths),
			Database: sanitizeText(document.Covers.Database),
		},
		Location: Location{
			Site:   sanitizeText(document.Location.Site),
			Medium: sanitizeText(document.Location.Medium),
		},
		Deletable: document.Deletable,
	}
	if made.ID == "" {
		made.ID = sanitizeText(document.Source)
	}
	if document.Verification != nil {
		made.Verification = &Verification{Result: document.Verification.Result, At: document.Verification.At}
	}
	return made
}

// resultFileState dates the file. A finish time ahead of this agent's clock
// is reported as future-dated and nothing else is derived from it: when two
// clocks disagree, the age is the first number to be wrong, and a backup
// that looks fresh because a clock is wrong is the failure this whole
// report exists to prevent.
func (r BackupReader) resultFileState(document resultFileDocument, maxAge int64) *ResultFile {
	file := &ResultFile{
		State:         FileUndated,
		Version:       document.Version,
		WrittenAt:     document.FinishedAt,
		MaxAgeSeconds: maxAge,
	}
	if document.FinishedAt == nil {
		return file
	}
	age := int64(r.now().Sub(*document.FinishedAt).Seconds())
	file.AgeSeconds = &age
	switch {
	case age < 0:
		file.State = FileFutureDated
	case maxAge > 0 && age > maxAge:
		file.State = FileStale
	default:
		file.State = FileCurrent
	}
	return file
}
