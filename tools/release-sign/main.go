// release-sign makes, uses and checks the offline keys that sign KloudView
// agent releases. It is the only thing that holds a private key, and it is
// meant to be run on a machine that is not the server: an agent installs a
// build because this tool's signature verifies, so a key the server could
// reach would prove nothing about a server that has been taken over.
//
// The standard library only, so a customer can audit it and build it with
// nothing but a Go toolchain.
//
//	release-sign keygen -out key1.seed
//	release-sign sign   -key key1.seed -version v1.2.3 -arch amd64 \
//	                    -binary dist/kloudview-agent-linux-amd64 \
//	                    -out    dist/kloudview-agent-linux-amd64.sig
//	release-sign verify -keys apps/agent/internal/selfupdate/keys.go \
//	                    -version v1.2.3 -arch amd64 \
//	                    -binary dist/kloudview-agent-linux-amd64 \
//	                    -sig    dist/kloudview-agent-linux-amd64.sig
//
// The bytes it signs are fixed by docs/contracts/agent-server.json, which the
// agent reads too. Neither side can change the format alone.
package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
)

const payloadPrefix = "kloudview-agent-release-v1"

const usage = `release-sign: offline signing for KloudView agent releases

  keygen -out <file>
        Generate a key. Writes the seed, readable by the owner only, and
        prints the public key to paste into keys.go. Refuses to overwrite.

  sign   -key <file> | -key-env <VAR> -version vX.Y.Z -arch <goarch>
         [-os <goos>] -binary <file> -out <file>

  verify -pubkey <base64> [-pubkey ...] | -keys <file>
         -version vX.Y.Z -arch <goarch> [-os <goos>]
         -binary <file> -sig <file>

See docs/release-signing.md.
`

func main() {
	if err := command(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "release-sign:", err)
		os.Exit(1)
	}
}

func command(args []string, out io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(out, usage)
		return errors.New("no command given")
	}
	switch args[0] {
	case "keygen":
		return keygen(args[1:], out)
	case "sign":
		return sign(args[1:], out)
	case "verify":
		return verify(args[1:], out)
	case "-h", "--help", "help":
		fmt.Fprint(out, usage)
		return nil
	default:
		fmt.Fprint(out, usage)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func keygen(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("keygen", flag.ContinueOnError)
	flags.SetOutput(out)
	path := flags.String("out", "", "file to write the seed to")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *path == "" {
		return errors.New("keygen needs -out")
	}
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		return err
	}
	// O_EXCL: overwriting a seed destroys the key every already-published
	// release was signed with, and nothing would announce it. 0600 because a
	// seed another account on the machine can read is not a key.
	file, err := os.OpenFile(*path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("will not write %s: %w", *path, err)
	}
	seed := base64.StdEncoding.EncodeToString(private.Seed())
	if _, err := io.WriteString(file, seed+"\n"); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	fmt.Fprintf(out, "seed written to %s, readable by the owner only\n", *path)
	fmt.Fprintf(out, "public key: %s\n", base64.StdEncoding.EncodeToString(public))
	fmt.Fprint(out, "Paste the public key into apps/agent/internal/selfupdate/keys.go.\n")
	fmt.Fprint(out, "Keep the seed offline. Anyone holding it can install a binary on every agent.\n")
	return nil
}

func sign(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("sign", flag.ContinueOnError)
	flags.SetOutput(out)
	keyPath := flags.String("key", "", "file holding the base64 seed")
	keyEnv := flags.String("key-env", "", "environment variable holding the base64 seed")
	version := flags.String("version", "", "release version, vX.Y.Z")
	goos := flags.String("os", "linux", "the build's GOOS")
	goarch := flags.String("arch", "", "the build's GOARCH")
	binary := flags.String("binary", "", "the build to sign")
	sigPath := flags.String("out", "", "file to write the signature to")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *binary == "" || *sigPath == "" {
		return errors.New("sign needs -binary and -out")
	}
	seed, err := readSeed(*keyPath, *keyEnv)
	if err != nil {
		return err
	}
	digest, size, err := digestOf(*binary)
	if err != nil {
		return err
	}
	signed, err := payload(*version, *goos, *goarch, digest, size)
	if err != nil {
		return err
	}
	private := ed25519.NewKeyFromSeed(seed)
	signature := base64.StdEncoding.EncodeToString(ed25519.Sign(private, signed))
	if err := os.WriteFile(*sigPath, []byte(signature+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "signed %s\n", *binary)
	fmt.Fprintf(out, "  version %s  os %s  arch %s\n", *version, *goos, *goarch)
	fmt.Fprintf(out, "  sha256 %s  size %d\n", digest, size)
	fmt.Fprintf(out, "  signature written to %s\n", *sigPath)
	fmt.Fprintf(out, "  public key: %s\n", base64.StdEncoding.EncodeToString(private.Public().(ed25519.PublicKey)))
	return nil
}

func verify(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("verify", flag.ContinueOnError)
	flags.SetOutput(out)
	var pubkeys stringList
	flags.Var(&pubkeys, "pubkey", "a trusted public key, base64; repeatable")
	keysFile := flags.String("keys", "", "a file holding the trusted keys, such as apps/agent/internal/selfupdate/keys.go")
	version := flags.String("version", "", "release version, vX.Y.Z")
	goos := flags.String("os", "linux", "the build's GOOS")
	goarch := flags.String("arch", "", "the build's GOARCH")
	binary := flags.String("binary", "", "the build to check")
	sigPath := flags.String("sig", "", "the signature published beside it")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *binary == "" || *sigPath == "" {
		return errors.New("verify needs -binary and -sig")
	}
	trusted, err := trustedKeys(pubkeys, *keysFile)
	if err != nil {
		return err
	}
	if len(trusted) == 0 {
		return errors.New("no release key to verify against: give -pubkey, or -keys a file that holds one. " +
			"apps/agent/internal/selfupdate/keys.go is empty until a production key is adopted, " +
			"and a build from it refuses every update (see docs/release-signing.md)")
	}
	digest, size, err := digestOf(*binary)
	if err != nil {
		return err
	}
	signed, err := payload(*version, *goos, *goarch, digest, size)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(*sigPath)
	if err != nil {
		return err
	}
	signature, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		return fmt.Errorf("%s is not base64: %w", *sigPath, err)
	}
	if len(signature) != ed25519.SignatureSize {
		return fmt.Errorf("%s is %d bytes, want %d", *sigPath, len(signature), ed25519.SignatureSize)
	}
	for i, key := range trusted {
		if ed25519.Verify(key, signed, signature) {
			fmt.Fprintf(out, "OK %s\n", *binary)
			fmt.Fprintf(out, "  version %s  os %s  arch %s\n", *version, *goos, *goarch)
			fmt.Fprintf(out, "  sha256 %s  size %d\n", digest, size)
			fmt.Fprintf(out, "  signed by key %d of %d: %s\n", i+1, len(trusted), base64.StdEncoding.EncodeToString(key))
			return nil
		}
	}
	return fmt.Errorf("%s: no trusted key signed this build as %s %s/%s with sha256 %s and size %d",
		*sigPath, *version, *goos, *goarch, digest, size)
}

// readSeed takes the seed from a file or from the environment. The
// environment is for a CI run, where writing it to disk would leave it in a
// workspace somebody else's step can read.
func readSeed(path, env string) ([]byte, error) {
	var text string
	switch {
	case path != "" && env != "":
		return nil, errors.New("give -key or -key-env, not both")
	case path != "":
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		text = string(raw)
	case env != "":
		text = os.Getenv(env)
		if strings.TrimSpace(text) == "" {
			return nil, fmt.Errorf("%s holds no key: the signing key is not configured", env)
		}
	default:
		return nil, errors.New("sign needs -key or -key-env")
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil {
		return nil, fmt.Errorf("the seed is not base64: %w", err)
	}
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("the seed is %d bytes, want %d", len(seed), ed25519.SeedSize)
	}
	return seed, nil
}

// quotedKey finds a base64 ed25519 public key in a double-quoted Go string
// literal. Reading keys.go this way rather than parsing Go keeps the tool to
// the standard library and lets an operator verify against the file the fleet
// is actually built from.
var quotedKey = regexp.MustCompile(`"([A-Za-z0-9+/]{43}=)"`)

func trustedKeys(pubkeys []string, keysFile string) ([]ed25519.PublicKey, error) {
	encoded := append([]string{}, pubkeys...)
	if keysFile != "" {
		raw, err := os.ReadFile(keysFile)
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(string(raw), "\n") {
			// A commented-out key is not a trusted key: a revoked key is
			// usually left in the file with the comment that revoked it.
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			for _, match := range quotedKey.FindAllStringSubmatch(line, -1) {
				encoded = append(encoded, match[1])
			}
		}
	}
	var keys []ed25519.PublicKey
	for _, text := range encoded {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
		if err != nil {
			return nil, fmt.Errorf("public key %q is not base64: %w", text, err)
		}
		if len(raw) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("public key %q is %d bytes, want %d", text, len(raw), ed25519.PublicKeySize)
		}
		keys = append(keys, ed25519.PublicKey(raw))
	}
	return keys, nil
}

func digestOf(path string) (string, int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	digest := sha256.New()
	size, err := io.Copy(digest, file)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(digest.Sum(nil)), size, nil
}

// payload is the exact byte string a release key signs. It must stay identical
// to apps/agent/internal/selfupdate.payload; the vector in
// docs/contracts/agent-server.json is what proves it, and both sides' tests
// read it.
func payload(version, goos, goarch, digest string, size int64) ([]byte, error) {
	if !isVersion(version) {
		return nil, fmt.Errorf("version %q is not vX.Y.Z: an agent refuses any other form, so the signature would be unusable", version)
	}
	if !isLowerAlnum(goos) {
		return nil, fmt.Errorf("os %q is not lowercase letters and digits", goos)
	}
	if !isLowerAlnum(goarch) {
		return nil, fmt.Errorf("arch %q is not lowercase letters and digits", goarch)
	}
	if len(digest) != 64 {
		return nil, fmt.Errorf("sha256 %q is not 64 hex digits", digest)
	}
	if size <= 0 {
		return nil, fmt.Errorf("size %d is not a length", size)
	}
	return []byte(payloadPrefix + "\n" +
		"version=" + version + "\n" +
		"os=" + goos + "\n" +
		"arch=" + goarch + "\n" +
		"sha256=" + digest + "\n" +
		"size=" + strconv.FormatInt(size, 10) + "\n"), nil
}

func isVersion(s string) bool {
	if !strings.HasPrefix(s, "v") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(s, "v"), ".")
	if len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		if part == "" || (len(part) > 1 && part[0] == '0') {
			return false
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

func isLowerAlnum(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// stringList collects a flag given more than once.
type stringList []string

func (l *stringList) String() string { return strings.Join(*l, ",") }

func (l *stringList) Set(value string) error {
	*l = append(*l, value)
	return nil
}
