package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kloudview/kloudview/apps/server/internal/store"
)

// fetchInstaller requests the installer from peer with the given host and
// headers, from a server with the given public URL and trusted proxies.
func fetchInstaller(t *testing.T, publicURL, proxies, peer, host string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "kloudview-agent-linux-amd64"), []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	trusted, err := ParseTrustedProxies(proxies)
	if err != nil {
		t.Fatal(err)
	}
	server := New(store.NewMemory(), "token", "").WithAgentReleases(dir, "1.0.0").WithInstallOrigin(publicURL, trusted)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/agent-install.sh", nil)
	request.RemoteAddr = peer
	request.Host = host
	for i := 0; i+1 < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	return recorder
}

func installedServerURL(t *testing.T, recorder *httptest.ResponseRecorder) string {
	t.Helper()
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", recorder.Code, recorder.Body)
	}
	for _, line := range strings.Split(recorder.Body.String(), "\n") {
		if value, ok := strings.CutPrefix(line, "server_url="); ok {
			return value
		}
	}
	t.Fatal("the script sets no server_url")
	return ""
}

func TestInstallerIgnoresForwardedHeadersFromAnUntrustedPeer(t *testing.T) {
	for _, proxies := range []string{"", "10.0.0.0/8"} {
		got := installedServerURL(t, fetchInstaller(t, "", proxies, "198.51.100.7:4000", "kv.internal:9080",
			"X-Forwarded-Host", "evil.example", "X-Forwarded-Proto", "https"))
		if got != "'http://kv.internal:9080'" {
			t.Errorf("proxies %q: server_url=%s, want the request's own host", proxies, got)
		}
	}
}

func TestInstallerReadsForwardedHeadersFromATrustedProxy(t *testing.T) {
	for _, proxies := range []string{"198.51.100.0/24", "10.1.1.1, 198.51.100.7"} {
		got := installedServerURL(t, fetchInstaller(t, "", proxies, "198.51.100.7:4000", "kv.internal:9080",
			"X-Forwarded-Host", "kloudview.example.com", "X-Forwarded-Proto", "https"))
		if got != "'https://kloudview.example.com'" {
			t.Errorf("proxies %q: server_url=%s", proxies, got)
		}
	}
	got := installedServerURL(t, fetchInstaller(t, "", "::1", "[::1]:4000", "kv.internal",
		"X-Forwarded-Host", "[2001:db8::1]:8443", "X-Forwarded-Proto", "https"))
	if got != "'https://[2001:db8::1]:8443'" {
		t.Errorf("IPv6 proxy: server_url=%s", got)
	}
}

func TestInstallerPrefersThePublicURL(t *testing.T) {
	got := installedServerURL(t, fetchInstaller(t, "https://kv.example.com/", "0.0.0.0/0", "198.51.100.7:4000", "evil.example",
		"X-Forwarded-Host", "evil.example", "X-Forwarded-Proto", "http"))
	if got != "'https://kv.example.com'" {
		t.Errorf("server_url=%s, want KLOUDVIEW_PUBLIC_URL", got)
	}
}

func TestInstallerAcceptsPlainHosts(t *testing.T) {
	for _, host := range []string{"192.0.2.10:9080", "localhost", "kv-1.example.com:1", "[::1]:65535", "[2001:db8::1]"} {
		got := installedServerURL(t, fetchInstaller(t, "", "", "198.51.100.7:4000", host))
		if got != "'http://"+host+"'" {
			t.Errorf("host %q: server_url=%s", host, got)
		}
	}
}

// Anything that is not a plain origin is refused with an error that names the
// fix, never answered with a script built from a guess.
func TestInstallerRefusesAnOriginItCannotTrust(t *testing.T) {
	hosts := []string{
		"localhost:9080@evil.example", "kv$(id)", "kv`id`", "kv'x", `kv"x`, "kv x", "kv\nx", "kv;id",
		"kv/x", `kv\x`, "kv\x01", "kv:0", "kv:65536", "kv:", "[::g]", "[127.0.0.1]", "[fe80::1%eth0]",
	}
	refused := func(name string, recorder *httptest.ResponseRecorder, status int) {
		t.Helper()
		var body struct {
			Error struct{ Code, Message string }
		}
		if recorder.Code != status || json.Unmarshal(recorder.Body.Bytes(), &body) != nil || body.Error.Code != "origin_unverified" ||
			!strings.Contains(body.Error.Message, "KLOUDVIEW_PUBLIC_URL") {
			t.Errorf("%s: status %d, body %s", name, recorder.Code, recorder.Body)
		}
	}
	for _, host := range hosts {
		refused("Host "+host, fetchInstaller(t, "", "", "198.51.100.7:4000", host), http.StatusBadRequest)
		refused("X-Forwarded-Host "+host, fetchInstaller(t, "", "198.51.100.7", "198.51.100.7:4000", "kv.internal", "X-Forwarded-Host", host), http.StatusBadRequest)
	}
	refused("an empty Host", fetchInstaller(t, "", "", "198.51.100.7:4000", ""), http.StatusBadRequest)
	for _, scheme := range []string{"ftp", "https, http", "https'", "javascript"} {
		refused("X-Forwarded-Proto "+scheme, fetchInstaller(t, "", "198.51.100.7", "198.51.100.7:4000", "kv.internal", "X-Forwarded-Proto", scheme), http.StatusBadRequest)
	}
	for _, url := range []string{"kv.example.com", "https://kv.example.com/kloudview", "https://a@kv.example.com"} {
		refused("KLOUDVIEW_PUBLIC_URL "+url, fetchInstaller(t, url, "", "198.51.100.7:4000", "kv.internal"), http.StatusInternalServerError)
	}
}

// Were an origin with shell syntax ever to get past validation, the script
// still treats it as one literal word.
func TestInstallScriptQuotesTheOrigin(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	origin := "http://x'$(touch " + marker + ")\"`touch " + marker + "`;touch " + marker
	script := installScript(origin, "  amd64) want=x ;;\n")
	if strings.Count(script, marker) != strings.Count(origin, marker) {
		t.Fatalf("the origin is written into the script more than once")
	}
	head := script[:strings.Index(script, "\nparse_options() {")]
	out, err := exec.Command("sh", "-c", head+"\nprintf %s \"$server_url\"").CombinedOutput()
	if err != nil || string(out) != origin {
		t.Fatalf("server_url = %q (%v), want %q", out, err, origin)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the origin ran as shell")
	}
}
