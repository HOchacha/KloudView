// Package actuator is the privileged helper that carries out the handful of
// things a recovery has to do to a host -- restart a service, hold one down,
// promote a standby, move an address -- and the agent's side of asking it.
//
// The agent does not hold that power. It talks to the network, so a compromised
// agent would otherwise be a compromised root. Instead a separate root-owned
// binary listens on a local socket, serves only the agent's account, and will
// do nothing that a root-owned file on the host does not already name.
//
// This file is that file: /etc/kloudview/actions.json. It is the only thing
// that decides what the actuator may do. Neither the server nor the agent can
// write it, nothing is allowed by default, and a file anybody else could
// rewrite is refused rather than read.
package actuator

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

// DeclarationPath is where a host says what the actuator may do. A constant
// and not configuration: a path the actuator took from its caller, its
// environment or the server would be a limit whoever controls those could move.
const DeclarationPath = "/etc/kloudview/actions.json"

// DeclarationVersion is the only document version this build reads. A file
// that says anything else is refused whole rather than guessed at, so a reader
// of version 1 never half-reads a version 2 document and acts on the half it
// understood.
const DeclarationVersion = 1

// MaxDeclarationBytes bounds the read. A privileged reader must stop at a
// bound rather than read whatever is put in front of it.
const MaxDeclarationBytes = 64 * 1024

// MaxDeclarationEntries bounds each list. A host declares a handful of units,
// not a fleet's worth.
const MaxDeclarationEntries = 64

// DefaultPostgresPort fills in a cluster entry that leaves the port out.
const DefaultPostgresPort = 5432

// DefaultDrillPort fills in a drill that leaves the port out. It is the
// number the restored cluster's socket file is named after, inside the drill
// directory; nothing listens on a network, so this never collides with
// anything but another socket in the same directory.
const DefaultDrillPort = 55432

// MaxDrillSeconds bounds how long an operator may declare a drill may run
// for. Twelve hours is longer than any restore this product has measured and
// short enough that a drill nobody noticed does not hold a host's disk for a
// week.
const MaxDrillSeconds = 12 * 60 * 60

// How a declaration read ended. Every state but DeclarationRead allows
// nothing; the difference between them is what the operator has to fix.
const (
	DeclarationRead      = "read"
	DeclarationMissing   = "missing"
	DeclarationUnsafe    = "unsafe-permissions"
	DeclarationMalformed = "malformed"
	DeclarationTooLarge  = "too-large"
)

// DeclarationStates is every state a read can end in, for the contract and the
// documentation.
func DeclarationStates() []string {
	return []string{DeclarationRead, DeclarationMissing, DeclarationUnsafe, DeclarationMalformed, DeclarationTooLarge}
}

// The verbs a service entry may grant. Each is declared on its own: a unit
// somebody allowed a restart on has not thereby allowed it to be held down.
const (
	VerbRestart = "restart"
	VerbStart   = "start"
	VerbFence   = "fence"
)

// ServiceVerbs is every verb a service entry may grant, in a stable order.
func ServiceVerbs() []string { return []string{VerbRestart, VerbStart, VerbFence} }

// Declared is what one host allows. A Declared whose State is not
// DeclarationRead carries no entries and allows nothing, which is how a host
// with no file, an unreadable one and a malformed one all behave: the
// difference is in Reason, which the operator reads.
type Declared struct {
	State    string
	Digest   string // first 16 hex digits of the file's SHA-256
	Reason   string // why it was refused, naming nothing inside it
	Services []DeclaredService
	Postgres []DeclaredCluster
	VIPs     []DeclaredVIP
	Drills   []DeclaredDrill
}

// DeclaredService is one unit and the verbs it may be acted on with.
//
// Ports is what a fence proves closed. It is a pointer because absent and
// empty mean different things: an operator who left it out has not said what a
// fence would prove, and the file is refused; one who wrote [] has said the
// service listens on nothing, which is a claim the fence then holds them to.
type DeclaredService struct {
	Unit    string `json:"unit"`
	Restart bool   `json:"restart"`
	Start   bool   `json:"start"`
	Fence   bool   `json:"fence"`
	Ports   *[]int `json:"ports"`
}

// FencePorts are the ports a fence of this unit proves closed.
func (s DeclaredService) FencePorts() []int {
	if s.Ports == nil {
		return nil
	}
	return *s.Ports
}

// Allows reports whether this entry grants one verb.
func (s DeclaredService) Allows(verb string) bool {
	switch verb {
	case VerbRestart:
		return s.Restart
	case VerbStart:
		return s.Start
	case VerbFence:
		return s.Fence
	}
	return false
}

// Verbs are the verbs this entry grants, in a stable order.
func (s DeclaredService) Verbs() []string {
	granted := []string{}
	for _, verb := range ServiceVerbs() {
		if s.Allows(verb) {
			granted = append(granted, verb)
		}
	}
	return granted
}

// DeclaredCluster is one PostgreSQL cluster that may be promoted.
//
// SystemIdentifier is what makes the entry safe to act on. A promote names the
// identifier it believes it is promoting and the actuator reads the cluster's
// own; a mismatch is a host that is not the one the procedure was written for,
// and the promote is refused rather than carried out on whatever answered.
//
// The connection is built from fields and never from a string, so a space or
// an equals sign in one cannot carry a second keyword. PasswordFile is a path
// to a root-owned file: the password never appears in this document and the
// agent account, which cannot read either file, never learns it.
type DeclaredCluster struct {
	Cluster          string `json:"cluster"`
	SystemIdentifier string `json:"systemIdentifier"`
	SocketDir        string `json:"socketDir"`
	Host             string `json:"host"`
	Port             int    `json:"port"`
	Database         string `json:"database"`
	User             string `json:"user"`
	PasswordFile     string `json:"passwordFile"`
}

// DeclaredVIP is one address on one interface. Both come from this file. A
// request names the entry and nothing else, so there is no path by which a
// caller chooses an address or an interface.
type DeclaredVIP struct {
	Name      string `json:"name"`
	Address   string `json:"address"` // CIDR, e.g. 192.0.2.50/24
	Interface string `json:"interface"`
}

// Prefix is the address as the kernel takes it.
func (v DeclaredVIP) Prefix() netip.Prefix {
	prefix, err := netip.ParsePrefix(v.Address)
	if err != nil {
		return netip.Prefix{}
	}
	return prefix
}

// Summary is what the agent account is allowed to learn about the declaration,
// and so what the server is allowed to learn: which units may be acted on with
// which verbs, which of the two holds a fence of each would get, whether a unit
// cannot be held at all, and the names of the clusters and addresses. Never a
// path, a system identifier, a port or an address -- those are the contents of
// a file the agent is deliberately unable to read, and a reader of this must
// not be able to rebuild the file from it.
//
// The field names are the report's and not this package's, because the agent
// posts this answer to the server unchanged: addresses is the report's word for
// what the rest of this package calls vips.
type Summary struct {
	State string `json:"state"`
	// Reason is why, where the state is not read. It is the one sentence per
	// state and never the loader's own, which quotes the file.
	Reason    string           `json:"reason,omitempty"`
	Digest    string           `json:"digest,omitempty"`
	Services  []SummaryService `json:"services"`
	Clusters  []string         `json:"clusters"`
	Addresses []string         `json:"addresses"`
	Drills    []string         `json:"drills"`
}

// SummaryService is one declared unit as the answer carries it. Hold, Reason
// and Remedy are filled in from what systemd says now, by the one caller that
// has a host to ask; the rest comes from the file.
type SummaryService struct {
	Unit       string   `json:"unit"`
	Verbs      []string `json:"verbs"`
	Hold       string   `json:"hold,omitempty"`
	CannotHold bool     `json:"cannotHold,omitempty"`
	Reason     string   `json:"reason,omitempty"`
	Remedy     string   `json:"remedy,omitempty"`
	Held       bool     `json:"held,omitempty"`
}

// Allows reports whether this unit allows one verb.
func (s SummaryService) Allows(verb string) bool { return slices.Contains(s.Verbs, verb) }

// Summary builds the agent's view of this declaration: the names and the verbs
// in the file, and nothing else in it. The lists are empty and not nil, because
// a declaration that names no cluster has to read as one that names no cluster
// rather than as one nobody asked about.
func (d Declared) Summary() Summary {
	summary := Summary{
		State: d.State, Reason: declarationStateReason(d.State), Digest: d.Digest,
		Services: []SummaryService{}, Clusters: []string{}, Addresses: []string{}, Drills: []string{},
	}
	for _, service := range d.Services {
		summary.Services = append(summary.Services, SummaryService{Unit: service.Unit, Verbs: service.Verbs()})
	}
	for _, cluster := range d.Postgres {
		summary.Clusters = append(summary.Clusters, cluster.Cluster)
	}
	for _, vip := range d.VIPs {
		summary.Addresses = append(summary.Addresses, vip.Name)
	}
	for _, drill := range d.Drills {
		summary.Drills = append(summary.Drills, drill.Name)
	}
	return summary
}

// declarationStateReason is why a declaration allows nothing, in the one
// sentence per state that says nothing about the file or the host.
//
// The loader's own reason is deliberately not used. It quotes both -- the path
// it would not follow, the mode it found, the address it could not parse -- and
// the whole point of this answer is that it cannot be used to rebuild either.
// The detail stays on the host, where `actuator check` prints it to the one
// person who can already read the file.
func declarationStateReason(state string) string {
	switch state {
	case DeclarationMissing:
		return "this host has no declaration, so it allows nothing; write one to say what it allows"
	case DeclarationUnsafe:
		return "this host's declaration, or a directory above it, is not owned by root or can be written by " +
			"someone else, so it was refused unread; the actuator's own check on the host says which"
	case DeclarationMalformed:
		return "this host's declaration did not pass the actuator's own rules and was refused whole; " +
			"the actuator's own check on the host says which rule"
	case DeclarationTooLarge:
		return "this host's declaration is larger than the actuator reads"
	}
	return ""
}

// notDeclared is the refusal every lookup gives when the declaration does not
// name what was asked for. The reason names the file and the entry to add,
// because the operator reading it is the only one who can change it.
func (d Declared) notDeclared(what string) error {
	if d.State != DeclarationRead {
		return fmt.Errorf("%s is %s, so nothing is allowed: %s", DeclarationPath, d.State, d.reasonOrDefault())
	}
	return fmt.Errorf("%s does not declare %s", DeclarationPath, what)
}

func (d Declared) reasonOrDefault() string {
	if d.Reason != "" {
		return d.Reason
	}
	if d.State == DeclarationMissing {
		return "there is no such file; create it to declare what this host allows"
	}
	return d.State
}

// Service is the entry that grants verb on unit, or the refusal that says it
// is not declared.
func (d Declared) Service(unit, verb string) (DeclaredService, error) {
	for _, service := range d.Services {
		if service.Unit != unit {
			continue
		}
		if !service.Allows(verb) {
			return DeclaredService{}, fmt.Errorf("%s declares %s but not %q on it (it declares %v)", DeclarationPath, unit, verb, service.Verbs())
		}
		return service, nil
	}
	return DeclaredService{}, d.notDeclared(fmt.Sprintf("%q on %s", verb, unit))
}

// Cluster is the declared cluster by that name, or the refusal.
func (d Declared) Cluster(name string) (DeclaredCluster, error) {
	for _, cluster := range d.Postgres {
		if cluster.Cluster == name {
			return cluster, nil
		}
	}
	return DeclaredCluster{}, d.notDeclared("the postgres cluster " + name)
}

// VIP is the declared address by that name, or the refusal.
func (d Declared) VIP(name string) (DeclaredVIP, error) {
	for _, vip := range d.VIPs {
		if vip.Name == name {
			return vip, nil
		}
	}
	return DeclaredVIP{}, d.notDeclared("the vip " + name)
}

// declarationFile is the document itself. Version is required: a file without
// one was written against no format at all.
type declarationFile struct {
	Version  int               `json:"version"`
	Services []DeclaredService `json:"services"`
	Postgres []DeclaredCluster `json:"postgres"`
	VIPs     []DeclaredVIP     `json:"vips"`
	Drills   []DeclaredDrill   `json:"drills"`
}

// Loader reads a declaration. The zero value reads the real host; Owner is a
// seam because a test cannot create a file root owns, and the owner is the one
// part of the check that cannot be set up from user space. Modes are always
// the file's real modes.
type Loader struct {
	Owner func(fs.FileInfo) (uid uint32, ok bool)
}

// LoadDeclaration reads the declaration this host is running under.
func LoadDeclaration() Declared { return Loader{}.Load(DeclarationPath) }

// Load reads a declaration and refuses it whole on anything it does not like.
// A refusal declares nothing: half a declaration is a host where some of the
// limits hold and nobody can say which.
func (l Loader) Load(path string) Declared {
	raw, state, reason := l.read(path)
	if state != DeclarationRead {
		return Declared{State: state, Reason: reason}
	}
	digest := digestOf(raw)
	file, err := decodeDeclaration(raw)
	if err != nil {
		return Declared{State: DeclarationMalformed, Digest: digest, Reason: err.Error()}
	}
	return Declared{
		State: DeclarationRead, Digest: digest,
		Services: file.Services, Postgres: file.Postgres, VIPs: file.VIPs, Drills: file.Drills,
	}
}

// read returns the file's bytes, or the state that says why there are none.
func (l Loader) read(path string) ([]byte, string, string) {
	// Whether the file is there is settled before whether it is safe: most
	// hosts declare nothing, and one with no declaration must read as one with
	// no declaration rather than as one somebody tampered with.
	//
	// O_NOFOLLOW is why a symbolic link cannot stand in for the file, and
	// O_NONBLOCK is why a named pipe in its place cannot hold a root process
	// open forever. Neither changes how a plain file reads.
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		switch {
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
			return nil, DeclarationMissing, ""
		case errors.Is(err, syscall.ELOOP):
			return nil, DeclarationUnsafe, fmt.Sprintf("%s is a symbolic link", path)
		default:
			return nil, DeclarationUnsafe, fmt.Sprintf("%s could not be opened: %v", path, err)
		}
	}
	defer file.Close()
	if reason, ok := l.checkDirectories(path); !ok {
		return nil, DeclarationUnsafe, reason
	}
	// The check is on the open file and not on its path: between a stat and an
	// open a path can be made to point somewhere else, and a handle cannot.
	info, err := file.Stat()
	if err != nil {
		return nil, DeclarationUnsafe, fmt.Sprintf("%s could not be read", path)
	}
	if !info.Mode().IsRegular() {
		return nil, DeclarationUnsafe, fmt.Sprintf("%s is not a plain file", path)
	}
	if reason, ok := l.checkOwnerAndMode(path, info, false); !ok {
		return nil, DeclarationUnsafe, reason
	}
	raw, err := io.ReadAll(io.LimitReader(file, MaxDeclarationBytes+1))
	if err != nil {
		return nil, DeclarationUnsafe, fmt.Sprintf("%s could not be read", path)
	}
	if len(raw) > MaxDeclarationBytes {
		return nil, DeclarationTooLarge, fmt.Sprintf("the declaration is over %d bytes", MaxDeclarationBytes)
	}
	return raw, DeclarationRead, ""
}

// checkDirectories holds every directory from the root down to the file to the
// same rule as the file. A declaration in a directory somebody else can write
// is a declaration somebody else can replace.
func (l Loader) checkDirectories(path string) (string, bool) {
	if !filepath.IsAbs(path) {
		return fmt.Sprintf("%s is not an absolute path", path), false
	}
	dir := filepath.Dir(filepath.Clean(path))
	var chain []string
	for {
		chain = append(chain, dir)
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	slices.Reverse(chain)
	for _, dir := range chain {
		info, err := os.Lstat(dir)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
				return "", true // a directory that went away under an open file
			}
			return fmt.Sprintf("%s could not be read", dir), false
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Sprintf("%s is a symbolic link", dir), false
		}
		if !info.IsDir() {
			return "", true // likewise: there is no file under a file
		}
		if reason, ok := l.checkOwnerAndMode(dir, info, true); !ok {
			return reason, false
		}
	}
	return "", true
}

// checkOwnerAndMode is the whole permission rule: root owns it and nobody else
// may write it. A directory others can write passes only when it is sticky,
// because the sticky bit is exactly the promise this check needs, that only an
// entry's owner can replace the entry. No such exception holds for a file.
func (l Loader) checkOwnerAndMode(path string, info fs.FileInfo, directory bool) (string, bool) {
	owner := l.Owner
	if owner == nil {
		owner = fileOwner
	}
	uid, ok := owner(info)
	if !ok {
		return fmt.Sprintf("the owner of %s could not be read", path), false
	}
	if uid != 0 {
		return fmt.Sprintf("%s is owned by uid %d, not root", path, uid), false
	}
	perm := info.Mode().Perm()
	if perm&0o022 != 0 && !(directory && info.Mode()&fs.ModeSticky != 0) {
		return fmt.Sprintf("%s is mode 0%03o, writable by someone other than root", path, perm), false
	}
	return "", true
}

func fileOwner(info fs.FileInfo) (uint32, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return stat.Uid, true
}

func digestOf(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])[:16]
}

// A unit as systemd would take it, and nothing else. The suffixes are the ones
// an action in this product applies to. A bare template (getty@.service) is
// refused separately: systemd cannot start, stop or mask one.
var unitName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:_.\\@-]{0,126}\.(service|socket|timer|target|path|mount)$`)

// A cluster or vip name, and an interface name. Both become nothing but a map
// key or an argument in a fixed argv, and both are held to a shape anyway:
// this is the second lock on that door rather than the first.
var (
	declaredName  = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)
	accountName   = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}\$?$`)
	interfaceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,14}$`)
	identifier    = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,62}$`)
	systemID      = regexp.MustCompile(`^[0-9]{1,20}$`)
)

// decodeDeclaration parses the document and refuses everything about it that
// the actuator could not act on without guessing. Unknown keys are refused
// too, so a typo turns nothing off quietly.
func decodeDeclaration(raw []byte) (declarationFile, error) {
	var file declarationFile
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		return declarationFile{}, fmt.Errorf("the declaration is not the document this build reads: %v", err)
	}
	if decoder.More() {
		return declarationFile{}, errors.New("the declaration holds more than one document")
	}
	if file.Version != DeclarationVersion {
		return declarationFile{}, fmt.Errorf("the declaration says version %d; this build reads version %d only", file.Version, DeclarationVersion)
	}
	if err := checkServices(file.Services); err != nil {
		return declarationFile{}, err
	}
	if err := checkClusters(file.Postgres); err != nil {
		return declarationFile{}, err
	}
	if err := checkVIPs(file.VIPs); err != nil {
		return declarationFile{}, err
	}
	// Drills are checked last and against the clusters, because a drill
	// directory inside a live cluster's socket directory is a refusal neither
	// list can make on its own.
	if err := checkDrills(file.Drills, file.Postgres); err != nil {
		return declarationFile{}, err
	}
	return file, nil
}

func checkServices(services []DeclaredService) error {
	if len(services) > MaxDeclarationEntries {
		return fmt.Errorf("the declaration names %d services, more than the %d this build reads", len(services), MaxDeclarationEntries)
	}
	seen := map[string]bool{}
	for _, service := range services {
		if !unitName.MatchString(service.Unit) {
			return fmt.Errorf("%q is not a unit name this build acts on", clip(service.Unit))
		}
		if strings.HasSuffix(strings.SplitN(service.Unit, ".", 2)[0], "@") {
			return fmt.Errorf("%s is a template, not a unit; name the instance", service.Unit)
		}
		if seen[service.Unit] {
			return fmt.Errorf("%s is declared twice, so nothing says which entry decides", service.Unit)
		}
		seen[service.Unit] = true
		if len(service.Verbs()) == 0 {
			return fmt.Errorf("%s is declared with no verb, which allows nothing; remove it or say what it allows", service.Unit)
		}
		if service.Fence {
			if service.Ports == nil {
				return fmt.Errorf("%s declares a fence but no ports; a fence proves its ports are closed, so say which they are (use [] for a service that listens on none)", service.Unit)
			}
			if len(*service.Ports) > 16 {
				return fmt.Errorf("%s names %d ports, more than the 16 this build proves", service.Unit, len(*service.Ports))
			}
			for _, port := range *service.Ports {
				if port < 1 || port > 65535 {
					return fmt.Errorf("%s names port %d, which is not a port", service.Unit, port)
				}
			}
		}
	}
	return nil
}

func checkClusters(clusters []DeclaredCluster) error {
	if len(clusters) > MaxDeclarationEntries {
		return fmt.Errorf("the declaration names %d clusters, more than the %d this build reads", len(clusters), MaxDeclarationEntries)
	}
	seen := map[string]bool{}
	for i := range clusters {
		cluster := &clusters[i]
		if !declaredName.MatchString(cluster.Cluster) {
			return fmt.Errorf("%q is not a cluster name (lower case, digits, - and _)", clip(cluster.Cluster))
		}
		if seen[cluster.Cluster] {
			return fmt.Errorf("the cluster %s is declared twice", cluster.Cluster)
		}
		seen[cluster.Cluster] = true
		if !systemID.MatchString(cluster.SystemIdentifier) {
			return fmt.Errorf("the cluster %s has no system identifier; without one a promote could run on any host that answered", cluster.Cluster)
		}
		if cluster.SocketDir == "" && cluster.Host == "" {
			return fmt.Errorf("the cluster %s says neither a socket directory nor a host", cluster.Cluster)
		}
		if cluster.SocketDir != "" && cluster.Host != "" {
			return fmt.Errorf("the cluster %s says both a socket directory and a host; they are alternatives", cluster.Cluster)
		}
		if cluster.SocketDir != "" && !filepath.IsAbs(cluster.SocketDir) {
			return fmt.Errorf("the cluster %s names a socket directory that is not an absolute path", cluster.Cluster)
		}
		if cluster.PasswordFile != "" && !filepath.IsAbs(cluster.PasswordFile) {
			return fmt.Errorf("the cluster %s names a password file that is not an absolute path", cluster.Cluster)
		}
		if cluster.Port == 0 {
			cluster.Port = DefaultPostgresPort
		}
		if cluster.Port < 1 || cluster.Port > 65535 {
			return fmt.Errorf("the cluster %s names port %d, which is not a port", cluster.Cluster, cluster.Port)
		}
		if cluster.Database == "" {
			cluster.Database = "postgres"
		}
		if !identifier.MatchString(cluster.Database) {
			return fmt.Errorf("the cluster %s names a database this build will not quote", cluster.Cluster)
		}
		if cluster.User == "" {
			return fmt.Errorf("the cluster %s names no role to connect as", cluster.Cluster)
		}
		if !identifier.MatchString(cluster.User) {
			return fmt.Errorf("the cluster %s names a role this build will not quote", cluster.Cluster)
		}
	}
	return nil
}

func checkVIPs(vips []DeclaredVIP) error {
	if len(vips) > MaxDeclarationEntries {
		return fmt.Errorf("the declaration names %d addresses, more than the %d this build reads", len(vips), MaxDeclarationEntries)
	}
	seen := map[string]bool{}
	for _, vip := range vips {
		if !declaredName.MatchString(vip.Name) {
			return fmt.Errorf("%q is not a vip name (lower case, digits, - and _)", clip(vip.Name))
		}
		if seen[vip.Name] {
			return fmt.Errorf("the vip %s is declared twice", vip.Name)
		}
		seen[vip.Name] = true
		prefix, err := netip.ParsePrefix(vip.Address)
		if err != nil {
			return fmt.Errorf("the vip %s names %q, which is not an address with a prefix length such as 192.0.2.50/24", vip.Name, clip(vip.Address))
		}
		// IPv4 only in this build. Moving an address means telling the
		// neighbours it moved, and this build sends a gratuitous ARP and
		// nothing else; an IPv6 entry would be added and never announced,
		// which is an address that silently does not move.
		if !prefix.Addr().Is4() {
			return fmt.Errorf("the vip %s is IPv6; this build moves IPv4 addresses only, because it announces a move by ARP", vip.Name)
		}
		if prefix.Addr() != prefix.Addr().Unmap() || prefix.Bits() < 0 {
			return fmt.Errorf("the vip %s names an address this build does not read", vip.Name)
		}
		if !interfaceName.MatchString(vip.Interface) {
			return fmt.Errorf("the vip %s names %q, which is not an interface name", vip.Name, clip(vip.Interface))
		}
	}
	return nil
}

// clip bounds what a refusal quotes back. A declaration can hold a long value
// and the refusal is read in a journal.
func clip(value string) string {
	value = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return '?'
		}
		return r
	}, value)
	if len(value) > 64 {
		return value[:64] + "..."
	}
	return value
}
