package actuator

import (
	"fmt"
	"os"
	"path/filepath"
)

// Writing something down so that a power cut cannot lose it.
//
// A fence is often followed, within seconds and on purpose, by the one thing
// it was asked for: the power to that server being cut. A file that was
// written but not synced, and a rename that was made but whose directory was
// not synced, are both gone after that. What is left on the host is a unit
// held down by a mask with nothing to say who put it there, which is the one
// state this helper must never leave behind.
//
// So everything the actuator must not lose is written to a temporary name,
// synced, renamed, and then the directory holding it is synced too. The last
// step is the one that is easy to leave out and the one that matters most
// here: a rename is a change to the directory, and a directory that was never
// synced can come back from a power cut with neither name in it.

// syncFile and syncDirectory are variables so a test can count what was
// synced. Durability has no behaviour to observe short of cutting the power to
// the machine, so the mechanism itself is what a test can hold, and these two
// names are the whole of the mechanism.
var (
	syncFile      = func(file *os.File) error { return file.Sync() }
	syncDirectory = func(dir string) error {
		handle, err := os.Open(dir)
		if err != nil {
			return err
		}
		defer handle.Close()
		return syncFile(handle)
	}
)

// writeDurably puts data at path so that after it returns, a machine that
// loses power has either the whole file or the file that was there before, and
// never a truncated one or a missing directory entry.
func writeDurably(path string, data []byte, perm os.FileMode) error {
	temp := path + ".tmp"
	if err := writeAndSync(temp, data, perm); err != nil {
		_ = os.Remove(temp)
		return err
	}
	if err := os.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
		return err
	}
	// The rename is a change to the directory, not to either file.
	if err := syncDirectory(filepath.Dir(path)); err != nil {
		return fmt.Errorf("%s could not be synced, so %s may not survive a power cut: %w", filepath.Dir(path), filepath.Base(path), err)
	}
	return nil
}

func writeAndSync(path string, data []byte, perm os.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := syncFile(file); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

// makeDirDurably creates a directory and syncs its parent, so the directory
// itself is not the thing a power cut takes away.
func makeDirDurably(dir string, perm os.FileMode) error {
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	if err := os.MkdirAll(dir, perm); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(dir))
}
