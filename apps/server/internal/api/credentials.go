package api

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// A management controller's login, a TSIG key and a webhook's token are the
// first secrets of their kind this product holds. They live in a directory on
// the KloudView server's own host, one file per credential, and a record names
// one by reference.
//
// Not the database, and the reason is what the database is: it is snapshotted
// to state.json, replicated to the recovery site, included in a backup, and
// written out whole by the configuration export. A password that can cut the
// power to a bank's primary must not travel in any of those, and must be
// rotatable without a migration. A file is read by the server's own account and
// by root, is not in any copy of the database, and is rotated by writing it.
//
// Nothing read here ever reaches the browser, an API answer, a log line, an
// audit record, runbook text, an export or an error message. What the API may
// say about a credential is its reference and whether it resolves, which is
// what credentialState carries.

// credentialDirSetting is the environment variable that names the directory. It
// is in the refusal an operator reads, so the answer to "where do I put it" is
// never a search.
const credentialDirSetting = "KLOUDVIEW_CREDENTIAL_DIR"

// credentialFileLimit is the largest credential file this server reads. A
// login is two lines and a certificate authority is a few kilobytes; anything
// past this is a file that was pointed at the wrong thing.
const credentialFileLimit = 64 << 10

// credentialRefPattern is what a reference may be: a plain lowercase name. A
// reference is joined to the directory, so anything with a separator, a dot or
// a space in it is refused before a file is opened.
var credentialRefPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// credentialStore reads the directory. An empty dir is a server with none
// configured, which is not an error at start-up: it refuses at the moment a
// credential is actually wanted, naming the setting.
type credentialStore struct{ dir string }

// credentialLogin is a username and a password, as a controller wants them.
type credentialLogin struct{ Username, Password string }

// credentialState is everything the API may say about a credential.
type credentialState struct {
	Ref      string `json:"ref"`
	Resolves bool   `json:"resolves"`
	// Problem is why it does not resolve, in words for whoever has to fix it:
	// a missing file, a loose mode, a name that is not a name. Never anything
	// about what the file holds.
	Problem string `json:"problem,omitempty"`
}

// read is the one way bytes leave the directory. Every check that makes the
// directory trustworthy is here, so no caller can skip one.
func (c credentialStore) read(ref string) ([]byte, error) {
	if !credentialRefPattern.MatchString(ref) {
		return nil, fmt.Errorf("a credential reference is 1 to 64 characters of lowercase letters, digits, _ and -, and %q is not", ref)
	}
	if strings.TrimSpace(c.dir) == "" {
		return nil, fmt.Errorf("this server holds no credentials: set %s to the directory they are kept in", credentialDirSetting)
	}
	if err := c.checkDirectory(); err != nil {
		return nil, err
	}
	path := filepath.Join(c.dir, ref)
	// Lstat, not Stat: a symlink is a file somewhere else with modes of its
	// own, and the modes checked below would be the link's rather than the
	// file's.
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("credential %s is not in %s", ref, c.dir)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("credential %s in %s is not a plain file; a link is a file somewhere else, with modes of its own", ref, c.dir)
	}
	if problem := looseMode(info.Mode().Perm()); problem != "" {
		return nil, fmt.Errorf("credential %s has mode %04o, and %s; give it mode 0640 owned by root with the group this server runs as",
			ref, info.Mode().Perm(), problem)
	}
	if info.Size() > credentialFileLimit {
		return nil, fmt.Errorf("credential %s is larger than the %d bytes a credential file may be", ref, credentialFileLimit)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("credential %s in %s could not be opened", ref, c.dir)
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, credentialFileLimit+1))
	if err != nil {
		return nil, fmt.Errorf("credential %s in %s could not be read", ref, c.dir)
	}
	if len(body) > credentialFileLimit {
		return nil, fmt.Errorf("credential %s is larger than the %d bytes a credential file may be", ref, credentialFileLimit)
	}
	return body, nil
}

// checkDirectory refuses a directory other accounts can write. A credential in
// one of those is a credential anybody can replace, so every read from it is
// refused rather than the next read being the one that notices.
func (c credentialStore) checkDirectory() error {
	info, err := os.Stat(c.dir)
	if err != nil {
		return fmt.Errorf("the credential directory %s named by %s is not there", c.dir, credentialDirSetting)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s names %s, which is not a directory", credentialDirSetting, c.dir)
	}
	if problem := looseMode(info.Mode().Perm()); problem != "" {
		return fmt.Errorf("the credential directory %s has mode %04o, and %s; give it mode 0750 owned by root with the group this server runs as",
			c.dir, info.Mode().Perm(), problem)
	}
	return nil
}

// looseMode names the permission that makes a credential untrustworthy, empty
// where there is none. Group read is allowed and is how the normal deployment
// works: the file is owned by root and the group this server runs as. Anything
// the world can read, and anything a group can write, is not.
func looseMode(mode os.FileMode) string {
	switch {
	case mode&0o004 != 0:
		return "any account on this host can read it"
	case mode&0o002 != 0:
		return "any account on this host can replace it"
	case mode&0o001 != 0:
		return "it is marked executable for everyone"
	case mode&0o020 != 0:
		return "its group can replace it"
	default:
		return ""
	}
}

// fields reads a credential file as key=value lines. A key that is not asked
// for is refused rather than ignored, so a typo is found when the credential is
// saved rather than on a disaster day.
//
// No value appears in any error this returns. The errors reach an API answer
// and the log.
func (c credentialStore) fields(ref string, required, optional []string) (map[string]string, error) {
	body, err := c.read(ref)
	if err != nil {
		return nil, err
	}
	fields := map[string]string{}
	for number, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if !found {
			return nil, fmt.Errorf("credential %s line %d is not a key=value pair", ref, number+1)
		}
		key = strings.TrimSpace(key)
		if !slices.Contains(required, key) && !slices.Contains(optional, key) {
			return nil, fmt.Errorf("credential %s names %q, which is not one of %s", ref, key, strings.Join(append(slices.Clone(required), optional...), ", "))
		}
		fields[key] = strings.TrimSpace(value)
	}
	for _, key := range required {
		if fields[key] == "" {
			return nil, fmt.Errorf("credential %s does not name a %s", ref, key)
		}
	}
	return fields, nil
}

// login is a controller's username and password.
func (c credentialStore) login(ref string) (credentialLogin, error) {
	fields, err := c.fields(ref, []string{"username", "password"}, nil)
	if err != nil {
		return credentialLogin{}, err
	}
	return credentialLogin{Username: fields["username"], Password: fields["password"]}, nil
}

// pem is a certificate authority, read as it stands.
func (c credentialStore) pem(ref string) ([]byte, error) {
	body, err := c.read(ref)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(string(body), "-----BEGIN") {
		return nil, fmt.Errorf("credential %s does not hold a PEM certificate", ref)
	}
	return body, nil
}

// describe is what the API says about a credential: its reference, and whether
// this server can read it. It reads the file to answer, and keeps none of it.
func (c credentialStore) describe(ref string) credentialState {
	state := credentialState{Ref: ref}
	if _, err := c.read(ref); err != nil {
		state.Problem = err.Error()
		return state
	}
	state.Resolves = true
	return state
}
