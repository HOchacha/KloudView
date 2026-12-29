package selfupdate

// Updater is Plan with a memory of what it already turned down. Without one, a
// server advertising a build this agent refuses would cost a log line every
// heartbeat -- every 10 seconds by default -- and, for a refusal only the
// download reveals, the whole binary over the wire each time.
//
// The memory lives in the process, not on disk: a restart re-reports each
// refusal once, which is what an operator looking at a host after a restart
// wants to see.
type Updater struct {
	keys ReleaseKeys
	// reported maps a build to the reason it was turned down for.
	reported map[string]string
}

func NewUpdater(keys ReleaseKeys) *Updater {
	return &Updater{keys: keys, reported: map[string]string{}}
}

// Next reports the build to install or the refusal to log. A build already
// reported returns neither, so the caller does nothing and says nothing.
func (u *Updater) Next(currentVersion, targetVersion string, releases []Release) Decision {
	decision := u.keys.Plan(currentVersion, targetVersion, releases)
	key := buildKey(currentVersion, targetVersion, decision.Release.SHA256)
	if _, done := u.reported[key]; done {
		return Decision{}
	}
	// Only a refusal is remembered. A build that was offered and failed to
	// arrive is offered again next beat, because a server that was briefly
	// unreachable must not freeze this host on its old version.
	if decision.Refusal != "" {
		u.reported[key] = decision.Refusal
	}
	return decision
}

// Refuse records a refusal the download revealed, so the build is not fetched
// again.
func (u *Updater) Refuse(currentVersion, targetVersion string, release Release, reason string) {
	u.reported[buildKey(currentVersion, targetVersion, release.SHA256)] = reason
}

// Keys is what this updater trusts, so a caller can say at startup that it
// trusts nothing.
func (u *Updater) Keys() ReleaseKeys { return u.keys }

// buildKey names one claim: this version step, this binary. The digest is in
// it so a genuine build offered after a forged one at the same version is
// still judged on its own.
func buildKey(currentVersion, targetVersion, digest string) string {
	return currentVersion + "->" + targetVersion + "@" + digest
}
