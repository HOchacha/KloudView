package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// credentialDir is a directory with the ownership and modes the server asks
// for, holding the files a test names.
func credentialDir(t *testing.T, files map[string]string) credentialStore {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return credentialStore{dir: dir}
}

// The whole point of the directory: a controller's password is read by name
// and never travels anywhere else.
func TestACredentialIsReadFromTheDirectoryByName(t *testing.T) {
	store := credentialDir(t, map[string]string{
		"bmc-seoul": "# the Seoul row's controllers\nusername = kloudview-fence\npassword = Sgk8s!ecret\n",
	})
	credential, err := store.login("bmc-seoul")
	if err != nil {
		t.Fatal(err)
	}
	if credential.Username != "kloudview-fence" || credential.Password != "Sgk8s!ecret" {
		t.Fatalf("credential = %+v", credential)
	}
}

// A reference the directory does not hold is a refusal that names the
// reference and the directory, so an operator knows which file to create, and
// never anything about any other file.
func TestAMissingCredentialNamesTheRefAndTheDirectory(t *testing.T) {
	store := credentialDir(t, map[string]string{"bmc-seoul": "username=a\npassword=b\n"})
	_, err := store.login("bmc-busan")
	if err == nil {
		t.Fatal("a missing credential was read")
	}
	if !strings.Contains(err.Error(), "bmc-busan") || !strings.Contains(err.Error(), store.dir) {
		t.Fatalf("refusal = %q", err)
	}
	if strings.Contains(err.Error(), "bmc-seoul") {
		t.Fatalf("the refusal lists another credential: %q", err)
	}
}

// A ref that is a path is refused before anything is opened. Without this,
// "../../etc/shadow" is a credential name.
func TestACredentialRefIsAName(t *testing.T) {
	store := credentialDir(t, nil)
	for _, ref := range []string{"", "../secret", "a/b", "/etc/shadow", "Bmc", "bmc seoul", strings.Repeat("a", 65), ".hidden", "bmc.seoul"} {
		if _, err := store.login(ref); err == nil {
			t.Errorf("%q was accepted as a credential name", ref)
		}
	}
}

// A credential file anybody can read or any group can write is refused. The
// file holds a password that powers off a bank's primary; its modes are part
// of the trust, not a nicety.
func TestACredentialFileWithLooseModesIsRefused(t *testing.T) {
	for _, mode := range []os.FileMode{0o644, 0o664, 0o606, 0o620, 0o666, 0o060} {
		store := credentialDir(t, map[string]string{"bmc": "username=a\npassword=b\n"})
		if err := os.Chmod(filepath.Join(store.dir, "bmc"), mode); err != nil {
			t.Fatal(err)
		}
		_, err := store.login("bmc")
		if err == nil {
			t.Errorf("a credential file with mode %o was read", mode)
			continue
		}
		if !strings.Contains(err.Error(), "mode") {
			t.Errorf("mode %o refused with %q, which does not say the mode is the problem", mode, err)
		}
	}
}

// A symlink is a file somewhere else with modes of its own. The server reads
// the file in the directory or nothing.
func TestACredentialThatIsASymlinkIsRefused(t *testing.T) {
	store := credentialDir(t, map[string]string{"real": "username=a\npassword=b\n"})
	outside := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(outside, []byte("username=a\npassword=b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(store.dir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.login("link"); err == nil {
		t.Fatal("a symlinked credential was read")
	}
}

// A directory other users can write is a directory where anybody can replace a
// credential, so every read from it is refused.
func TestACredentialDirectoryAnybodyCanWriteIsRefused(t *testing.T) {
	store := credentialDir(t, map[string]string{"bmc": "username=a\npassword=b\n"})
	if err := os.Chmod(store.dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := store.login("bmc"); err == nil {
		t.Fatal("a credential in a world-writable directory was read")
	}
}

// No directory configured is not an error at start-up and is a plain refusal at
// the moment a credential is wanted, naming the setting to put it in.
func TestWithNoDirectoryEveryCredentialIsRefusedByName(t *testing.T) {
	store := credentialStore{}
	_, err := store.login("bmc")
	if err == nil {
		t.Fatal("a credential was read with no directory configured")
	}
	if !strings.Contains(err.Error(), credentialDirSetting) {
		t.Fatalf("refusal = %q; it does not name %s", err, credentialDirSetting)
	}
}

// A file with no password, with a key nobody reads, or far too large is
// refused: each would otherwise be found out on a disaster day.
func TestACredentialFileIsCheckedWhenItIsRead(t *testing.T) {
	for name, body := range map[string]string{
		"no password":    "username=a\n",
		"no username":    "password=b\n",
		"unknown key":    "username=a\npassword=b\nendpoint=https://192.0.2.1\n",
		"not a pair":     "username a password b\n",
		"empty value":    "username=a\npassword=\n",
		"nothing at all": "",
	} {
		store := credentialDir(t, map[string]string{"bmc": body})
		if _, err := store.login("bmc"); err == nil {
			t.Errorf("a credential file with %s was accepted", name)
		}
	}
	store := credentialDir(t, map[string]string{"big": strings.Repeat("x", credentialFileLimit+1)})
	if _, err := store.login("big"); err == nil {
		t.Error("a credential file past the size limit was read")
	}
}

// A secret must not come back in the error of a file that failed to parse,
// because that error reaches an API answer and the log.
func TestAFailedCredentialReadNeverQuotesTheFile(t *testing.T) {
	secret := "Sgk8s!ecret"
	store := credentialDir(t, map[string]string{"bmc": "password=" + secret + "\n"})
	_, err := store.login("bmc")
	if err == nil {
		t.Fatal("a credential with no username was read")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("the refusal quotes the password: %q", err)
	}
}

// A PEM trust is read the same way and by the same rules.
func TestACertificateAuthorityIsReadFromTheSameDirectory(t *testing.T) {
	store := credentialDir(t, map[string]string{"bmc-ca": "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"})
	pem, err := store.pem("bmc-ca")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(pem), "-----BEGIN CERTIFICATE-----") {
		t.Fatalf("pem = %q", pem)
	}
	if _, err := store.pem("missing"); err == nil {
		t.Fatal("a missing CA was read")
	}
}

// What the API may say about a credential: the ref and whether it resolves.
// Never a byte of it.
func TestACredentialReportsOnlyItsNameAndWhetherItResolves(t *testing.T) {
	store := credentialDir(t, map[string]string{"bmc": "username=kloudview\npassword=Sgk8s!ecret\n"})
	held := store.describe("bmc")
	if held.Ref != "bmc" || !held.Resolves || held.Problem != "" {
		t.Fatalf("describe = %+v", held)
	}
	missing := store.describe("nowhere")
	if missing.Resolves || missing.Problem == "" {
		t.Fatalf("describe of a missing credential = %+v", missing)
	}
	if strings.Contains(plainJSON(held)+plainJSON(missing), "Sgk8s!ecret") {
		t.Fatal("a described credential carries the secret")
	}
}
