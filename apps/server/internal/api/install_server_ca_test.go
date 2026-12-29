package api

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// installServerCA runs the installer's option parsing and its CA install as
// they run on a host under root, against a scratch root. It returns the path
// the agent would be given, what the operator was told, and whether the
// installer stopped.
func installServerCA(t *testing.T, root string, args ...string) (serverCA, told string, stopped bool) {
	t.Helper()
	script := installOptionsScript + serverCAScript + `
parse_options "$@"
install_server_ca "$ROOT"
echo "$server_ca"
`
	cmd := exec.Command("sh", append([]string{"-eu", "-c", script, "install"}, args...)...)
	cmd.Env = append(os.Environ(), "ROOT="+root)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if _, isExit := err.(*exec.ExitError); isExit {
		return "", stderr.String(), true
	}
	if err != nil {
		t.Fatalf("installer CA step %v failed: %v", args, err)
	}
	return strings.TrimSpace(string(out)), stderr.String(), false
}

func writeCA(t *testing.T, body string) (path, fingerprint string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "server-ca.pem")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	return path, hex.EncodeToString(sum[:])
}

const examplePEM = "-----BEGIN CERTIFICATE-----\nMIIBexample\n-----END CERTIFICATE-----\n"

// The fingerprint is the whole point: the operator pastes it from somewhere
// the network cannot reach, so it is what decides whether the PEM is this
// site's CA. A wrong one installs nothing, because once the file is in place
// every later download would be verified against it.
func TestInstallerRejectsAWrongCAFingerprintBeforeTrustingTheFile(t *testing.T) {
	path, fingerprint := writeCA(t, examplePEM)
	root := t.TempDir()

	wrong := strings.Repeat("0", len(fingerprint))
	_, told, stopped := installServerCA(t, root, "tok", "--ca-file", path, "--ca-sha256", wrong)
	if !stopped {
		t.Fatal("a CA whose fingerprint does not match was accepted")
	}
	if !strings.Contains(told, "fingerprint mismatch") {
		t.Fatalf("the refusal does not say why: %q", told)
	}
	if _, err := os.Stat(filepath.Join(root, "etc/kloudview/server-ca.pem")); !os.IsNotExist(err) {
		t.Fatal("the refused CA was installed anyway")
	}

	// The matching fingerprint installs it, in either letter case and with the
	// colons openssl prints.
	for _, given := range []string{fingerprint, strings.ToUpper(fingerprint), colonise(fingerprint)} {
		root := t.TempDir()
		serverCA, _, stopped := installServerCA(t, root, "tok", "--ca-file", path, "--ca-sha256", given)
		if stopped {
			t.Fatalf("%s: the matching fingerprint was refused", given)
		}
		if serverCA != "/etc/kloudview/server-ca.pem" {
			t.Fatalf("%s: the agent was given %q", given, serverCA)
		}
		installed, err := os.ReadFile(filepath.Join(root, "etc/kloudview/server-ca.pem"))
		if err != nil {
			t.Fatal(err)
		}
		if string(installed) != examplePEM {
			t.Fatalf("%s: the installed PEM is not the one that was checked", given)
		}
		info, err := os.Stat(filepath.Join(root, "etc/kloudview/server-ca.pem"))
		if err != nil {
			t.Fatal(err)
		}
		// Readable by the unprivileged agent account, writable by nobody but
		// the root that installed it: a CA the agent could rewrite pins nothing.
		if info.Mode().Perm() != 0o644 {
			t.Fatalf("%s: the CA is mode %04o", given, info.Mode().Perm())
		}
	}
}

func colonise(fingerprint string) string {
	var pairs []string
	for i := 0; i+2 <= len(fingerprint); i += 2 {
		pairs = append(pairs, fingerprint[i:i+2])
	}
	return strings.Join(pairs, ":")
}

// A fetched CA is only as good as the fingerprint checking it, so the fetch is
// refused without one rather than quietly trusting whatever answered.
func TestInstallerRefusesAFetchedCAWithNoFingerprint(t *testing.T) {
	_, told, stopped := installServerCA(t, t.TempDir(), "tok", "--ca-url", "https://kv.example/server-ca.pem")
	if !stopped {
		t.Fatal("--ca-url without --ca-sha256 was accepted")
	}
	if !strings.Contains(told, "--ca-sha256") {
		t.Fatalf("the refusal does not name what is missing: %q", told)
	}
}

// A file the operator placed themselves is taken without one, because they
// already decided it, but they are told the check did not happen.
func TestInstallerWarnsWhenAPlacedCAIsNotChecked(t *testing.T) {
	path, _ := writeCA(t, examplePEM)
	serverCA, told, stopped := installServerCA(t, t.TempDir(), "tok", "--ca-file", path)
	if stopped {
		t.Fatalf("a placed CA with no fingerprint was refused: %q", told)
	}
	if serverCA == "" {
		t.Fatal("a placed CA was not installed")
	}
	if !strings.Contains(told, "--ca-sha256") {
		t.Fatalf("the missing check was not reported: %q", told)
	}
}

// Something that is not a certificate would leave the agent refusing to start
// on a CA it cannot parse, so the installer catches it here instead.
func TestInstallerRefusesACAThatHoldsNoCertificate(t *testing.T) {
	path, fingerprint := writeCA(t, "this is not a certificate\n")
	_, told, stopped := installServerCA(t, t.TempDir(), "tok", "--ca-file", path, "--ca-sha256", fingerprint)
	if !stopped {
		t.Fatal("a file with no PEM certificate was installed as a CA")
	}
	if !strings.Contains(told, "no PEM certificate") {
		t.Fatalf("the refusal does not say why: %q", told)
	}
}

func TestInstallerTakesNoCAByDefault(t *testing.T) {
	serverCA, told, stopped := installServerCA(t, t.TempDir(), "tok")
	if stopped || serverCA != "" || told != "" {
		t.Fatalf("a plain install pinned %q, said %q, stopped=%v", serverCA, told, stopped)
	}
	// A fingerprint with nothing to check is a typo, not a silent no-op.
	if _, _, stopped := installServerCA(t, t.TempDir(), "tok", "--ca-sha256", "abc"); !stopped {
		t.Fatal("--ca-sha256 with no CA was ignored")
	}
}

// insecureHTTPOptin runs the installer's plain-http decision as it runs on a
// host, for a server reached at url.
func insecureHTTPOptin(t *testing.T, url string) (optIn string, told string) {
	t.Helper()
	script := serverCAScript + `
remote_notes=""
insecure_http_optin "$URL"
echo "$allow_insecure_http"
printf '%s' "$remote_notes"
`
	cmd := exec.Command("sh", "-eu", "-c", script)
	cmd.Env = append(os.Environ(), "URL="+url)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("the plain-http decision for %s failed: %v", url, err)
	}
	optIn, told, _ = strings.Cut(string(out), "\n")
	return optIn, told
}

// An existing fleet runs on http. The installer has to write the opt-in there
// or the agent it just installed refuses to start and the host goes dark, and
// it has to say so loudly, including that a script served over http is not
// something to trust in the first place.
func TestInstallerWritesTheHTTPOptInAndSaysSo(t *testing.T) {
	for _, url := range []string{"http://192.0.2.10:9080", "http://kv.example.com", "http://127.0.0.1:9080"} {
		optIn, told := insecureHTTPOptin(t, url)
		if optIn != "true" {
			t.Fatalf("%s: KLOUDVIEW_ALLOW_INSECURE_HTTP would be %q, so the agent would not start", url, optIn)
		}
		for _, says := range []string{"KLOUDVIEW_ALLOW_INSECURE_HTTP=true", "anyone on the path", "nothing in it can be trusted"} {
			if !strings.Contains(told, says) {
				t.Fatalf("%s: the warning does not mention %q: %q", url, says, told)
			}
		}
	}
	optIn, told := insecureHTTPOptin(t, "https://kv.example.com")
	if optIn != "false" {
		t.Fatalf("https: KLOUDVIEW_ALLOW_INSECURE_HTTP = %q", optIn)
	}
	if told != "" {
		t.Fatalf("https: warned about nothing: %q", told)
	}
}

// What the generated script does with the two, read from the script itself:
// the download has to use the CA, and agent.env has to carry both settings.
func TestInstallScriptUsesTheCAForItsDownloadsAndWritesBothSettings(t *testing.T) {
	body := installScriptBody(t)
	for _, want := range []string{
		`curl -fsSL --cacert "$server_ca" -o "$tmp" "$server_url/api/v1/agent-releases/$arch"`,
		"KLOUDVIEW_ALLOW_INSECURE_HTTP=$allow_insecure_http",
		`echo "KLOUDVIEW_SERVER_CA=$server_ca" >> /etc/kloudview/agent.env`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the script is missing %q", want)
		}
	}
	// The CA has to be in place before the download it verifies.
	if strings.Index(body, `install_server_ca ""`) > strings.Index(body, "agent-releases/$arch") {
		t.Error("the binary is downloaded before the CA that would verify it is installed")
	}
}
