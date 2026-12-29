package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/store"
)

type rolloutBeat struct {
	TargetVersion string           `json:"targetVersion"`
	Releases      []map[string]any `json:"releases"`
}

// beatOverProto heartbeats as an enrolled agent, saying which scheme the agent
// reached the server on. "" is a request that arrived in the clear with no
// proxy in front.
func beatOverProto(t *testing.T, handler http.Handler, enrolled enrollResponse, proto string) rolloutBeat {
	t.Helper()
	body := `{"nodeId":"` + enrolled.Agent.NodeID + `","hostname":"node-01","version":"0.1.0","protocolVersion":"1"}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+enrolled.Agent.ID+"/heartbeat", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+enrolled.Credential)
	if proto != "" {
		request.Header.Set("X-Forwarded-Proto", proto)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("heartbeat = %d %s", recorder.Code, recorder.Body.String())
	}
	var beat rolloutBeat
	if err := json.Unmarshal(recorder.Body.Bytes(), &beat); err != nil {
		t.Fatal(err)
	}
	return beat
}

// An agent reaching the server in the clear is offered no build, which is what
// keeps the fleet reachable through this change: an agent whose
// KLOUDVIEW_SERVER_URL is http would otherwise update itself onto a build that
// refuses that URL, exit, and be restarted into the same refusal until someone
// visits the host. It is not a defence against someone on that path, who holds
// the whole response and can advertise a build themselves.
func TestNoBuildIsOfferedToAnAgentOnPlainHTTP(t *testing.T) {
	dir := releaseDir(t, "0.2.0")
	// The build was published long enough ago that every agent's turn in the
	// staged rollout window has come, so what the agent is offered depends only
	// on the scheme it arrived on.
	published := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(dir, releaseVersionFile), published, published); err != nil {
		t.Fatal(err)
	}
	server := New(store.NewMemory(), "test-token", "").WithAgentReleases(dir, "0.2.0")
	handler := server.Handler()
	enrolled := enrolAgent(t, handler)

	clear := beatOverProto(t, handler, enrolled, "")
	if clear.TargetVersion != "0.1.0" {
		t.Fatalf("targetVersion over plain http = %q, want the agent's own version so it leaves itself alone", clear.TargetVersion)
	}
	if len(clear.Releases) != 0 {
		t.Fatalf("releases over plain http = %v, want none", clear.Releases)
	}

	// The same agent behind a TLS proxy is offered the build, so this withholds
	// updates from plaintext rather than stopping them everywhere.
	secured := beatOverProto(t, handler, enrolled, "https")
	if secured.TargetVersion != "0.2.0" {
		t.Fatalf("targetVersion over https = %q, want the configured target", secured.TargetVersion)
	}
	if len(secured.Releases) == 0 {
		t.Fatal("no releases offered over https")
	}
}
