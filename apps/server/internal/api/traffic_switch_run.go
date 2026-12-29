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
//  3. The attempt is written down, open, before anything leaves this server. A
//     server that stops here leaves a record saying an update may be in flight.
//  4. The update is sent, then the webhook.
//  5. Every name is resolved at every declared resolver, and the verdict comes
//     from that and from nothing else.
//
// Step 3 is what makes step 5 the only way to settle a lost answer. Sending the
// update again would be the obvious thing and is the wrong thing: the first one
// may have been applied, and a second one differs from the first only in that
// nobody knows whether the first arrived.

// trafficInFlightError is a switch refused because an earlier one never heard
// an answer. It is its own type so the API can answer 409 and name the attempt
// the operator has to settle.
type trafficInFlightError struct{ Open domain.TrafficSwitchAttempt }

func (e *trafficInFlightError) Error() string {
	return fmt.Sprintf("switch %s was started at %s and never heard an answer; settle it by looking from outside before sending another update",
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
func (s *Server) carryOutTrafficSwitch(ctx context.Context, group domain.ProtectionGroup, record domain.TrafficSwitch, exchange dnsExchange, subject string) (domain.TrafficSwitchAttempt, error) {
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

	attempt := domain.TrafficSwitchAttempt{
		ID: fmt.Sprintf("ts-%d", time.Now().UnixNano()), GroupID: group.ID,
		StartedAt: started, Outcome: domain.TrafficUnknown, StartedBy: subject,
		Summary: "this switch was started and has not reported; look from outside to settle it",
	}
	if record.DNS != nil {
		attempt.DNS = &domain.TrafficDNSResult{Server: record.DNS.Server, Zone: record.DNS.Zone, Records: []domain.TrafficRecordResult{}}
	}
	if record.Webhook != nil {
		attempt.Webhook = &domain.TrafficWebhookResult{Method: record.Webhook.Method, URL: record.Webhook.URL}
	}
	// Open, and on disk, before a byte leaves this server, and refused if
	// another attempt is already waiting for an answer. The check and the
	// write are one step in the store, so two requests arriving together
	// cannot both get past it and both send an update.
	opened, began := s.store.BeginTrafficSwitchAttempt(attempt)
	if !began {
		return domain.TrafficSwitchAttempt{}, &trafficInFlightError{Open: opened}
	}
	attempt = opened

	sentAt := time.Now().UTC()
	if record.DNS != nil {
		answer, err := exchange.update(ctx, record.DNS.Server, *record.DNS, plan.key)
		attempt.DNS.Accepted, attempt.DNS.Rcode = answer.Accepted, answer.Rcode
		switch {
		case err != nil:
			attempt.DNS.Problem = fmt.Sprintf("the update to %s was not answered: %s", record.DNS.Server, err)
		case !answer.Accepted:
			attempt.DNS.Problem = fmt.Sprintf("%s refused the update with %s", record.DNS.Server, answer.Rcode)
		}
	}
	if record.Webhook != nil {
		body := renderTrafficBody(*record.Webhook, plan.payload)
		result := s.sendTrafficWebhook(ctx, *record.Webhook, plan.trust, body, plan.headers)
		attempt.Webhook = &result
	}

	// The verdict, and the only part of this function that decides anything.
	if record.DNS != nil {
		attempt.DNS.Records = s.observeTrafficRecords(ctx, *record.DNS, before, sentAt, attempt.DNS.Accepted, exchange)
	}
	return s.finishTrafficAttempt(attempt, false), nil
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
	// What each name answered before this attempt, as the attempt recorded it.
	// It is read from the attempt rather than from the network, because the
	// network no longer holds it.
	before := map[string]trafficBefore{}
	for _, result := range attempt.DNS.Records {
		before[trafficRecordKey(domain.TrafficRecord{Name: result.Name, Type: result.Type})] = trafficBefore{
			Values: result.OldValues, TTLKnown: result.OldTTLKnown, TTL: result.OldTTLSeconds,
			FromZone: result.OldTTLFromZone,
		}
	}
	attempt.DNS.Records = s.observeTrafficRecords(ctx, *record.DNS, before, attempt.StartedAt, attempt.DNS.Accepted, exchange)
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
