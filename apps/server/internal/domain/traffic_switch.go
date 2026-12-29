package domain

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// When a failed server's replacement has been started, traffic has to move to
// it. This file is what an operator writes down beforehand so that the move is
// one reviewed action rather than something typed at three in the morning: a
// fixed webhook request, and a DNS update by RFC 2136.
//
// Two things in here are the whole point and everything else serves them.
//
// The first is that an accepted request is not a switch. A DNS server that
// answers NOERROR to an UPDATE and then keeps answering the old address has
// accepted and changed nothing, and on a bank's failover day that is the
// failure nobody notices until the customers do. So the outcome of a switch is
// never read from what the call returned; it is read from resolving the name
// at the resolvers the operator declared and comparing with what was asked
// for. What the call returned is recorded beside it as context.
//
// The second is that the only honest answer to "how long may clients keep the
// old address" is the TTL the record carried before the update. The new TTL
// says nothing about the answers already in caches. Where the name did not
// resolve beforehand, this says the old TTL is unknown rather than offering
// the new one as though it meant something.

// TrafficSwitchOutcome is three-valued, like every other verdict this product
// reaches. There is no fourth value and in particular no "accepted": an
// accepted request is unknown until something outside this server agrees.
type TrafficSwitchOutcome string

const (
	// TrafficTookEffect means the records were resolved at every declared
	// resolver and every one answered what was asked for.
	TrafficTookEffect TrafficSwitchOutcome = "took-effect"
	// TrafficDidNotTakeEffect means the opposite was proven: the resolvers
	// answered, and what they answered is not what was asked for. The DNS
	// server accepting the update does not soften this.
	TrafficDidNotTakeEffect TrafficSwitchOutcome = "did-not-take-effect"
	// TrafficUnknown is everything else: a resolver that did not answer, a
	// webhook that was accepted, resolvers that disagree, an attempt whose
	// answer was lost. It is the honest value far more often than the other
	// two, and saying so is the product.
	TrafficUnknown TrafficSwitchOutcome = "unknown"
)

// TrafficSwitchOutcomes are the three, in the order a reader meets them.
var TrafficSwitchOutcomes = []TrafficSwitchOutcome{TrafficTookEffect, TrafficDidNotTakeEffect, TrafficUnknown}

// TrafficRecordType is what a record answers with. Only the two address types:
// moving a CNAME or an MX is a different conversation with a different way of
// being checked, and guessing at it would be worse than not offering it.
const (
	TrafficRecordA    = "A"
	TrafficRecordAAAA = "AAAA"
)

// TrafficSwitch is one protection group's traffic switch, as a person wrote it
// down. A group has at most one, and either half may be absent: a site that
// moves traffic with a load balancer's API has a webhook and no DNS, and one
// that moves it by name has DNS and no webhook.
type TrafficSwitch struct {
	GroupID string            `json:"groupId"`
	Webhook *TrafficWebhook   `json:"webhook,omitempty"`
	DNS     *TrafficDNSPlan   `json:"dns,omitempty"`
	Note    string            `json:"note,omitempty"`
	Updated TrafficAuthorship `json:"updated"`
}

// TrafficAuthorship is who wrote this down and when. A switch is a standing
// instruction to change a bank's traffic, so the record says whose instruction
// it is without anybody having to read the audit log.
type TrafficAuthorship struct {
	At time.Time `json:"at"`
	By string    `json:"by,omitempty"`
}

// TrafficWebhook is one fixed request. Not a request builder: the method, the
// URL, which header carries which credential and the body are all settled when
// the switch is saved and reviewed, and a switch sends exactly that.
type TrafficWebhook struct {
	// Method is POST or PUT. A switch changes something at the far end.
	Method string `json:"method"`
	URL    string `json:"url"`
	// TrustMode, CARef, Pin and ServerName are how the endpoint's certificate
	// is checked; see tlsTrust in the api package. CARef names a credential
	// holding the authority's PEM, never the PEM itself, so it is not in the
	// database, any backup or any export.
	// An http URL carries none of these: there is nothing to check.
	TrustMode  string `json:"trustMode,omitempty"`
	CARef      string `json:"caRef,omitempty"`
	Pin        string `json:"pin,omitempty"`
	ServerName string `json:"serverName,omitempty"`
	// Headers are header names whose values come out of the credential
	// directory. The value is never here, never in an answer and never in the
	// audit log: what is written down is which file and which field in it.
	Headers []TrafficHeader `json:"headers"`
	// BodyTemplate is plain text with {{variable}} placeholders, checked
	// against a sample when the switch is saved so a typo is found then rather
	// than on the day.
	BodyTemplate   string `json:"bodyTemplate,omitempty"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
}

// TrafficHeader is one request header and where its value comes from.
type TrafficHeader struct {
	Name string `json:"name"`
	// CredentialRef names a file in the credential directory and Field the
	// key=value line in it.
	CredentialRef string `json:"credentialRef"`
	Field         string `json:"field"`
}

// TrafficDNSPlan is the RFC 2136 update, and how it will be checked.
type TrafficDNSPlan struct {
	// Server is the DNS server the update is sent to, as a host or host:port.
	// It goes through the same address rules as every other call this server
	// makes.
	Server string `json:"server"`
	Zone   string `json:"zone"`
	// Records are the names being moved and what they must answer with.
	Records []TrafficRecord `json:"records"`
	// TSIGRef names the credential holding the TSIG algorithm, key name and
	// secret. The secret never leaves the api package's credential reader.
	TSIGRef string `json:"tsigRef"`
	// Resolvers are where the result is checked from, at least one. They are
	// the point of this whole file: a resolver a customer's clients actually
	// use, not the server the update was sent to, which would only ever agree
	// with itself.
	Resolvers      []string `json:"resolvers"`
	TimeoutSeconds int      `json:"timeoutSeconds,omitempty"`
}

// TrafficRecord is one name being moved.
type TrafficRecord struct {
	Name string `json:"name"`
	Type string `json:"type"`
	// Value is the address the name must answer with after the switch: the
	// replacement server's. It is a customer's service address and this server
	// never dials it, so the address rules that bound what this server may
	// dial are deliberately not applied to it.
	Value string `json:"value"`
	TTL   int    `json:"ttl"`
}

// TrafficSwitchAttempt is one switch: what was sent, what came back, and what
// the world outside says now. It is recorded before anything is sent, and it
// stays open while nobody knows: that is what lets the next look settle it from
// outside rather than by sending the update again, and what refuses a second
// switch in the meantime. How far "recorded" goes is in store/traffic_switch.go
// -- it is the shared state snapshot, so a few seconds of it are memory only.
type TrafficSwitchAttempt struct {
	ID        string    `json:"id"`
	GroupID   string    `json:"groupId"`
	StartedAt time.Time `json:"startedAt"`
	// SentAt is when this switch's update left this server. It is absent where
	// nothing was sent, and a look that sends nothing carries the time of the
	// update it is looking at, because that -- and not when the look was taken
	// -- is what decides how much of the old TTL is still running.
	SentAt *time.Time `json:"sentAt,omitempty"`
	// FinishedAt is absent while the attempt is open. An attempt still open
	// after a restart is one whose answer was lost.
	FinishedAt *time.Time           `json:"finishedAt,omitempty"`
	Outcome    TrafficSwitchOutcome `json:"outcome"`
	// Summary is the outcome in the words an operator reads on the day.
	Summary string                `json:"summary"`
	Webhook *TrafficWebhookResult `json:"webhook,omitempty"`
	DNS     *TrafficDNSResult     `json:"dns,omitempty"`
	// SettledFromOutside is true where this attempt was finished by resolving
	// the names rather than by the call that started it returning. It is how
	// an operator can tell a switch that reported itself from one that was
	// lost and then checked.
	SettledFromOutside bool `json:"settledFromOutside"`
	// StartedBy is who asked for it.
	StartedBy string `json:"startedBy,omitempty"`
	// RunID is the procedure run that sent it, empty where a person sent it
	// from the group's own screen. It is what lets a traffic.switch step find
	// the switch its own run already sent and read that instead of sending a
	// second one -- after a person sends the run on past an unknown, and after
	// a server that died between sending the switch and recording what came
	// back. By then the far end may already have moved the traffic.
	RunID string `json:"runId,omitempty"`
}

// Open reports whether this attempt is still waiting for an answer.
func (a TrafficSwitchAttempt) Open() bool { return a.FinishedAt == nil }

// TrafficWebhookResult is what the far end did with the request. Accepted is
// not an outcome: see Outcome below.
type TrafficWebhookResult struct {
	Method     string `json:"method"`
	URL        string `json:"url"`
	StatusCode int    `json:"statusCode,omitempty"`
	Accepted   bool   `json:"accepted"`
	// AnswerLost is a request that left this server and was never answered: it
	// ran past its timeout, or the connection died under it. The far end holds
	// it and may have carried it out, and nothing visible from here tells that
	// apart from a request that never arrived. So it is the webhook's unknown.
	// Recording it as "nothing happened" is what makes somebody send the switch
	// again, and a bank's traffic move twice.
	AnswerLost bool `json:"answerLost"`
	// Problem is why it was not accepted, in words, with nothing read from the
	// credential directory in it.
	Problem string `json:"problem,omitempty"`
	Summary string `json:"summary"`
}

// Outcome is what a webhook proves, which is never that traffic moved. An
// endpoint that answered 200 has said it received a request; whether anything
// changed is not visible from here, so an accepted webhook is unknown and a
// refused one did not take effect.
//
// A request that was never answered is unknown too, and stays unknown however
// the DNS half is settled afterwards. Nothing this server can look at says what
// the far end did with a request it may be holding, so a switch whose names are
// proven not to have moved still does not prove that its webhook moved nothing.
func (r TrafficWebhookResult) Outcome() TrafficSwitchOutcome {
	if r.Accepted || r.AnswerLost {
		return TrafficUnknown
	}
	return TrafficDidNotTakeEffect
}

// TrafficDNSResult is the update and the looking that followed it.
type TrafficDNSResult struct {
	Server string `json:"server"`
	Zone   string `json:"zone"`
	// Accepted and Rcode are what the DNS server answered. They are context,
	// never the verdict: a server that accepts and changes nothing answers
	// exactly as one that accepts and changes everything.
	Accepted bool   `json:"accepted"`
	Rcode    string `json:"rcode,omitempty"`
	// AnswerLost is an update that left this server and was never answered. The
	// server may have applied it, so it is the DNS half's unknown and the
	// reason the attempt stays open: the only way to find out is to resolve the
	// names, and never to send the update a second time.
	AnswerLost bool                  `json:"answerLost"`
	Problem    string                `json:"problem,omitempty"`
	Records    []TrafficRecordResult `json:"records"`
}

// Outcome is the weakest of the records: a switch of four names where three
// moved is not a switch that worked.
func (r TrafficDNSResult) Outcome() TrafficSwitchOutcome {
	outcomes := make([]TrafficSwitchOutcome, 0, len(r.Records))
	for _, record := range r.Records {
		outcomes = append(outcomes, record.Outcome)
	}
	return CombineTrafficOutcomes(outcomes...)
}

// TrafficRecordResult is one name: what it answered before, what was asked for,
// and what each declared resolver answers now.
type TrafficRecordResult struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Value string `json:"value"`
	TTL   int    `json:"ttl"`
	// OldValues is what the name answered before the update, read at the same
	// time as the old TTL. An empty list where OldTTLKnown is false is a name
	// that did not resolve beforehand.
	OldValues []string `json:"oldValues"`
	// OldTTLKnown and OldTTLSeconds are the only honest answer to how long
	// clients may keep the old address: the TTL the record carried before it
	// was changed. Where the name did not resolve first, OldTTLKnown is false
	// and nothing pretends the new TTL answers the question.
	OldTTLKnown   bool `json:"oldTtlKnown"`
	OldTTLSeconds int  `json:"oldTtlSeconds,omitempty"`
	// OldTTLFromZone says the number came from the server that holds the zone,
	// which is the longest a client may hold the old address, rather than from
	// what a resolver had left in its cache, which is a lower bound.
	OldTTLFromZone bool   `json:"oldTtlFromZone"`
	OldTTLSummary  string `json:"oldTtlSummary"`
	// Observations is one per declared resolver, in the order they were
	// declared.
	Observations []TrafficObservation `json:"observations"`
	Outcome      TrafficSwitchOutcome `json:"outcome"`
	Summary      string               `json:"summary"`
}

// TrafficObservation is one resolver's answer about one name, which is the only
// evidence in this whole file that a switch took effect.
type TrafficObservation struct {
	Resolver string    `json:"resolver"`
	At       time.Time `json:"at"`
	// Values is what this resolver answered, sorted, empty where it answered
	// nothing or could not be reached.
	Values []string `json:"values"`
	// Agrees is whether those values are exactly what was asked for.
	Agrees bool `json:"agrees"`
	// Problem is why this resolver could not be believed: it timed out, it
	// refused, it answered about another name.
	Problem string `json:"problem,omitempty"`
	Summary string `json:"summary"`
}

// Outcome is what one resolver's answer proves on its own.
func (o TrafficObservation) Outcome() TrafficSwitchOutcome {
	switch {
	case o.Problem != "":
		return TrafficUnknown
	case o.Agrees:
		return TrafficTookEffect
	default:
		return TrafficDidNotTakeEffect
	}
}

// CombineTrafficOutcomes is how several verdicts make one. Every part has to
// have taken effect for the whole to have; the whole is proven not to have
// taken effect only where every part is proven so; anything mixed, and
// anything with an unknown in it, is unknown.
//
// Nothing combines to took-effect: a switch with no parts at all has moved no
// traffic and proven nothing, so it is unknown.
func CombineTrafficOutcomes(outcomes ...TrafficSwitchOutcome) TrafficSwitchOutcome {
	if len(outcomes) == 0 {
		return TrafficUnknown
	}
	took, did := 0, 0
	for _, outcome := range outcomes {
		switch outcome {
		case TrafficTookEffect:
			took++
		case TrafficDidNotTakeEffect:
			did++
		}
	}
	switch {
	case took == len(outcomes):
		return TrafficTookEffect
	case did == len(outcomes):
		return TrafficDidNotTakeEffect
	default:
		return TrafficUnknown
	}
}

// TrafficOldTTLSummary is how long clients may keep the old address, in the
// words an operator needs on the day. Where the name did not resolve before
// the update there is no number to give, and saying so is the answer.
func TrafficOldTTLSummary(known bool, seconds int, fromZone bool) string {
	if !known {
		return "how long clients may keep the old address is unknown: this name did not resolve before the update, so there was no TTL to read"
	}
	if seconds == 0 {
		return "the old record had a TTL of 0 before the update, so no resolver should be holding the old address"
	}
	if !fromZone {
		return fmt.Sprintf("clients may keep the old address for at least %s: the zone's own server did not answer, so this is the most any declared resolver still had cached before the update, which is a lower bound", TrafficDuration(seconds))
	}
	return fmt.Sprintf("clients may keep the old address for up to %s: that is the TTL this record carried before the update", TrafficDuration(seconds))
}

// TrafficDuration writes a number of seconds the way an operator reads it.
func TrafficDuration(seconds int) string {
	switch {
	case seconds >= 3600 && seconds%3600 == 0:
		return plural(seconds/3600, "hour")
	case seconds >= 60 && seconds%60 == 0:
		return plural(seconds/60, "minute")
	default:
		return plural(seconds, "second")
	}
}

// TrafficRecordSummary is one name's result in plain words. The sentence for
// an accepted update that changed nothing is written here, once, because it is
// the sentence this whole feature exists to be able to say.
func TrafficRecordSummary(result TrafficRecordResult, accepted bool) string {
	name := strings.TrimSuffix(result.Name, ".")
	switch result.Outcome {
	case TrafficTookEffect:
		return fmt.Sprintf("%s answers with %s at every resolver that was asked", name, result.Value)
	case TrafficDidNotTakeEffect:
		answered := strings.Join(result.AnsweredValues(), ", ")
		if answered == "" {
			answered = "nothing"
		}
		if accepted {
			return fmt.Sprintf("the update was accepted and %s still answers with %s, not %s", name, answered, result.Value)
		}
		return fmt.Sprintf("%s answers with %s, not %s", name, answered, result.Value)
	default:
		if accepted {
			return fmt.Sprintf("the update for %s was accepted and whether it took effect is unknown: %s", name, firstProblem(result.Observations))
		}
		return fmt.Sprintf("whether %s moved is unknown: %s", name, firstProblem(result.Observations))
	}
}

// TrafficOpenRecordSummary is one name's line while the attempt that was going
// to move it is still open. No resolver has been asked, because asking now and
// believing the answer is how a switch that worked gets written down as one
// that did not: inside the old TTL the two look the same. So it says what is
// not known, and how long to wait before the looking means anything.
func TrafficOpenRecordSummary(result TrafficRecordResult) string {
	name := strings.TrimSuffix(result.Name, ".")
	return fmt.Sprintf("whether %s moved to %s is not known: nobody answered. %s", name, result.Value, result.OldTTLSummary)
}

// AnsweredValues is every value any resolver answered with, sorted and without
// repeats, for a sentence that says what the name actually resolves to.
func (r TrafficRecordResult) AnsweredValues() []string {
	seen := map[string]bool{}
	values := []string{}
	for _, observation := range r.Observations {
		for _, value := range observation.Values {
			if !seen[value] {
				seen[value] = true
				values = append(values, value)
			}
		}
	}
	sort.Strings(values)
	return values
}

// firstProblem names one reason an answer could not be believed, in a fixed
// order so the sentence reads the same way twice running. It is the
// observation's own sentence, so what it tells the reader to do next -- look
// again once the old TTL has run out -- survives into the one line an operator
// reads at the top.
func firstProblem(observations []TrafficObservation) string {
	for _, observation := range observations {
		if observation.Problem != "" {
			return observation.Summary
		}
	}
	return "the resolvers that were asked do not agree with each other"
}

// TrafficSwitchSummary is the whole attempt in one sentence.
func TrafficSwitchSummary(attempt TrafficSwitchAttempt) string {
	parts := []string{}
	if attempt.Webhook != nil {
		parts = append(parts, attempt.Webhook.Summary)
	}
	if attempt.DNS != nil {
		if attempt.DNS.Problem != "" {
			parts = append(parts, attempt.DNS.Problem)
		}
		for _, record := range attempt.DNS.Records {
			parts = append(parts, record.Summary)
		}
	}
	if len(parts) == 0 {
		return "this group has no traffic switch to carry out, so no traffic moved"
	}
	return strings.Join(parts, "; ")
}

// AuditTrafficSwitch is the action of an event that records a group's traffic
// switch being written down or carried out. It is its own action rather than
// part of the protection group's, because what it changes is a bank's traffic
// rather than a record of intent.
const AuditTrafficSwitch = "traffic-switch"
