package protection

import "testing"

// Counting transactions is the only way a replica's distance from its source
// can be stated in a unit that means the same thing on both engines, across
// a change of source, and on a server whose binary log files have been
// renumbered. Bytes do not survive any of those, and seconds are the figure
// Seconds_Behind_Source is.
func TestAGTIDSetIsCountedInTransactions(t *testing.T) {
	cases := []struct {
		name  string
		set   string
		count int64
		valid bool
	}{
		// A server that has committed nothing has an empty set, which is a
		// real answer and not a missing one.
		{"empty", "", 0, true},
		{"one transaction", "3e11fa47-71ca-11e1-9e33-c80aa9429562:1", 1, true},
		{"one range", "3e11fa47-71ca-11e1-9e33-c80aa9429562:1-5", 5, true},
		{"two ranges of one source", "3e11fa47-71ca-11e1-9e33-c80aa9429562:1-5:11-20", 15, true},
		{"two sources", "3e11fa47-71ca-11e1-9e33-c80aa9429562:1-5,8a2c1b90-0000-0000-0000-000000000001:1-3", 8, true},
		// The server writes a long set across several lines.
		{"wrapped across lines", "3e11fa47-71ca-11e1-9e33-c80aa9429562:1-5,\n8a2c1b90-0000-0000-0000-000000000001:1-3", 8, true},
		{"a range that is one transaction wide", "3e11fa47-71ca-11e1-9e33-c80aa9429562:7-7", 1, true},
		// Two writings of the same transactions are one set, so a server that
		// lists a source twice is not counted twice.
		{"the same range twice", "3e11fa47-71ca-11e1-9e33-c80aa9429562:1-10,3e11fa47-71ca-11e1-9e33-c80aa9429562:1-10", 10, true},
		{"ranges that touch", "3e11fa47-71ca-11e1-9e33-c80aa9429562:1-5:6-10", 10, true},
		{"ranges that overlap", "3e11fa47-71ca-11e1-9e33-c80aa9429562:1-8:5-10", 10, true},
		// The server writes the identity in either case and they are the same
		// server.
		{"the same source in two cases", "3E11FA47-71CA-11E1-9E33-C80AA9429562:1-5,3e11fa47-71ca-11e1-9e33-c80aa9429562:6-10", 10, true},
		// MariaDB writes domain-server-sequence, and the sequence is the
		// highest one reached rather than a range.
		{"a MariaDB position", "0-1-100", 100, true},
		{"two MariaDB domains", "0-1-100,1-2-50", 150, true},
		{"a MariaDB domain at nought", "0-1-0", 0, true},
		{"a word", "nothing-like-a-set", 0, false},
		{"a range that runs backwards", "3e11fa47-71ca-11e1-9e33-c80aa9429562:9-2", 0, false},
		{"a source with no interval", "3e11fa47-71ca-11e1-9e33-c80aa9429562", 0, false},
		{"a sequence that is not a number", "3e11fa47-71ca-11e1-9e33-c80aa9429562:one", 0, false},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			set, ok := parseGTIDSet(test.set)

			if ok != test.valid {
				t.Fatalf("parsed %v, want %v", ok, test.valid)
			}
			if !ok {
				return
			}
			if got := set.count(); got != test.count {
				t.Errorf("counted %d transactions, want %d", got, test.count)
			}
		})
	}
}

// How far behind an applier is, as a number of transactions. The subtraction
// is the whole point: a replica's own set holds transactions its source never
// had, so comparing the two counts would answer with the wrong sign.
func TestWhatOneGTIDSetHoldsAndAnotherDoesNot(t *testing.T) {
	const source = "3e11fa47-71ca-11e1-9e33-c80aa9429562"
	const other = "8a2c1b90-0000-0000-0000-000000000001"

	cases := []struct {
		name       string
		received   string
		applied    string
		pending    int64
		comparable bool
	}{
		{"caught up", source + ":1-100", source + ":1-100", 0, true},
		{"ten behind", source + ":1-100", source + ":1-90", 10, true},
		{"nothing applied yet", source + ":1-100", "", 100, true},
		{"nothing received", "", source + ":1-100", 0, true},
		{"a hole in the middle", source + ":1-100", source + ":1-50:61-100", 10, true},
		// A replica that was written to directly has transactions of its own.
		// Counting sets rather than subtracting them would make this replica
		// look ahead of its source.
		{"the replica has transactions of its own", source + ":1-100", source + ":1-100," + other + ":1-7", 0, true},
		{"the replica is behind and has its own", source + ":1-100", source + ":1-90," + other + ":1-7", 10, true},
		{"MariaDB, ten behind", "0-1-100", "0-1-90", 10, true},
		{"MariaDB, a second domain behind", "0-1-100,1-2-50", "0-1-100,1-2-40", 10, true},
		{"a set that would not parse", source + ":1-100", "nothing-like-a-set", 0, false},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			pending, ok := gtidTransactionsPending(test.received, test.applied)

			if ok != test.comparable {
				t.Fatalf("comparable %v, want %v", ok, test.comparable)
			}
			if !ok {
				return
			}
			if pending != test.pending {
				t.Errorf("%d transactions pending, want %d", pending, test.pending)
			}
		})
	}
}

// The set is clipped before it is reported, because a server that has
// followed many sources has an unbounded one. The count is taken from the
// whole set first, so clipping never changes a figure a verdict reads.
func TestAClippedSetStillCountsTheWholeOne(t *testing.T) {
	var long string
	for i := range 40 {
		if i > 0 {
			long += ","
		}
		long += string(rune('a'+i%20)) + string(rune('a'+i/20)) + "b2c3d4-0000-0000-0000-00000000000f:1-10"
	}

	reported := describeGTIDSet(long, true, "ON")

	if reported.Transactions == nil {
		t.Fatal("a clipped set reports no count at all")
	}
	if *reported.Transactions != 400 {
		t.Fatalf("counted %d transactions, want 400 from the whole set", *reported.Transactions)
	}
	if !reported.SetTruncated {
		t.Error("a clipped set does not say it was clipped")
	}
	if len(reported.Set) > MaxTextChars+3 {
		t.Errorf("the reported set is %d characters, over the cap", len(reported.Set))
	}
}

// A set the agent could not parse reports no count at all rather than nought,
// because nought transactions is what an empty server says and this is not
// that.
func TestASetThatWouldNotParseReportsNoCountRatherThanNought(t *testing.T) {
	reported := describeGTIDSet("nothing-like-a-set", true, "ON")

	if reported.Transactions != nil {
		t.Errorf("counted %d transactions from a set that would not parse", *reported.Transactions)
	}
	if reported.Set == "" {
		t.Error("the set itself was dropped, so nobody can see what would not parse")
	}
}
