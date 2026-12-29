package protection

import (
	"slices"
	"strconv"
	"strings"
)

// Global transaction identifiers, and why this file does arithmetic on them.
//
// How far behind a replica is has to be stated in some unit, and the three on
// offer are bytes, seconds and transactions.
//
// Bytes are what PostgreSQL gives and these engines do not. A replica reports
// how far it has read into its source's binary log and how far it has
// applied, but the two are offsets into files that may be different files, so
// subtracting them means anything only while the names agree.
//
// Seconds are Seconds_Behind_Source, whose every failure is written on the
// field that carries it.
//
// Transactions survive all of it: a change of source, a renumbered log, a
// replica with writes of its own. So the figure this product compares is how
// many transactions a replica has received and not yet run, and it is
// obtained by subtracting one identifier set from another rather than by
// subtracting their sizes -- a replica written to directly holds transactions
// its source never had, and comparing counts would report such a replica as
// ahead of the server it follows.
//
// Two grammars reach the same model. MySQL writes a source identity and the
// intervals of sequence numbers it holds, "uuid:1-5:11-20". MariaDB writes a
// domain, a server and the highest sequence it has reached, "0-1-100", which
// stands for every sequence in that domain up to that number.

// gtidRange is one closed interval of sequence numbers.
type gtidRange struct{ from, to int64 }

// gtidSet is an identifier set, normalised: the ranges under each source are
// sorted and merged, so two sets written differently compare equal.
type gtidSet struct {
	sources map[string][]gtidRange
}

// count is how many transactions the set names.
func (s gtidSet) count() int64 {
	var total int64
	for _, ranges := range s.sources {
		for _, r := range ranges {
			total += r.to - r.from + 1
		}
	}
	return total
}

// without is what this set holds and the other does not.
func (s gtidSet) without(other gtidSet) gtidSet {
	result := gtidSet{sources: map[string][]gtidRange{}}
	for source, ranges := range s.sources {
		remaining := ranges
		for _, cut := range other.sources[source] {
			var next []gtidRange
			for _, r := range remaining {
				next = append(next, r.without(cut)...)
			}
			remaining = next
		}
		if len(remaining) > 0 {
			result.sources[source] = remaining
		}
	}
	return result
}

// without is this range with another taken out of it, which leaves nothing,
// one range, or the two ends of one.
func (r gtidRange) without(cut gtidRange) []gtidRange {
	switch {
	case cut.to < r.from || cut.from > r.to:
		return []gtidRange{r}
	case cut.from <= r.from && cut.to >= r.to:
		return nil
	case cut.from <= r.from:
		return []gtidRange{{cut.to + 1, r.to}}
	case cut.to >= r.to:
		return []gtidRange{{r.from, cut.from - 1}}
	default:
		return []gtidRange{{r.from, cut.from - 1}, {cut.to + 1, r.to}}
	}
}

// parseGTIDSet reads either grammar. It returns false rather than a partial
// set: a set read in part would be a count a verdict could act on, and a
// count that is too small places a replica nearer its source than it is.
func parseGTIDSet(text string) (gtidSet, bool) {
	set := gtidSet{sources: map[string][]gtidRange{}}
	text = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' || r == ' ' {
			return -1
		}
		return r
	}, text)
	if text == "" {
		return set, true
	}
	for _, entry := range strings.Split(text, ",") {
		if entry == "" {
			continue
		}
		source, ranges, ok := parseGTIDEntry(entry)
		if !ok {
			return gtidSet{}, false
		}
		set.sources[source] = append(set.sources[source], ranges...)
	}
	for source, ranges := range set.sources {
		set.sources[source] = mergeRanges(ranges)
	}
	return set, true
}

// parseGTIDEntry reads one comma-separated entry in whichever grammar wrote
// it. A colon makes it MySQL's; otherwise the three dash-separated numbers
// make it MariaDB's.
func parseGTIDEntry(entry string) (string, []gtidRange, bool) {
	if source, intervals, found := strings.Cut(entry, ":"); found {
		if source == "" || intervals == "" {
			return "", nil, false
		}
		var ranges []gtidRange
		for _, interval := range strings.Split(intervals, ":") {
			r, ok := parseGTIDInterval(interval)
			if !ok {
				return "", nil, false
			}
			ranges = append(ranges, r)
		}
		return strings.ToLower(source), ranges, true
	}
	// MariaDB: domain-server-sequence. The sequence is the highest reached in
	// that domain, so it stands for every one up to it. The server is not
	// part of the key: a domain that changed its writing server is one
	// sequence of transactions and not two.
	parts := strings.Split(entry, "-")
	if len(parts) != 3 {
		return "", nil, false
	}
	domain, errDomain := strconv.ParseInt(parts[0], 10, 64)
	if _, err := strconv.ParseInt(parts[1], 10, 64); err != nil || errDomain != nil {
		return "", nil, false
	}
	sequence, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || sequence < 0 {
		return "", nil, false
	}
	if sequence == 0 {
		return strconv.FormatInt(domain, 10), nil, true
	}
	return strconv.FormatInt(domain, 10), []gtidRange{{1, sequence}}, true
}

// parseGTIDInterval reads "n" or "n-m". A range that runs backwards is
// refused rather than normalised: it is not something a server writes, so a
// reader that fixed it would be reading a set this agent does not understand.
func parseGTIDInterval(interval string) (gtidRange, bool) {
	from, to, found := strings.Cut(interval, "-")
	start, err := strconv.ParseInt(from, 10, 64)
	if err != nil || start < 1 {
		return gtidRange{}, false
	}
	if !found {
		return gtidRange{start, start}, true
	}
	end, err := strconv.ParseInt(to, 10, 64)
	if err != nil || end < start {
		return gtidRange{}, false
	}
	return gtidRange{start, end}, true
}

func mergeRanges(ranges []gtidRange) []gtidRange {
	slices.SortFunc(ranges, func(a, b gtidRange) int {
		if a.from != b.from {
			return int(a.from - b.from)
		}
		return int(a.to - b.to)
	})
	var merged []gtidRange
	for _, r := range ranges {
		if len(merged) > 0 && r.from <= merged[len(merged)-1].to+1 {
			if r.to > merged[len(merged)-1].to {
				merged[len(merged)-1].to = r.to
			}
			continue
		}
		merged = append(merged, r)
	}
	return merged
}

// gtidTransactionsPending is how many transactions one set holds and another
// does not. False means one of the two would not parse, which is reported as
// no figure rather than as nought.
func gtidTransactionsPending(received, applied string) (int64, bool) {
	taken, ok := parseGTIDSet(received)
	if !ok {
		return 0, false
	}
	run, ok := parseGTIDSet(applied)
	if !ok {
		return 0, false
	}
	return taken.without(run).count(), true
}

// describeGTIDSet is what goes in the report: the set itself, clipped, with
// the count taken from the whole of it first so that clipping never changes a
// figure a verdict reads.
func describeGTIDSet(set string, known bool, mode string) *GTID {
	reported := &GTID{Known: known, Mode: clipName(mode)}
	if parsed, ok := parseGTIDSet(set); ok {
		count := parsed.count()
		reported.Transactions = &count
	}
	reported.Set = clipText(set)
	reported.SetTruncated = reported.Set != set
	return reported
}
