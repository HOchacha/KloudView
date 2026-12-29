package actuator

import (
	"strings"
	"testing"
)

// A worked drill declaration, as docs/actuator.md writes it. Every test here
// starts from this and takes one thing away or puts one thing wrong, because
// what is under test is which documents are refused rather than which are
// accepted.
const drillDeclaration = `{"version":1,"drills":[
  {
    "name":"ledger-restore","tool":"pgbackrest","stanza":"ledger",
    "configPath":"/etc/pgbackrest/pgbackrest.conf",
    "directory":"/var/lib/kloudview-drill/ledger","account":"kloudview_drill",
    "binDir":"/usr/lib/postgresql/17/bin","port":55432,"role":"postgres",
    "systemIdentifier":"7312345678901234567",
    "maxBytes":214748364800,"maxSeconds":7200,
    "limits":{"cpuPercent":25,"ioWeight":10,"memoryMaxBytes":2147483648},
    "checks":[{"schema":"public","table":"ledger_entry","notEmpty":true,
               "newestColumn":"booked_at","newestWithinSeconds":86400}]
  },
  {
    "name":"files-restore","tool":"restic",
    "repositoryFile":"/etc/restic/repo","passwordFile":"/etc/restic/password",
    "directory":"/var/lib/kloudview-drill/files","account":"kloudview_drill",
    "paths":["/srv/ledger"],"sample":["/srv/ledger/config/ledger.yaml"],
    "maxBytes":10737418240,"maxSeconds":1800,
    "limits":{"cpuPercent":25,"ioWeight":10,"memoryMaxBytes":1073741824}
  }
]}`

func TestADeclaredDrillIsReadWithItsLimitsAndChecks(t *testing.T) {
	declared := rootOwned().Load(writeDeclaration(t, drillDeclaration))
	if declared.State != DeclarationRead {
		t.Fatalf("state = %q (%s)", declared.State, declared.Reason)
	}
	if len(declared.Drills) != 2 {
		t.Fatalf("drills = %d, want 2", len(declared.Drills))
	}
	drill, err := declared.Drill("ledger-restore")
	if err != nil {
		t.Fatalf("ledger-restore refused: %v", err)
	}
	if drill.Tool != DrillToolPgBackRest || drill.Stanza != "ledger" {
		t.Errorf("tool/stanza = %q/%q", drill.Tool, drill.Stanza)
	}
	if drill.Directory != "/var/lib/kloudview-drill/ledger" || drill.Account != "kloudview_drill" {
		t.Errorf("directory/account = %q/%q", drill.Directory, drill.Account)
	}
	if drill.MaxBytes != 214748364800 || drill.MaxSeconds != 7200 {
		t.Errorf("limits = %d bytes / %d seconds", drill.MaxBytes, drill.MaxSeconds)
	}
	if drill.Limits == nil || drill.Limits.CPUPercent != 25 || drill.Limits.MemoryMaxBytes != 2147483648 {
		t.Errorf("resource limits = %+v", drill.Limits)
	}
	if len(drill.Checks) != 1 || drill.Checks[0].Table != "ledger_entry" || !drill.Checks[0].NotEmpty {
		t.Errorf("checks = %+v", drill.Checks)
	}
	if _, err := declared.Drill("no-such-drill"); err == nil {
		t.Error("a drill the declaration does not name was allowed")
	}
}

// The agent account may learn that a drill is declared and nothing about it.
// A directory, an account, a stanza and a repository path are the contents of
// a file the agent is deliberately unable to read.
func TestTheAgentLearnsOnlyThatADrillIsDeclared(t *testing.T) {
	declared := rootOwned().Load(writeDeclaration(t, drillDeclaration))
	summary := declared.Summary()
	if len(summary.Drills) != 2 || summary.Drills[0] != "ledger-restore" {
		t.Fatalf("drills = %v", summary.Drills)
	}
	for _, secret := range []string{
		"/var/lib/kloudview-drill", "kloudview_drill", "ledger_entry",
		"/etc/restic/repo", "7312345678901234567", "/usr/lib/postgresql",
	} {
		if containsAny(summary, secret) {
			t.Errorf("the agent's view of the declaration carries %q", secret)
		}
	}
}

func TestEveryDrillRefusal(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"no name", `{"version":1,"drills":[{"tool":"restic","directory":"/var/lib/d/x","account":"a","repositoryFile":"/e/r","passwordFile":"/e/p","sample":["/s/f"],"maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1}}]}`,
			"is not a drill name"},
		{"unknown tool", `{"version":1,"drills":[{"name":"d","tool":"tarpit","directory":"/var/lib/d/x","account":"a","maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1}}]}`,
			"is not a tool this build restores with"},
		{"same name twice", `{"version":1,"drills":[` + resticDrill("d", "/var/lib/d/a") + `,` + resticDrill("d", "/var/lib/d/b") + `]}`,
			"is declared twice"},
		{"two drills in one directory", `{"version":1,"drills":[` + resticDrill("a", "/var/lib/d/one") + `,` + resticDrill("b", "/var/lib/d/one") + `]}`,
			"the same directory"},
		{"a drill directory inside another's", `{"version":1,"drills":[` + resticDrill("a", "/var/lib/d/one") + `,` + resticDrill("b", "/var/lib/d/one/two") + `]}`,
			"inside"},
		{"relative directory", `{"version":1,"drills":[` + resticDrill("d", "var/lib/d/x") + `]}`,
			"absolute"},
		{"unclean directory", `{"version":1,"drills":[` + resticDrill("d", "/var/lib/d/../x") + `]}`,
			"written out in full"},
		{"the root directory", `{"version":1,"drills":[` + resticDrill("d", "/") + `]}`,
			"too near the root"},
		{"a top level directory", `{"version":1,"drills":[` + resticDrill("d", "/drill") + `]}`,
			"too near the root"},
		{"no account", `{"version":1,"drills":[{"name":"d","tool":"restic","directory":"/var/lib/d/x","repositoryFile":"/e/r","passwordFile":"/e/p","sample":["/s/f"],"maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1}}]}`,
			"names no account"},
		{"the root account", `{"version":1,"drills":[{"name":"d","tool":"restic","directory":"/var/lib/d/x","account":"root","repositoryFile":"/e/r","passwordFile":"/e/p","sample":["/s/f"],"maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1}}]}`,
			"root"},
		{"no size limit", `{"version":1,"drills":[{"name":"d","tool":"restic","directory":"/var/lib/d/x","account":"a","repositoryFile":"/e/r","passwordFile":"/e/p","sample":["/s/f"],"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1}}]}`,
			"how large a restore it allows"},
		{"no time limit", `{"version":1,"drills":[{"name":"d","tool":"restic","directory":"/var/lib/d/x","account":"a","repositoryFile":"/e/r","passwordFile":"/e/p","sample":["/s/f"],"maxBytes":1,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1}}]}`,
			"how long a restore it allows"},
		{"no resource limits", `{"version":1,"drills":[{"name":"d","tool":"restic","directory":"/var/lib/d/x","account":"a","repositoryFile":"/e/r","passwordFile":"/e/p","sample":["/s/f"],"maxBytes":1,"maxSeconds":60}]}`,
			"what it may take from this host"},
		{"a cpu share of nothing", `{"version":1,"drills":[{"name":"d","tool":"restic","directory":"/var/lib/d/x","account":"a","repositoryFile":"/e/r","passwordFile":"/e/p","sample":["/s/f"],"maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":0,"ioWeight":1,"memoryMaxBytes":1}}]}`,
			"cpuPercent"},
		{"pgbackrest with no stanza", `{"version":1,"drills":[{"name":"d","tool":"pgbackrest","directory":"/var/lib/d/x","account":"a","binDir":"/usr/lib/postgresql/17/bin","port":55432,"role":"postgres","systemIdentifier":"1","maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1}}]}`,
			"names no stanza"},
		{"pgbackrest with no bin directory", `{"version":1,"drills":[{"name":"d","tool":"pgbackrest","stanza":"s","directory":"/var/lib/d/x","account":"a","port":55432,"role":"postgres","systemIdentifier":"1","maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1}}]}`,
			"binDir"},
		{"pgbackrest with no role", `{"version":1,"drills":[{"name":"d","tool":"pgbackrest","stanza":"s","directory":"/var/lib/d/x","account":"a","binDir":"/usr/lib/postgresql/17/bin","port":55432,"systemIdentifier":"1","maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1}}]}`,
			"names no role"},
		{"pgbackrest with no system identifier", `{"version":1,"drills":[{"name":"d","tool":"pgbackrest","stanza":"s","directory":"/var/lib/d/x","account":"a","binDir":"/usr/lib/postgresql/17/bin","port":55432,"role":"postgres","maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1}}]}`,
			"system identifier"},
		{"restic fields on a pgbackrest drill", `{"version":1,"drills":[{"name":"d","tool":"pgbackrest","stanza":"s","directory":"/var/lib/d/x","account":"a","binDir":"/usr/lib/postgresql/17/bin","port":55432,"role":"postgres","systemIdentifier":"1","repositoryFile":"/e/r","maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1}}]}`,
			"belongs to restic"},
		{"pgbackrest fields on a restic drill", `{"version":1,"drills":[{"name":"d","tool":"restic","directory":"/var/lib/d/x","account":"a","repositoryFile":"/e/r","passwordFile":"/e/p","sample":["/s/f"],"stanza":"s","maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1}}]}`,
			"belongs to pgbackrest"},
		{"restic with no repository", `{"version":1,"drills":[{"name":"d","tool":"restic","directory":"/var/lib/d/x","account":"a","passwordFile":"/e/p","sample":["/s/f"],"maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1}}]}`,
			"repositoryFile"},
		{"restic with no sample", `{"version":1,"drills":[{"name":"d","tool":"restic","directory":"/var/lib/d/x","account":"a","repositoryFile":"/e/r","passwordFile":"/e/p","maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1}}]}`,
			"sample"},
		{"a check with no table", `{"version":1,"drills":[{"name":"d","tool":"pgbackrest","stanza":"s","directory":"/var/lib/d/x","account":"a","binDir":"/usr/lib/postgresql/17/bin","port":55432,"role":"postgres","systemIdentifier":"1","maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1},"checks":[{"schema":"public","notEmpty":true}]}]}`,
			"names no table"},
		{"a check that asks nothing", `{"version":1,"drills":[{"name":"d","tool":"pgbackrest","stanza":"s","directory":"/var/lib/d/x","account":"a","binDir":"/usr/lib/postgresql/17/bin","port":55432,"role":"postgres","systemIdentifier":"1","maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1},"checks":[{"schema":"public","table":"t"}]}]}`,
			"asks nothing of it"},
		{"a freshness check with no column", `{"version":1,"drills":[{"name":"d","tool":"pgbackrest","stanza":"s","directory":"/var/lib/d/x","account":"a","binDir":"/usr/lib/postgresql/17/bin","port":55432,"role":"postgres","systemIdentifier":"1","maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1},"checks":[{"schema":"public","table":"t","newestWithinSeconds":60}]}]}`,
			"newestColumn"},
		{"a table name this build will not quote", `{"version":1,"drills":[{"name":"d","tool":"pgbackrest","stanza":"s","directory":"/var/lib/d/x","account":"a","binDir":"/usr/lib/postgresql/17/bin","port":55432,"role":"postgres","systemIdentifier":"1","maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1},"checks":[{"schema":"public","table":"t\";drop table t;--","notEmpty":true}]}]}`,
			"will not quote"},
		{"checks on a file restore", `{"version":1,"drills":[{"name":"d","tool":"restic","directory":"/var/lib/d/x","account":"a","repositoryFile":"/e/r","passwordFile":"/e/p","sample":["/s/f"],"maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1},"checks":[{"schema":"public","table":"t","notEmpty":true}]}]}`,
			"belongs to pgbackrest"},
		{"a relative sample path", `{"version":1,"drills":[{"name":"d","tool":"restic","directory":"/var/lib/d/x","account":"a","repositoryFile":"/e/r","passwordFile":"/e/p","sample":["srv/f"],"maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1}}]}`,
			"absolute"},
		{"a key the format does not have", `{"version":1,"drills":[{"name":"d","tool":"restic","directory":"/var/lib/d/x","account":"a","repositoryFile":"/e/r","passwordFile":"/e/p","sample":["/s/f"],"maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1},"keepGoing":true}]}`,
			"keepGoing"},
	}
	for _, each := range cases {
		t.Run(each.name, func(t *testing.T) {
			declared := rootOwned().Load(writeDeclaration(t, each.body))
			if declared.State != DeclarationMalformed {
				t.Fatalf("state = %q, want %q (reason %q)", declared.State, DeclarationMalformed, declared.Reason)
			}
			if !strings.Contains(declared.Reason, each.want) {
				t.Errorf("reason %q does not say %q", declared.Reason, each.want)
			}
			if len(declared.Drills) != 0 {
				t.Error("a refused document still declared a drill")
			}
		})
	}
}

// Measured on this build's own host: PostgreSQL refuses a Unix socket path
// over 107 bytes, with "Unix-domain socket path ... is too long (maximum 107
// bytes)" and then "could not create any Unix-domain sockets". A drill
// directory deep enough to cross that line is a drill that restores a database
// and then cannot start it, which is a false failure rather than a true one, so
// the declaration is refused instead.
func TestADrillDirectoryTooDeepForASocketIsRefused(t *testing.T) {
	deep := "/var/lib/kloudview-drill/" + strings.Repeat("abcdefgh/", 12) + "ledger"
	body := `{"version":1,"drills":[{"name":"d","tool":"pgbackrest","stanza":"s","directory":"` + deep +
		`","account":"a","binDir":"/usr/lib/postgresql/17/bin","port":55432,"role":"postgres","systemIdentifier":"1",` +
		`"maxBytes":1,"maxSeconds":60,"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1}}]}`
	declared := rootOwned().Load(writeDeclaration(t, body))
	if declared.State != DeclarationMalformed {
		t.Fatalf("state = %q, want %q", declared.State, DeclarationMalformed)
	}
	if !strings.Contains(declared.Reason, "socket") {
		t.Errorf("reason %q does not say which limit was crossed", declared.Reason)
	}
}

// A drill directory inside or above the socket directory of a cluster this
// same file lets the actuator promote is a drill aimed at a live cluster's
// working directory. The two lists are read together for exactly this.
func TestADrillDirectoryMayNotTouchADeclaredClustersSocketDirectory(t *testing.T) {
	body := `{"version":1,
	  "postgres":[{"cluster":"ledger","systemIdentifier":"1","socketDir":"/var/run/postgresql","user":"kv"}],
	  "drills":[` + resticDrill("d", "/var/run/postgresql/drill") + `]}`
	declared := rootOwned().Load(writeDeclaration(t, body))
	if declared.State != DeclarationMalformed {
		t.Fatalf("state = %q, want %q", declared.State, DeclarationMalformed)
	}
	if !strings.Contains(declared.Reason, "ledger") {
		t.Errorf("reason %q does not name the cluster it would have reached", declared.Reason)
	}
}

func TestMoreDrillsThanThisBuildReads(t *testing.T) {
	entries := make([]string, 0, MaxDeclarationEntries+1)
	for i := range MaxDeclarationEntries + 1 {
		entries = append(entries, resticDrill(nthDrillName(i), "/var/lib/d/"+nthDrillName(i)))
	}
	declared := rootOwned().Load(writeDeclaration(t, `{"version":1,"drills":[`+strings.Join(entries, ",")+`]}`))
	if declared.State != DeclarationMalformed {
		t.Fatalf("state = %q, want %q", declared.State, DeclarationMalformed)
	}
	if !strings.Contains(declared.Reason, "drills") {
		t.Errorf("reason %q does not say what there are too many of", declared.Reason)
	}
}

// resticDrill is the smallest drill entry that passes, so a test can put one
// thing wrong and nothing else.
func resticDrill(name, directory string) string {
	return `{"name":"` + name + `","tool":"restic","directory":"` + directory +
		`","account":"kloudview_drill","repositoryFile":"/etc/restic/repo","passwordFile":"/etc/restic/password",` +
		`"sample":["/srv/ledger/config/ledger.yaml"],"maxBytes":1,"maxSeconds":60,` +
		`"limits":{"cpuPercent":1,"ioWeight":1,"memoryMaxBytes":1}}`
}

func nthDrillName(i int) string {
	return "drill-" + string(rune('a'+i/26)) + string(rune('a'+i%26))
}
