package api

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// installScriptBody serves the script the way an operator would fetch it.
func installScriptBody(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "kloudview-agent-linux-amd64"), []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	server := New(store.NewMemory(), "token", "").WithAgentReleases(dir, "1.0.0")
	recorder := httptest.NewRecorder()
	server.agentInstallScript(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/agent-install.sh", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	return recorder.Body.String()
}

func TestAgentInstallScript(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "kloudview-agent-linux-amd64"), []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	server := New(store.NewMemory(), "token", "").WithAgentReleases(dir, "1.0.0").
		WithInstallOrigin("", []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/agent-install.sh", nil)
	request.Host = "kloudview.internal"
	request.Header.Set("X-Forwarded-Proto", "https")
	server.agentInstallScript(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	body := recorder.Body.String()
	for _, want := range []string{
		"server_url='https://kloudview.internal'",
		"$server_url/api/v1/agent-releases/$arch",
		"KLOUDVIEW_SERVER_URL=$server_url",
		"amd64) want=",
		"checksum mismatch",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("script is missing %q", want)
		}
	}
	// The token is an argument, never baked into the served script.
	if strings.Contains(body, "KLOUDVIEW_ENROLLMENT_TOKEN=token") {
		t.Error("the script embeds a token")
	}
}

func TestAgentInstallScriptNeedsReleases(t *testing.T) {
	server := New(store.NewMemory(), "token", "")
	recorder := httptest.NewRecorder()
	server.agentInstallScript(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/agent-install.sh", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 when no build is available", recorder.Code)
	}
}

// The agent runs unprivileged, so what it can read is decided by group
// membership. Without these the agent starts, reports counters of zero, and
// looks like a quiet node rather than a blind one.
func TestAgentInstallScriptGrantsCollectionAccess(t *testing.T) {
	body := installScriptBody(t)
	for _, want := range []string{
		"systemd-journal",
		"adm",
		"docker",
		"SupplementaryGroups=$extra",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("install script is missing %q", want)
		}
	}
	// The unit heredoc must expand $extra, so it cannot be quoted.
	if strings.Contains(body, "<<'UNIT'") {
		t.Error("the unit heredoc is quoted, so SupplementaryGroups stays literal")
	}
	// systemd parses SupplementaryGroups= as a space-separated list. A comma
	// separated one is read as a single group name and the unit dies 216/GROUP.
	if strings.Contains(body, "paste -sd, -") {
		t.Error("the group list is comma separated, which systemd rejects")
	}
}

func TestAgentInstallScriptIsValidShell(t *testing.T) {
	body := installScriptBody(t)
	path := filepath.Join(t.TempDir(), "install.sh")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command("sh", "-n", path).CombinedOutput()
	if err != nil {
		t.Fatalf("generated script is not valid shell: %v\n%s", err, output)
	}
}

// A redeploy re-runs the installer against a host already running the agent.
// Both steps that break on a second run are pinned here.
func TestAgentInstallScriptIsRerunnable(t *testing.T) {
	body := installScriptBody(t)
	// Overwriting a running executable in place fails with ETXTBSY.
	if !strings.Contains(body, "kloudview-agent.new") ||
		!strings.Contains(body, "mv -f /var/lib/kloudview/bin/kloudview-agent.new /var/lib/kloudview/bin/kloudview-agent") {
		t.Error("the binary is written in place rather than renamed over")
	}
	// enable --now leaves an already-active unit running the previous binary.
	if strings.Contains(body, "systemctl enable --now") {
		t.Error("a re-run would not pick up the new binary")
	}
	if !strings.Contains(body, "systemctl restart kloudview-agent") {
		t.Error("the unit is never restarted")
	}
	// The stored identity is what keeps a re-run from registering a second agent.
	for _, forbidden := range []string{
		"rm -f /var/lib/kloudview/agent.json",
		"rm /var/lib/kloudview/agent.json",
		"> /var/lib/kloudview/agent.json",
	} {
		if strings.Contains(body, forbidden) {
			t.Errorf("the installer destroys the stored identity: %q", forbidden)
		}
	}
}

// remoteControl runs the installer's option parsing and its terminal and
// auto-update decision as they run on a host under root, for a server reached
// at url. It returns what the host gets and what the operator is told.
func remoteControl(t *testing.T, root, url string, args ...string) (terminal, autoUpdate bool, told string) {
	t.Helper()
	script := installOptionsScript + remoteControlScript + `
parse_options "$@"
remote_control "$ROOT" "$URL"
echo "$want_terminal $want_auto_update"
printf '%s' "$remote_notes"
`
	cmd := exec.Command("sh", append([]string{"-eu", "-c", script, "install"}, args...)...)
	cmd.Env = append(os.Environ(), "ROOT="+root, "URL="+url)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("installer options %v failed: %v\n%s", args, err, out)
	}
	settings, told, _ := strings.Cut(string(out), "\n")
	return settings[0] == '1', settings[2] == '1', told
}

// A host that already runs the agent, with the given agent.env.
func installedHost(t *testing.T, env string) string {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "etc/kloudview/agent.env"), env)
	return root
}

// The shell and self-update let the server run code on the host, so a new
// install has neither unless the operator asks.
func TestInstallScriptLeavesTerminalAndAutoUpdateOff(t *testing.T) {
	terminal, autoUpdate, told := remoteControl(t, t.TempDir(), "https://kv.example.com", "tok")
	if terminal || autoUpdate || told != "" {
		t.Errorf("default install: terminal=%v auto-update=%v, told %q", terminal, autoUpdate, told)
	}
	// The old opt-out flags still work, and keep both off.
	terminal, autoUpdate, _ = remoteControl(t, t.TempDir(), "https://kv.example.com", "tok", "--no-terminal", "--no-auto-update")
	if terminal || autoUpdate {
		t.Errorf("--no-terminal --no-auto-update: terminal=%v auto-update=%v", terminal, autoUpdate)
	}
}

func TestInstallScriptTurnsTerminalAndAutoUpdateOnOverHTTPS(t *testing.T) {
	terminal, autoUpdate, told := remoteControl(t, t.TempDir(), "https://kv.example.com", "tok", "--terminal", "--auto-update")
	if !terminal || !autoUpdate || told != "" {
		t.Errorf("opt-in over https: terminal=%v auto-update=%v, told %q", terminal, autoUpdate, told)
	}
	terminal, autoUpdate, _ = remoteControl(t, t.TempDir(), "https://kv.example.com", "tok", "--terminal")
	if !terminal || autoUpdate {
		t.Errorf("--terminal alone: terminal=%v auto-update=%v", terminal, autoUpdate)
	}
}

// Over plain http anyone on the path could send the host commands or a build,
// so the install goes ahead with both off and says why.
func TestInstallScriptRefusesTerminalAndAutoUpdateOverHTTP(t *testing.T) {
	for _, url := range []string{"http://192.0.2.10:9080", "http://kv.example.com", "http://127.0.0.1.example.com:9080", "http://localhost.example.com", "http://localhost:9080@evil.example", "http://127.0.0.1:1@evil.example"} {
		terminal, autoUpdate, told := remoteControl(t, t.TempDir(), url, "tok", "--terminal", "--auto-update")
		if terminal || autoUpdate {
			t.Errorf("%s: terminal=%v auto-update=%v, want both refused", url, terminal, autoUpdate)
		}
		for _, want := range []string{
			"WARNING: --terminal refused: the server is " + url + ", plain http",
			"WARNING: --auto-update refused",
			"https",
			"docs/agent-installation.md",
		} {
			if !strings.Contains(told, want) {
				t.Errorf("%s: the operator is not told %q: %q", url, want, told)
			}
		}
	}
}

// http to the host itself crosses no network, so a server on the same host
// (a development setup, or a local TLS tunnel) may still offer both.
func TestInstallScriptAllowsTerminalOverLoopback(t *testing.T) {
	for _, url := range []string{"http://127.0.0.1:9080", "http://localhost", "http://localhost:8080/", "http://[::1]:8080"} {
		terminal, autoUpdate, told := remoteControl(t, t.TempDir(), url, "tok", "--terminal", "--auto-update")
		if !terminal || !autoUpdate || told != "" {
			t.Errorf("%s: terminal=%v auto-update=%v, told %q", url, terminal, autoUpdate, told)
		}
	}
}

// A rerun rewrites agent.env with the new defaults, so a host that had both on
// loses what is not asked for again, and the installer says so.
func TestInstallScriptRerunSaysWhatItTurnedOff(t *testing.T) {
	const both = "KLOUDVIEW_SERVER_URL=http://192.0.2.10:9080\nKLOUDVIEW_AUTO_UPDATE=true\nKLOUDVIEW_TERMINAL_ENABLED=true\n"
	terminal, autoUpdate, told := remoteControl(t, installedHost(t, both), "http://192.0.2.10:9080", "tok")
	if terminal || autoUpdate {
		t.Errorf("rerun: terminal=%v auto-update=%v", terminal, autoUpdate)
	}
	for _, want := range []string{"NOTE: terminal was on for this host and is now off", "NOTE: auto-update was on for this host and is now off"} {
		if !strings.Contains(told, want) {
			t.Errorf("rerun does not say %q: %q", want, told)
		}
	}

	terminal, _, told = remoteControl(t, installedHost(t, both), "https://kv.example.com", "tok", "--terminal")
	if !terminal || strings.Contains(told, "terminal was on") || !strings.Contains(told, "auto-update was on") {
		t.Errorf("rerun with --terminal over https: terminal=%v, told %q", terminal, told)
	}

	off := "KLOUDVIEW_AUTO_UPDATE=false\nKLOUDVIEW_TERMINAL_ENABLED=false\n"
	if _, _, told := remoteControl(t, installedHost(t, off), "http://192.0.2.10:9080", "tok"); told != "" {
		t.Errorf("rerun on a host that had both off says %q", told)
	}
}

// The served installer runs the steps above, and decides before it rewrites
// agent.env, which is what the rerun note reads.
func TestInstallScriptDecidesRemoteControlBeforeWritingTheEnv(t *testing.T) {
	script := installScriptBody(t)
	decide := strings.Index(script, `remote_control "" "$server_url"`)
	write := strings.Index(script, "cat > /etc/kloudview/agent.env")
	if !strings.Contains(script, `parse_options "$@"`) || decide < 0 || decide > write {
		t.Error("the installer does not settle terminal and auto-update before writing agent.env")
	}
	if !strings.Contains(script, `printf '%s' "$remote_notes" >&2`) {
		t.Error("the installer does not print what it refused or turned off")
	}
}

// journalHost is a scratch root that looks like an untouched systemd host:
// journald.conf with every setting commented out, as Ubuntu ships it.
func journalHost(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{"run/systemd/system", "etc/systemd"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(root, "etc/systemd/journald.conf"), "[Journal]\n#Storage=auto\n#SystemMaxUse=\n")
	return root
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// persistJournal runs the installer's journal step against root, with
// systemd's tools replaced by stand-ins that record how they were called.
// It returns what the step printed and the commands it ran.
func persistJournal(t *testing.T, root string) (output string, ran []string) {
	t.Helper()
	bin := t.TempDir()
	calls := filepath.Join(bin, "calls")
	for _, tool := range []string{"systemd-tmpfiles", "systemctl", "journalctl"} {
		writeFile(t, filepath.Join(bin, tool), "#!/bin/sh\necho \"${0##*/} $*\" >>"+calls+"\n")
		if err := os.Chmod(filepath.Join(bin, tool), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("sh", "-eu", "-c", persistJournalScript+"\npersist_journal \"$ROOT\"\n")
	cmd.Env = append(os.Environ(), "ROOT="+root, "PATH="+bin+":"+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("journal step failed: %v\n%s", err, out)
	}
	recorded, _ := os.ReadFile(calls)
	return string(out), strings.Fields(strings.ReplaceAll(strings.TrimSpace(string(recorded)), " ", "_"))
}

// The files the journal step wrote under root, relative to it.
func filesUnder(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			rel, _ := filepath.Rel(root, path)
			files = append(files, rel)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// On an untouched host the journal moves to disk, so the logs that say why a
// node rebooted are still there after it. journald's configuration is not
// touched, and a second run changes nothing.
func TestInstallScriptKeepsTheJournalAcrossReboots(t *testing.T) {
	root := journalHost(t)
	_, ran := persistJournal(t, root)
	if info, err := os.Stat(filepath.Join(root, "var/log/journal")); err != nil || !info.IsDir() {
		t.Fatal("/var/log/journal was not created")
	}
	want := []string{
		"systemd-tmpfiles_--create_--prefix_" + root + "/var/log/journal",
		"journalctl_--flush",
	}
	if strings.Join(ran, " ") != strings.Join(want, " ") {
		t.Errorf("ran %v, want %v", ran, want)
	}
	if files := filesUnder(t, root); strings.Join(files, " ") != "etc/systemd/journald.conf" {
		t.Errorf("journald configuration written: %v", files)
	}

	out, ran := persistJournal(t, root)
	if len(ran) != 0 {
		t.Errorf("a rerun with nothing to change ran %v", ran)
	}
	if !strings.Contains(out, "already kept across reboots") {
		t.Errorf("a rerun does not say the journal is already kept: %s", out)
	}
}

// A host that already keeps its journal is left as it is.
func TestInstallScriptLeavesAnExistingJournalDirectory(t *testing.T) {
	root := journalHost(t)
	if err := os.MkdirAll(filepath.Join(root, "var/log/journal"), 0o2755); err != nil {
		t.Fatal(err)
	}
	if _, ran := persistJournal(t, root); len(ran) != 0 {
		t.Errorf("ran %v on a host that already keeps its journal", ran)
	}
}

// A Storage= anywhere journald reads is the operator's: the journal stays
// where they put it, and the step says where the setting is.
func TestInstallScriptLeavesOperatorStorage(t *testing.T) {
	root := journalHost(t)
	operator := filepath.Join(root, "etc/systemd/journald.conf.d/10-site.conf")
	writeFile(t, operator, "[Journal]\nStorage=volatile\n")
	out, ran := persistJournal(t, root)
	if _, err := os.Stat(filepath.Join(root, "var/log/journal")); err == nil {
		t.Error("/var/log/journal created on a host set to Storage=volatile")
	}
	if !strings.Contains(out, "Storage= is set in "+operator+", left alone") {
		t.Errorf("the operator's Storage= is not reported: %s", out)
	}
	if len(ran) != 0 {
		t.Errorf("ran %v on a host whose storage the operator set", ran)
	}
}

func TestInstallScriptLeavesAHostWithoutSystemd(t *testing.T) {
	root := t.TempDir()
	out, ran := persistJournal(t, root)
	if len(ran) != 0 || !strings.Contains(out, "not a systemd host") {
		t.Errorf("ran %v on a host without systemd: %s", ran, out)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Errorf("wrote %v on a host without systemd", entries)
	}
}

// The journal step is on by default and --no-persistent-journal skips it.
func TestInstallScriptPersistentJournalIsOptOut(t *testing.T) {
	script := installScriptBody(t)
	for _, want := range []string{
		"want_persistent_journal=1\n",
		"--no-persistent-journal) want_persistent_journal=0 ;;",
		`[ "$want_persistent_journal" = 1 ] && persist_journal ""`,
		"[--no-persistent-journal]",
		"persist_journal() {",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("install script is missing %q", want)
		}
	}
}
