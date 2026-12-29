// Command readiness-verdict prints the verdict the readiness engine reaches
// for an agent's protection report.
//
// The agent and the server are separate Go modules and cannot import each
// other, so proving the two halves agree end to end takes one artifact
// between them: the agent's real-server test writes a whole report, and this
// reads it and runs the engine over it. It exists to answer "does stopping a
// replica actually change the verdict" with the real report from a real
// server rather than with a fixture somebody wrote by hand.
//
// It judges nothing a real deployment judges. The group, the members and the
// services it builds are the smallest ones that make the report's own
// evidence reachable, and they are stated on stdout beside the verdict so
// nobody mistakes the output for a reading of their own site.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

func main() {
	member := flag.String("member", "node-source", "the node the protected service runs on")
	service := flag.String("service", "mysql.service", "the service the group protects")
	program := flag.String("program", "mysqld", "the database program that service runs")
	dataPath := flag.String("data-path", "/var/lib/mysql", "the data path the service writes")
	rpo := flag.Int("rpo", 60, "the group's recovery point objective, in minutes")
	flag.Parse()
	if flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: readiness-verdict [flags] <node>=<report.json> [<node>=<report.json> ...]")
		os.Exit(2)
	}

	reports := map[string]domain.ProtectionReport{}
	order := []string{}
	for _, argument := range flag.Args() {
		node, path, found := strings.Cut(argument, "=")
		if !found {
			fmt.Fprintf(os.Stderr, "%q is not <node>=<report.json>\n", argument)
			os.Exit(2)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		// A field the server does not know is worth stopping on here rather
		// than being skipped: this program's whole purpose is to catch the
		// two halves of the product disagreeing about the shape.
		decoder.DisallowUnknownFields()
		var report domain.ProtectionReport
		if err := decoder.Decode(&report); err != nil {
			fmt.Fprintf(os.Stderr, "the server cannot read %s: %v\n", path, err)
			os.Exit(1)
		}
		reports[node] = report
		order = append(order, node)
		fmt.Printf("%-14s %s\n", node, path)
		for _, database := range report.Databases {
			fmt.Printf("  %-10s %-10s %-10s %-8s observed %s\n", database.Name, database.Engine,
				database.State, roleOf(database), report.ObservedAt.Format(time.RFC3339))
		}
	}

	result := domain.EvaluateReadiness(inputFor(reports, order, *member, *service, *program, *dataPath, *rpo))
	fmt.Printf("\nVERDICT: %s\n\n", result.Verdict)
	for _, event := range result.Events {
		fmt.Printf("%-16s %s\n", event.Event, event.Verdict)
		for _, item := range event.Items {
			for _, finding := range item.Findings {
				fmt.Printf("    %-10s %-16s %s\n", item.Item, finding.Verdict, finding.Code)
				fmt.Printf("               %s\n", finding.Reason)
			}
		}
	}
}

func roleOf(database domain.ProtectionDatabase) string {
	if database.Cluster == nil {
		return database.Reason
	}
	return database.Cluster.Role
}

// inputFor is the smallest group that makes this report's evidence reachable:
// one member on the node the report came from, every database in the report
// declared as a replication source, and every backup as a backup source.
func inputFor(reports map[string]domain.ProtectionReport, order []string,
	member, service, program, dataPath string, rpo int) domain.ReadinessInput {
	now := time.Time{}
	sources := []domain.ProtectionSource{}
	nodes := map[string]domain.ReadinessNode{}
	evidence := map[string]domain.ReadinessNodeEvidence{}
	for index, node := range order {
		report := reports[node]
		if report.ObservedAt.After(now) {
			now = report.ObservedAt
		}
		// Each node is put in its own site, so that losing the member's node
		// and losing its site are different questions and a replica beside
		// its member is read as the non-cover it is.
		nodes[node] = domain.ReadinessNode{
			ID: node, Name: node, SiteID: fmt.Sprintf("site-%d", index),
			SiteName: fmt.Sprintf("site %d", index), ServicesReadable: true,
		}
		evidence[node] = domain.ReadinessNodeEvidence{
			Status: "ok", Online: true,
			Report: &domain.StoredProtectionReport{
				NodeID: node, AgentID: "agent-" + node,
				ObservedAt: report.ObservedAt, ReceivedAt: report.ObservedAt,
				Report: report,
			},
		}
		for _, database := range report.Databases {
			if node == member && database.Cluster != nil &&
				database.Cluster.Role == domain.ProtectionRolePrimary {
				// The member's own server is what is being protected, not
				// what protects it.
				continue
			}
			sources = append(sources, domain.ProtectionSource{
				ID: "src-" + node, Kind: domain.SourceMySQLReplication,
				NodeID: node, Name: database.Name, Paths: []string{dataPath},
			})
		}
		for _, backup := range report.Backups {
			sources = append(sources, domain.ProtectionSource{
				ID:     "src-" + node + "-" + backup.Name,
				Kind:   domain.ProtectionSourceKind(backup.Tool),
				NodeID: node, Name: backup.Name, Paths: []string{dataPath},
			})
		}
	}
	now = now.Add(time.Minute)
	profile, _ := domain.Profile(domain.ProfileFinance, 1)
	minutes := rpo
	return domain.ReadinessInput{
		Group: domain.ProtectionGroup{
			ID: "grp-proof", Name: "end-to-end proof",
			PrimarySiteID: "site-0", RecoverySiteID: "site-1",
			ProfileID: domain.ProfileFinance, ProfileVersion: 1, Tier: "core",
			RTOMinutes: &minutes, RPOMinutes: &minutes,
			Sources: sources,
		},
		Members: []domain.ProtectionMember{
			{GroupID: "grp-proof", NodeID: member, Service: service, StartOrder: 1},
		},
		Profile: profile, ProfileKnown: true,
		Services: map[string]domain.NodeService{
			domain.ProtectionMemberKey(member, service): {
				Name: service, Kind: domain.ServiceUnit,
				StatefulCandidate: domain.StatefulYes, StatefulReason: "database-data-directory",
				Database:  program,
				DataPaths: []domain.ServicePath{{Path: dataPath, Signal: "database-data-directory"}},
			},
		},
		Nodes:    nodes,
		Evidence: evidence,
		Now:      now,
	}
}
