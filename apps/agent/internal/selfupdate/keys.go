package selfupdate

// releaseKeys are the ed25519 public keys, in standard base64, whose
// signatures this build will install. They are committed rather than passed in
// with -ldflags so that a change to what the fleet trusts shows up in a diff a
// reviewer reads, and so two builds of the same tag trust the same keys.
//
// Their private halves are generated offline with `tools/release-sign keygen`
// and never reach the server. That is the whole protection: a server that is
// taken over can rewrite a heartbeat, but it cannot produce a signature it was
// never given the key for. docs/release-signing.md holds the custody rules and
// the revocation procedure.
//
// EMPTY ON PURPOSE. No production key has been generated; who holds one is an
// open decision. While this list is empty the agent refuses every update with
// reason no_release_key and installs nothing, which is the safe reading: a
// build that cannot check a signature must not take a binary on trust.
//
// To adopt a key, paste what `tools/release-sign keygen` printed:
//
//	"<44 base64 characters>", // key1 (active), generated <date>, held by <who>
//	"<44 base64 characters>", // key2 (standby), offline
//
// Never paste the key the tests use. It is published in
// docs/contracts/agent-server.json, so anything signed with it is signed by
// anyone; TestTheTestVectorKeyIsNotTrusted fails if it appears here.
var releaseKeys = []string{}
