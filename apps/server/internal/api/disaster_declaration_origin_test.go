package api

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Nothing starts a drill by itself.
//
// A reminder may propose one: a group past its yearly switchover raises a
// readiness finding, that finding moves the verdict, and the verdict raises an
// alert that says to declare a drill. None of that declares anything. A product
// that could start a failover of a bank's ledger on a timer would be a product
// that fails one over while everybody who could stop it is asleep, and no
// amount of care in the rest of this code would make up for it.
//
// The guarantee is structural rather than conditional: there is exactly one
// call to CreateDeclaration in the whole server, it is in the HTTP handler, and
// it runs on a request's own context. This test holds that shape. A scheduler
// that wanted to declare something would have to add a second call, and adding
// one fails here.
func TestOnlyAPersonsRequestCreatesADeclaration(t *testing.T) {
	callers := map[string]int{}
	call := regexp.MustCompile(`\.CreateDeclaration\(`)
	root := sourceRoot(t)
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		body, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		for _, line := range strings.Split(string(body), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") || !call.MatchString(line) {
				continue
			}
			// The interface's own method declaration is not a call.
			if strings.Contains(line, "ctx context.Context, declaration domain.DisasterDeclaration) error") {
				continue
			}
			relative, _ := filepath.Rel(root, path)
			callers[relative]++
		}
		return nil
	})
	if err != nil {
		t.Fatalf("reading the server's source: %v", err)
	}
	// A pattern that stops matching is the quiet failure here: it would report
	// a server where nothing declares anything, which would pass for ever.
	total := 0
	for _, count := range callers {
		total += count
	}
	if total != 1 {
		t.Fatalf("CreateDeclaration is called %d times, from %v. Exactly one caller is the whole guarantee that "+
			"nothing declares a disaster or a drill by itself; a second caller has to be a person's own request or "+
			"this product can fail a bank over on a timer", total, callers)
	}
	if callers["internal/api/disaster_declaration.go"] != 1 {
		t.Fatalf("the one caller of CreateDeclaration is %v, and it has to be the route a person calls", callers)
	}
	// And that caller runs on the request's context, which is the thing a
	// background job does not have.
	body, err := os.ReadFile(filepath.Join(root, "internal", "api", "disaster_declaration.go"))
	if err != nil {
		t.Fatalf("reading the declaration route: %v", err)
	}
	if !strings.Contains(string(body), "CreateDeclaration(r.Context(), declaration)") {
		t.Fatal("the declaration is no longer created on the request's own context, so it may no longer be a " +
			"person who asked for it")
	}
}

// sourceRoot is apps/server, found by walking up as the contract tests do: a
// fixed relative path resolves differently in a module copied on its own.
func sourceRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("working directory: %v", err)
	}
	for range 8 {
		if _, err := os.Stat(filepath.Join(dir, "internal", "api", "disaster_declaration.go")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Fatal("apps/server not found; this check cannot run and must not pass")
	return ""
}
