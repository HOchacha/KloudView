// Package pgtest gives a test a PostgreSQL database of its own, for tests
// that lock tables or read the database's statistics and so cannot share
// KLOUDVIEW_TEST_DATABASE_URL with tests in other packages running at once.
package pgtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Fresh creates an empty database beside KLOUDVIEW_TEST_DATABASE_URL's,
// drops it when the test ends, and returns its URL. Without that variable
// the test is skipped.
func Fresh(t *testing.T) string {
	t.Helper()
	base := os.Getenv("KLOUDVIEW_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("KLOUDVIEW_TEST_DATABASE_URL is not set")
	}
	parsed, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	var suffix [6]byte
	_, _ = rand.Read(suffix[:])
	name := "kloudview_test_" + hex.EncodeToString(suffix[:])
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		admin.Close(ctx)
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		admin.Close(context.Background())
	})
	parsed.Path = "/" + name
	return parsed.String()
}
