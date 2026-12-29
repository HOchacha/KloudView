package actuator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// What a file restore proves, and what it does not.
//
// A database restore can be asked whether it opens, which is a question only a
// database can answer about itself. A pile of files cannot be asked anything,
// so a file drill proves two narrower things and says so:
//
//  1. The repository verifies. restic reads back a share of its own packs and
//     checks each one against the hash it is named after, which is the
//     repository's own verification and not this product's opinion of it.
//  2. A declared sample came back as the repository says it was. For each
//     named file, what is now on disk is compared with what restic's own
//     listing of the snapshot says that file was: the same size and the same
//     modification time.
//
// What neither proves is that an application reads what came back. There is
// no format here to open and no schema to query, so a file restore's verdict
// rests on the repository's own integrity and on the sample, and the record
// says that in those words.

// drillReadDataSubset is how much of the repository restic is asked to read
// back and hash. A whole-repository read is hours on a real repository and a
// drill is bounded by its own declared seconds, so a share is what fits.
// Chosen, and the record says so: nothing in any reference quantifies it.
const drillReadDataSubset = "5%"

// resticArguments are the ones every restic run in a drill carries.
//
// --no-cache is not an optimisation. restic keeps a cache of the repository's
// index and metadata under the running account's home directory, which is
// outside the drill directory and so would survive the clean-up: a drill is
// held to leaving no copy of anything behind, and metadata derived from
// customer data is a copy of something. It also means a drill does not need a
// home directory at all, which an account that exists only to run drills
// should not have.
//
// --no-lock is the restic half of "a drill does not write to the repository it
// restores from". restic takes a lock on the repository for a read as well as
// for a write -- `snapshots`, `ls`, `check` and `restore` all do -- and a lock
// is a file written into the repository. The repository is a live backup
// repository, and a drill that writes into it has reached outside its own
// directory by the tool's own design. Measured: with the repository read-only,
// a `restic snapshots` without this retried the lock write silently until it
// was killed, which is how this was found at all. A drill reads a copy; it
// never takes a lock on the thing production depends on, and because it never
// writes, there is nothing for a lock to protect.
func resticArguments(drill DeclaredDrill) []string {
	args := []string{"--no-cache", "--no-lock", "--repository-file=" + drill.RepositoryFile}
	if drill.PasswordFile != "" {
		args = append(args, "--password-file="+drill.PasswordFile)
	}
	return args
}

// resticListing is one entry of restic's own listing of a snapshot. restic
// writes one JSON object per line, the first of which is the snapshot itself
// rather than a file.
type resticListing struct {
	Type       string    `json:"type"`
	StructType string    `json:"struct_type"`
	Path       string    `json:"path"`
	Size       int64     `json:"size"`
	ModTime    time.Time `json:"mtime"`
}

// checkResticSample verifies the repository and compares the declared sample
// against restic's own account of the snapshot.
func (h *hostOps) checkResticSample(ctx context.Context, drill DeclaredDrill, record *DrillRecord) error {
	args := resticArguments(drill)

	// The repository's own verification. A restore of a repository that does
	// not verify is a restore of whatever the repository happens to hold.
	if _, err := h.sandboxed(ctx, drill, drillUnitTool, "check", h.drills.restic,
		append(slices.Clone(args), "check", "--read-data-subset="+drillReadDataSubset)...); err != nil {
		record.Checks = append(record.Checks, DrillCheckOutcome{
			Check: DrillCheckRepository, Target: record.Copy, Passed: false,
			Detail: "restic read back " + drillReadDataSubset + " of its own packs and reported: " + clip(err.Error()),
		})
		return fmt.Errorf("the repository did not verify: %v", err)
	}
	record.Checks = append(record.Checks, DrillCheckOutcome{
		Check: DrillCheckRepository, Target: record.Copy, Passed: true,
		Detail: "restic read back " + drillReadDataSubset + " of its own packs and each hashed to the name it is stored under" +
			"; that the share it read is sound, not that the rest of the repository is",
	})

	listed, err := h.sandboxed(ctx, drill, drillUnitTool, "list", h.drills.restic,
		append(slices.Clone(args), "ls", "--json", record.Copy)...)
	if err != nil {
		return fmt.Errorf("restic would not list what %s holds: %v", record.Copy, err)
	}
	inSnapshot, err := resticFiles(listed)
	if err != nil {
		return err
	}
	for _, path := range drill.Sample {
		if err := h.compareResticSample(drill, path, inSnapshot, record); err != nil {
			return err
		}
	}
	return nil
}

// compareResticSample holds one restored file to what the snapshot says it
// was.
func (h *hostOps) compareResticSample(drill DeclaredDrill, path string, inSnapshot map[string]resticListing, record *DrillRecord) error {
	want, listed := inSnapshot[path]
	if !listed {
		record.Checks = append(record.Checks, DrillCheckOutcome{
			Check: DrillCheckSample, Target: path, Passed: false,
			Detail: "the snapshot does not hold " + path + " at all, so the repository does not protect what this drill was declared to find in it",
		})
		return fmt.Errorf("%s is not in the snapshot this drill restored", path)
	}
	// restic restores a path into the target as the path it had, so a file at
	// /srv/ledger/x comes back at <target>/srv/ledger/x.
	restored := drill.DataDir() + path
	info, err := os.Lstat(restored)
	switch {
	case os.IsNotExist(err):
		record.Checks = append(record.Checks, DrillCheckOutcome{
			Check: DrillCheckSample, Target: path, Passed: false,
			Detail: "the snapshot holds " + path + " and the restore did not write it",
		})
		return fmt.Errorf("%s is in the snapshot and was not restored", path)
	case err != nil:
		return fmt.Errorf("%s could not be read after the restore: %v", path, err)
	case !info.Mode().IsRegular():
		record.Checks = append(record.Checks, DrillCheckOutcome{
			Check: DrillCheckSample, Target: path, Passed: false,
			Detail: "what came back at " + path + " is not a plain file",
		})
		return fmt.Errorf("%s came back as something other than a plain file", path)
	}
	var wrong []string
	if info.Size() != want.Size {
		wrong = append(wrong, fmt.Sprintf("it is %d bytes and the snapshot says %d", info.Size(), want.Size))
	}
	// To the second. restic records a modification time with nanoseconds and a
	// filesystem that keeps fewer is a filesystem, not a bad restore.
	if !info.ModTime().Truncate(time.Second).Equal(want.ModTime.Truncate(time.Second)) {
		wrong = append(wrong, "its modification time is not the one the snapshot records")
	}
	if len(wrong) > 0 {
		record.Checks = append(record.Checks, DrillCheckOutcome{
			Check: DrillCheckSample, Target: path, Passed: false,
			Detail: "what came back at " + path + " is not what the snapshot says it was: " + strings.Join(wrong, "; "),
		})
		return fmt.Errorf("%s came back differently from what the repository says it holds: %s", path, strings.Join(wrong, "; "))
	}
	record.Checks = append(record.Checks, DrillCheckOutcome{
		Check: DrillCheckSample, Target: path, Passed: true,
		Detail: "what came back at " + path + " is " + strconv.FormatInt(info.Size(), 10) +
			" bytes with the modification time restic's own listing of the snapshot records" +
			"; that this file came back as the repository says it was, not that its contents mean anything to the application that wrote it",
	})
	return nil
}

// resticFiles is restic's own listing of a snapshot, by path. One JSON object
// per line, the first of which describes the snapshot and not a file.
func resticFiles(output string) (map[string]resticListing, error) {
	files := map[string]resticListing{}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var entry resticListing
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			return nil, fmt.Errorf("restic's own listing of the snapshot could not be read: %w", err)
		}
		if entry.StructType == "snapshot" || entry.Path == "" {
			continue
		}
		if entry.Type != "file" {
			continue
		}
		files[entry.Path] = entry
	}
	if len(files) == 0 {
		return nil, errors.New("restic listed no file at all in the snapshot this drill restored")
	}
	return files, nil
}
