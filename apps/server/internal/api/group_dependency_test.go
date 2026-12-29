package api

import (
	"net/http"
	"strings"
	"testing"
)

// A shared base goes first. A group names the groups it needs in place before
// it can come up -- in practice the directory, or whatever every other group
// resolves a name against -- and the order is one way round.
//
// These hold the list itself. What the order does to a failover is held in the
// domain, where the plan refuses a group whose base is half moved.

// dependencyGroup is a group with no members, which is all these tests need:
// they are about the list, not about what is in the group.
func dependencyGroup(f *protectionFixture, name string) string {
	f.t.Helper()
	return f.create(`{"name":"` + name + `","primarySiteId":"` + f.seoul +
		`","recoverySiteId":"` + f.busan + `","profileId":"general","tier":"a2","owner":{"kind":"user","id":"kim"}}`).ID
}

func TestAGroupNamesWhatItNeedsInPlaceFirst(t *testing.T) {
	f := newProtectionFixture(t)
	directory := dependencyGroup(f, "Directory")
	ledger := f.create(`{"name":"Ledger","primarySiteId":"` + f.seoul + `","recoverySiteId":"` + f.busan +
		`","profileId":"general","tier":"a2","owner":{"kind":"user","id":"kim"},"dependsOn":["` + directory + `"]}`)
	if len(ledger.DependsOn) != 1 || ledger.DependsOn[0] != directory {
		t.Fatalf("the group does not carry what it depends on: %v", ledger.DependsOn)
	}
	stored, ok := f.memory.ProtectionGroup(ledger.ID)
	if !ok || len(stored.DependsOn) != 1 {
		t.Fatalf("it did not survive the store: %+v", stored.DependsOn)
	}
}

func TestAGroupCannotDependOnItself(t *testing.T) {
	f := newProtectionFixture(t)
	ledger := dependencyGroup(f, "Ledger")
	got := f.call(http.MethodPut, "/api/v1/protection-groups/"+ledger,
		`{"id":"`+ledger+`","name":"Ledger","primarySiteId":"`+f.seoul+`","recoverySiteId":"`+f.busan+
			`","profileId":"general","tier":"a2","owner":{"kind":"user","id":"kim"},"dependsOn":["`+ledger+`"]}`)
	if got.Code != http.StatusBadRequest {
		t.Fatalf("a group depending on itself = %d %s", got.Code, got.Body.String())
	}
	if !strings.Contains(got.Body.String(), "itself") {
		t.Fatalf("the refusal does not say what is wrong: %s", got.Body.String())
	}
}

func TestTwoGroupsThatEachNeedTheOtherFirstAreRefused(t *testing.T) {
	f := newProtectionFixture(t)
	directory := dependencyGroup(f, "Directory")
	ledger := f.create(`{"name":"Ledger","primarySiteId":"` + f.seoul + `","recoverySiteId":"` + f.busan +
		`","profileId":"general","tier":"a2","owner":{"kind":"user","id":"kim"},"dependsOn":["` + directory + `"]}`)
	// Now point the directory back at the ledger. There is no order that
	// satisfies both, and the night of the disaster is the worst time to find
	// that out.
	got := f.call(http.MethodPut, "/api/v1/protection-groups/"+directory,
		`{"id":"`+directory+`","name":"Directory","primarySiteId":"`+f.seoul+`","recoverySiteId":"`+f.busan+
			`","profileId":"general","tier":"a2","owner":{"kind":"user","id":"kim"},"dependsOn":["`+ledger.ID+`"]}`)
	if got.Code != http.StatusBadRequest {
		t.Fatalf("a circle of groups = %d %s", got.Code, got.Body.String())
	}
	for _, want := range []string{"circle", "shared base"} {
		if !strings.Contains(got.Body.String(), want) {
			t.Fatalf("the refusal does not say %q: %s", want, got.Body.String())
		}
	}
}

func TestALongerCircleIsRefusedToo(t *testing.T) {
	f := newProtectionFixture(t)
	// a <- b <- c, then c <- a.
	first := dependencyGroup(f, "One")
	second := f.create(`{"name":"Two","primarySiteId":"` + f.seoul + `","recoverySiteId":"` + f.busan +
		`","profileId":"general","tier":"a2","owner":{"kind":"user","id":"kim"},"dependsOn":["` + first + `"]}`)
	third := f.create(`{"name":"Three","primarySiteId":"` + f.seoul + `","recoverySiteId":"` + f.busan +
		`","profileId":"general","tier":"a2","owner":{"kind":"user","id":"kim"},"dependsOn":["` + second.ID + `"]}`)
	got := f.call(http.MethodPut, "/api/v1/protection-groups/"+first,
		`{"id":"`+first+`","name":"One","primarySiteId":"`+f.seoul+`","recoverySiteId":"`+f.busan+
			`","profileId":"general","tier":"a2","owner":{"kind":"user","id":"kim"},"dependsOn":["`+third.ID+`"]}`)
	if got.Code != http.StatusBadRequest {
		t.Fatalf("a circle through three groups = %d %s", got.Code, got.Body.String())
	}
}

func TestAGroupCannotDependOnOneThatIsNotThere(t *testing.T) {
	f := newProtectionFixture(t)
	got := f.call(http.MethodPost, "/api/v1/protection-groups",
		`{"name":"Ledger","primarySiteId":"`+f.seoul+`","recoverySiteId":"`+f.busan+
			`","profileId":"general","tier":"a2","owner":{"kind":"user","id":"kim"},"dependsOn":["group-that-does-not-exist"]}`)
	if got.Code != http.StatusBadRequest {
		t.Fatalf("a dependency on nothing = %d %s", got.Code, got.Body.String())
	}
	if !strings.Contains(got.Body.String(), "group-that-does-not-exist") {
		t.Fatalf("the refusal does not name it: %s", got.Body.String())
	}
}

func TestOneGroupIsNotNamedTwiceAndTheListIsBounded(t *testing.T) {
	f := newProtectionFixture(t)
	directory := dependencyGroup(f, "Directory")
	got := f.call(http.MethodPost, "/api/v1/protection-groups",
		`{"name":"Ledger","primarySiteId":"`+f.seoul+`","recoverySiteId":"`+f.busan+
			`","profileId":"general","tier":"a2","owner":{"kind":"user","id":"kim"},"dependsOn":["`+directory+`","`+directory+`"]}`)
	if got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), "twice") {
		t.Fatalf("a group named twice = %d %s", got.Code, got.Body.String())
	}
	many := make([]string, 0, protectionDependencyLimit+1)
	for index := 0; index <= protectionDependencyLimit; index++ {
		many = append(many, `"`+dependencyGroup(f, "Base "+string(rune('a'+index)))+`"`)
	}
	got = f.call(http.MethodPost, "/api/v1/protection-groups",
		`{"name":"Ledger","primarySiteId":"`+f.seoul+`","recoverySiteId":"`+f.busan+
			`","profileId":"general","tier":"a2","owner":{"kind":"user","id":"kim"},"dependsOn":[`+strings.Join(many, ",")+`]}`)
	if got.Code != http.StatusBadRequest {
		t.Fatalf("%d dependencies = %d %s", len(many), got.Code, got.Body.String())
	}
	if !strings.Contains(got.Body.String(), "an estate rather than an order") {
		t.Fatalf("the refusal does not say why there is a limit: %s", got.Body.String())
	}
}
