package api

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// Carrying out a traffic switch, and the only thing that decides whether one
// worked: looking from outside.
//
// The order below is the whole design.
//
//  1. Every credential is read first. A switch that would fail on a missing
//     file fails before anything has been sent, so there is no half-switch to
//     unpick.
//  2. What each name answers with now, and the TTL it carries, are read before
//     the update. After the update that number is gone, and it is the only
//     honest answer to "how long may clients keep the old address".
//  3. The attempt is written down, open, with what step 2 read in it, before
//     anything leaves this server. A server that stops here comes back holding
//     a record saying an update may be in flight and how long clients may keep
//     the old address.
//  4. The update is sent, then the webhook.
//  5. Every name is resolved at every declared resolver, and the verdict comes
//     from that and from nothing else. Unless an answer was lost: then the
//     attempt stays open, nothing more is sent, and a person is asked to settle
//     it by looking from outside.
//
// Step 3 is what makes step 5 the only way to settle a lost answer. Sending the
// update again would be the obvious thing and is the wrong thing: the first one
// may have been applied, and a second one differs from the first only in that
// nobody knows whether the first arrived.
//
// What step 3 does not promise is disk. The attempt goes into the store, which
// is snapshotted with the rest of the operator's records every few seconds, so
// a machine that loses power in that window comes back with no record of the
// attempt at all and refuses nothing. Making the window zero would put a disk
// write in front of every switch, on the one day the disk may be the thing that
// failed, so the snapshot the rest of this product uses is kept and the window
// is written down here and in the operator guide instead. What the record does
// buy is every ordinary case: a process that was restarted, a request that was
// cut off, an answer that never came back.

// trafficInFlightError is a switch refused because an earlier one never heard
// an answer. It is its own type so the API can answer 409 and name the attempt
// the operator has to settle.
type trafficInFlightError struct{ Open domain.TrafficSwitchAttempt }

func (e *trafficInFlightError) Error() string {
	return fmt.Sprintf("switch %s was started at %s and never heard an answer; settle it by looking from outside before sending another update",
		e.Open.ID, e.Open.StartedAt.Format(time.RFC3339))
}

// deletionRefusal is the same attempt, said to somebody taking the switch away.
func (e *trafficInFlightError) deletionRefusal() string {
	return fmt.Sprintf("switch %s was started at %s and never heard an answer, and this record is the only thing saying an update may be in flight; settle it by looking from outside, then remove the switch",
		e.Open.ID, e.Open.StartedAt.Format(time.RFC3339))
}

// trafficSwitchPlan is everything a switch needs, read and checked before a
// single byte is sent.
type trafficSwitchPlan struct {
	headers map[string]string
	// trust is how the webhook's certificate will be checked, with the
	// certificate authority already read out of the credential directory.
	trust   tlsTrust
	key     tsigKey
	payload map[string]any
}

// prepareTrafficSwitch reads every credential and builds the request body. The
// error it returns is safe to answer with: it names references and fields and
// never anything a credential file holds.
func (s *Server) prepareTrafficSwitch(group domain.ProtectionGroup, record domain.TrafficSwitch, at time.Time) (trafficSwitchPlan, error) {
	plan := trafficSwitchPlan{}
	records := []domain.TrafficRecord{}
	if record.DNS != nil {
		records = record.DNS.Records
		key, err := s.trafficTSIGKey(record.DNS.TSIGRef)
		if err != nil {
			return trafficSwitchPlan{}, err
		}
		plan.key = key
	}
	if record.Webhook != nil {
		headers, err := s.trafficHeaders(*record.Webhook)
		if err != nil {
			return trafficSwitchPlan{}, err
		}
		trust, err := s.trafficTrust(*record.Webhook)
		if err != nil {
			return trafficSwitchPlan{}, err
		}
		plan.headers, plan.trust = headers, trust
	}
	plan.payload = trafficPayload(group, s.siteName(group.PrimarySiteID), s.siteName(group.RecoverySiteID), records, at)
	return plan, nil
}

// siteName is a site's own name, for the body a webhook receives. A group whose
// recovery site is not chosen has none, which the payload says in words.
func (s *Server) siteName(id string) string {
	if id == "" {
		return ""
	}
	if site, ok := s.store.Site(id); ok {
		return site.Name
	}
	return ""
}

// trafficTSIGKey reads a TSIG key out of the credential directory. The secret
// goes into the returned value and nowhere else.
func (s *Server) trafficTSIGKey(ref string) (tsigKey, error) {
	fields, err := s.credentials.fields(ref, []string{"algorithm", "keyName", "secret"}, nil)
	if err != nil {
		return tsigKey{}, err
	}
	algorithm, known := tsigAlgorithms[strings.ToLower(strings.TrimSpace(fields["algorithm"]))]
	if !known {
		return tsigKey{}, fmt.Errorf("credential %s names an algorithm this server does not sign with; it signs with %s",
			ref, strings.Join(tsigAlgorithmNames, ", "))
	}
	return tsigKey{Algorithm: algorithm, Name: canonicalDNSName(fields["keyName"]), Secret: fields["secret"]}, nil
}

// canonicalDNSName is a DNS name as TSIG compares them: lowercase and fully
// qualified. A key name written "KloudView-Update" and one written
// "kloudview-update." are the same key, and a server that thinks otherwise
// refuses every update with nothing useful to say.
func canonicalDNSName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return ""
	}
	if !strings.HasSuffix(name, ".") {
		name += "."
	}
	return name
}

// carryOutTrafficSwitch is one switch, from reading the credentials to looking
// from outside. It returns the attempt as it was recorded.
//
// runID names the procedure run that asked for it, empty where a person asked
// from the group's own screen. It goes into the attempt before the attempt is
// opened, so a run that comes back after a restart finds the switch it already
// sent rather than sending another.
func (s *Server) carryOutTrafficSwitch(ctx context.Context, group domain.ProtectionGroup, record domain.TrafficSwitch, exchange dnsExchange, subject, runID string) (domain.TrafficSwitchAttempt, error) {
	started := time.Now().UTC()
	plan, err := s.prepareTrafficSwitch(group, record, started)
	if err != nil {
		return domain.TrafficSwitchAttempt{}, err
	}

	// What each name answers with now. Read before anything is sent, because
	// after the update there is no way back to it.
	before := map[string]trafficBefore{}
	if record.DNS != nil {
		before = s.readTrafficBefore(ctx, *record.DNS, exchange)
	}

	sentAt := time.Now().UTC()
	attempt := domain.TrafficSwitchAttempt{
		ID: fmt.Sprintf("ts-%d", time.Now().UnixNano()), GroupID: group.ID,
		StartedAt: started, SentAt: &sentAt, Outcome: domain.TrafficUnknown, StartedBy: subject, RunID: runID,
		Summary: "this switch was started and has not reported; look from outside to settle it",
	}
	if record.DNS != nil {
		// What each name answered a moment ago goes into the attempt now, not
		// after the update. It is the one number that cannot be read again, and
		// without it a look taken after a restart would read a resolver serving
		// its cache as proof the switch failed.
		attempt.DNS = &domain.TrafficDNSResult{
			Server: record.DNS.Server, Zone: record.DNS.Zone,
			Records: trafficBeforeResults(*record.DNS, before),
		}
	}
	if record.Webhook != nil {
		attempt.Webhook = &domain.TrafficWebhookResult{Method: record.Webhook.Method, URL: record.Webhook.URL}
	}
	// Open before a byte leaves this server, and refused if another attempt is
	// already waiting for an answer. The check and the write are one step in the
	// store, so two requests arriving together cannot both get past it and both
	// send an update.
	opened, began := s.store.BeginTrafficSwitchAttempt(attempt)
	if !began {
		return domain.TrafficSwitchAttempt{}, &trafficInFlightError{Open: opened}
	}
	attempt = opened

	if record.DNS != nil {
		answer, err := exchange.update(ctx, record.DNS.Server, *record.DNS, plan.key)
		attempt.DNS.Accepted, attempt.DNS.Rcode = answer.Accepted, answer.Rcode
		switch {
		case trafficAnswerLost(err):
			attempt.DNS.AnswerLost = true
			attempt.DNS.Problem = fmt.Sprintf("the update to %s was sent and never answered (%s): that server may have applied it",
				record.DNS.Server, err)
		case err != nil:
			attempt.DNS.Problem = fmt.Sprintf("the update to %s could not be sent: %s", record.DNS.Server, err)
		case !answer.Accepted:
			attempt.DNS.Problem = fmt.Sprintf("%s refused the update with %s", record.DNS.Server, answer.Rcode)
		}
	}
	if record.Webhook != nil {
		body := renderTrafficBody(*record.Webhook, plan.payload)
		result := s.sendTrafficWebhook(ctx, *record.Webhook, plan.trust, body, plan.headers)
		attempt.Webhook = &result
	}

	// A request nobody can account for is where this function stops. The
	// attempt stays open, which is what refuses a second switch, and settling it
	// is a person's job: see holdTrafficAttemptOpen.
	if trafficAttemptLostAnAnswer(attempt) {
		return s.holdTrafficAttemptOpen(attempt), nil
	}

	// The verdict, and the only part of this function that decides anything.
	if record.DNS != nil {
		attempt.DNS.Records = s.observeTrafficRecords(ctx, *record.DNS, before, sentAt, attempt.DNS.Accepted, exchange)
	}
	return s.finishTrafficAttempt(attempt, false), nil
}

// trafficAttemptLostAnAnswer reports whether either half of this switch left a
// request somebody else may be holding.
func trafficAttemptLostAnAnswer(attempt domain.TrafficSwitchAttempt) bool {
	return (attempt.DNS != nil && attempt.DNS.AnswerLost) || (attempt.Webhook != nil && attempt.Webhook.AnswerLost)
}

// holdTrafficAttemptOpen writes down an attempt whose answer was lost and
// leaves it open.
//
// Open is the whole of it. An open attempt refuses the next switch, so nothing
// is sent twice on the strength of a silence, and it is the record a person
// settles by resolving the names. Resolving them here instead would read a
// resolver inside the old TTL as proof of failure and close the question on a
// guess, which is the same mistake as retrying, taken from the other end.
func (s *Server) holdTrafficAttemptOpen(attempt domain.TrafficSwitchAttempt) domain.TrafficSwitchAttempt {
	if attempt.DNS != nil {
		for i := range attempt.DNS.Records {
			attempt.DNS.Records[i].Outcome = domain.TrafficUnknown
			attempt.DNS.Records[i].Summary = domain.TrafficOpenRecordSummary(attempt.DNS.Records[i])
		}
	}
	attempt.Outcome = domain.TrafficUnknown
	attempt.Summary = domain.TrafficSwitchSummary(attempt)
	return s.store.PutTrafficSwitchAttempt(attempt)
}

// trafficBeforeResults is each name as this switch asks for it, with what it
// answered before the update and how long clients may keep that answer. It is
// the frame an attempt is opened with and the frame a look with no update in
// front of it starts from.
func trafficBeforeResults(plan domain.TrafficDNSPlan, before map[string]trafficBefore) []domain.TrafficRecordResult {
	results := make([]domain.TrafficRecordResult, 0, len(plan.Records))
	for _, wanted := range plan.Records {
		state := before[trafficRecordKey(wanted)]
		results = append(results, domain.TrafficRecordResult{
			Name: wanted.Name, Type: wanted.Type, Value: wanted.Value, TTL: wanted.TTL,
			OldValues: state.Values, OldTTLKnown: state.TTLKnown, OldTTLSeconds: state.TTL,
			OldTTLFromZone: state.FromZone,
			OldTTLSummary:  domain.TrafficOldTTLSummary(state.TTLKnown, state.TTL, state.FromZone),
			Observations:   []domain.TrafficObservation{},
		})
	}
	return results
}

// trafficBeforeFromResults reads the before-state back out of an attempt. The
// network no longer holds it; the attempt does.
func trafficBeforeFromResults(results []domain.TrafficRecordResult) map[string]trafficBefore {
	before := map[string]trafficBefore{}
	for _, result := range results {
		before[trafficRecordKey(domain.TrafficRecord{Name: result.Name, Type: result.Type})] = trafficBefore{
			Values: result.OldValues, TTLKnown: result.OldTTLKnown, TTL: result.OldTTLSeconds,
			FromZone: result.OldTTLFromZone,
		}
	}
	return before
}

// trafficBefore is what one name answered with before the update, and the TTL
// it carried.
type trafficBefore struct {
	Values []string
	// TTLKnown and TTL are the longest a client may hold the old address: see
	// readTrafficBefore.
	TTLKnown bool
	TTL      int
	// FromZone says the TTL came from the server that holds the zone rather
	// than from what a resolver had left in its cache.
	FromZone bool
}

// readTrafficBefore reads each name as it stands. The TTL is taken from the
// server that holds the zone, because a client that asked it a moment before
// the update was handed exactly that number and may hold the old address for
// all of it. Where that server will not answer a plain question, the largest
// TTL any declared resolver still has is used instead and the record says so:
// it is a lower bound, and a lower bound honestly labelled beats a number that
// looks authoritative and is not.
func (s *Server) readTrafficBefore(ctx context.Context, plan domain.TrafficDNSPlan, exchange dnsExchange) map[string]trafficBefore {
	before := map[string]trafficBefore{}
	for _, record := range plan.Records {
		state := trafficBefore{Values: []string{}}
		if answer, err := exchange.lookup(ctx, plan.Server, record.Name, record.Type); err == nil && answer.Found {
			state.Values, state.TTL, state.TTLKnown, state.FromZone = answer.Values, answer.TTL, true, true
		}
		for _, resolver := range plan.Resolvers {
			answer, err := exchange.lookup(ctx, resolver, record.Name, record.Type)
			if err != nil || !answer.Found {
				continue
			}
			state.Values = append(state.Values, answer.Values...)
			if !state.TTLKnown || (!state.FromZone && answer.TTL > state.TTL) {
				state.TTL, state.TTLKnown = answer.TTL, true
			}
		}
		state.Values = sortedUnique(state.Values)
		before[trafficRecordKey(record)] = state
	}
	return before
}

// observeTrafficRecords resolves each name at each declared resolver and reads
// the verdict off the answers. Nothing about what the DNS server said is
// consulted here except to word the sentence: accepted is passed in so that a
// name still answering with the old address can be reported as exactly that.
func (s *Server) observeTrafficRecords(ctx context.Context, plan domain.TrafficDNSPlan, before map[string]trafficBefore, sentAt time.Time, accepted bool, exchange dnsExchange) []domain.TrafficRecordResult {
	results := make([]domain.TrafficRecordResult, 0, len(plan.Records))
	for _, record := range plan.Records {
		state := before[trafficRecordKey(record)]
		result := domain.TrafficRecordResult{
			Name: record.Name, Type: record.Type, Value: record.Value, TTL: record.TTL,
			OldValues: state.Values, OldTTLKnown: state.TTLKnown, OldTTLSeconds: state.TTL,
			OldTTLFromZone: state.FromZone,
			OldTTLSummary:  domain.TrafficOldTTLSummary(state.TTLKnown, state.TTL, state.FromZone),
			Observations:   []domain.TrafficObservation{},
		}
		for _, resolver := range plan.Resolvers {
			result.Observations = append(result.Observations, s.observeAt(ctx, resolver, record, state, sentAt, exchange))
		}
		outcomes := make([]domain.TrafficSwitchOutcome, 0, len(result.Observations))
		for _, observation := range result.Observations {
			outcomes = append(outcomes, observation.Outcome())
		}
		result.Outcome = domain.CombineTrafficOutcomes(outcomes...)
		result.Summary = domain.TrafficRecordSummary(result, accepted)
		results = append(results, result)
	}
	return results
}

// observeAt is one resolver's answer about one name.
//
// A resolver that answers the old address is not always proof that nothing
// changed: it may be serving what it cached before the update, for as long as
// the old TTL had left. So while that window is open the answer is unknown and
// says how much of it is left, and once it has passed the same answer is proof
// that the update accomplished nothing. A name with no old TTL at all had
// nothing to cache, so its window is closed from the start.
func (s *Server) observeAt(ctx context.Context, resolver string, record domain.TrafficRecord, state trafficBefore, sentAt time.Time, exchange dnsExchange) domain.TrafficObservation {
	observation := domain.TrafficObservation{Resolver: resolver, At: time.Now().UTC(), Values: []string{}}
	answer, err := exchange.lookup(ctx, resolver, record.Name, record.Type)
	name := strings.TrimSuffix(record.Name, ".")
	if err != nil {
		observation.Problem = err.Error()
		observation.Summary = fmt.Sprintf("%s could not say what %s answers with: %s", resolver, name, observation.Problem)
		return observation
	}
	observation.Values = sortedUnique(answer.Values)
	observation.Agrees = len(observation.Values) == 1 && strings.EqualFold(observation.Values[0], strings.TrimSpace(record.Value))
	if observation.Agrees {
		observation.Summary = fmt.Sprintf("%s answers %s with %s", resolver, name, record.Value)
		return observation
	}
	if left := trafficCacheLeft(state, sentAt, observation.At); left > 0 {
		observation.Problem = fmt.Sprintf("still answers %s with %s, which it may be holding from before the update for another %s",
			name, answeredOrNothing(observation.Values), domain.TrafficDuration(left))
		observation.Summary = fmt.Sprintf("%s %s; look again after that", resolver, observation.Problem)
		return observation
	}
	observation.Summary = fmt.Sprintf("%s answers %s with %s, not %s", resolver, name, answeredOrNothing(observation.Values), record.Value)
	return observation
}

// trafficCacheLeft is how much of the old TTL is still running, in seconds. A
// name with no old TTL has none: there was nothing for a resolver to cache.
func trafficCacheLeft(state trafficBefore, sentAt, now time.Time) int {
	if !state.TTLKnown {
		return 0
	}
	left := state.TTL - int(now.Sub(sentAt)/time.Second)
	if left < 0 {
		return 0
	}
	return left
}

func answeredOrNothing(values []string) string {
	if len(values) == 0 {
		return "nothing"
	}
	return strings.Join(values, ", ")
}

// settleTrafficAttempt finishes an attempt by looking from outside and by
// nothing else. It sends no update: the first one may have been applied, and a
// second would differ from it only in that nobody knows whether the first
// arrived.
func (s *Server) settleTrafficAttempt(ctx context.Context, record domain.TrafficSwitch, attempt domain.TrafficSwitchAttempt, exchange dnsExchange) domain.TrafficSwitchAttempt {
	if record.DNS == nil || attempt.DNS == nil {
		// A switch that moves traffic only by webhook leaves nothing this
		// server can look at. Saying so is the answer; there is no second
		// thing to try, and in particular the webhook is not sent again.
		finished := time.Now().UTC()
		attempt.Outcome = domain.TrafficUnknown
		attempt.Summary = "nothing about this switch can be seen from outside: it moves traffic by webhook, and whether the far end moved anything is not visible from here"
		attempt.FinishedAt, attempt.SettledFromOutside = &finished, true
		return s.store.PutTrafficSwitchAttempt(attempt)
	}
	// What each name answered before the update, as the attempt recorded it, and
	// when that update left. Both are read from the attempt rather than from the
	// network, because the network no longer holds either.
	before := trafficBeforeFromResults(attempt.DNS.Records)
	sentAt := attempt.StartedAt
	if attempt.SentAt != nil {
		sentAt = *attempt.SentAt
	}
	attempt.DNS.Records = s.observeTrafficRecords(ctx, *record.DNS, before, sentAt, attempt.DNS.Accepted, exchange)
	return s.finishTrafficAttempt(attempt, true)
}

// finishTrafficAttempt reaches the attempt's one outcome and writes it down.
func (s *Server) finishTrafficAttempt(attempt domain.TrafficSwitchAttempt, fromOutside bool) domain.TrafficSwitchAttempt {
	outcomes := []domain.TrafficSwitchOutcome{}
	if attempt.Webhook != nil {
		outcomes = append(outcomes, attempt.Webhook.Outcome())
	}
	if attempt.DNS != nil {
		outcomes = append(outcomes, attempt.DNS.Outcome())
	}
	attempt.Outcome = domain.CombineTrafficOutcomes(outcomes...)
	attempt.Summary = domain.TrafficSwitchSummary(attempt)
	finished := time.Now().UTC()
	attempt.FinishedAt = &finished
	attempt.SettledFromOutside = fromOutside
	return s.store.PutTrafficSwitchAttempt(attempt)
}

// trafficRecordKey names one record of one type, so the before-state and the
// observation of the same name are found the same way.
func trafficRecordKey(record domain.TrafficRecord) string {
	return canonicalDNSName(record.Name) + "|" + record.Type
}

func sortedUnique(values []string) []string {
	seen := map[string]bool{}
	unique := []string{}
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			unique = append(unique, value)
		}
	}
	sort.Strings(unique)
	return unique
}
