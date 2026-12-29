package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"sort"
	"strings"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// The webhook half of a traffic switch: one request, settled and reviewed when
// the switch was saved, sent as written.
//
// It is not the alert notification sender and does not share its client. A
// notification channel is a URL an operator may point anywhere, with no address
// rules on it at all, which is a gap this code must not copy: a traffic switch
// is sent on a disaster day, by this server, with a credential that can
// redirect a bank's traffic, so it goes through the outbound guard like every
// other call this file's neighbours make.
//
// What the webhook proves is nothing. A 200 means the far end received a
// request. Whether traffic moved is read from outside, which is why
// TrafficWebhookResult.Outcome is never took-effect.

// webhookTimeout is how long a webhook is given when the switch names none.
const webhookTimeout = 10 * time.Second

// trafficBodyLimit is the longest body template a switch may carry. It is the
// notification body template's limit, for the same reason: a template is a
// shape, not a document.
const trafficBodyLimit = bodyTemplateLimit

// sendTrafficWebhook sends the one request this switch is, and reports what the
// far end did with it. Nothing read from the credential directory appears in
// the result, including in Problem.
func (s *Server) sendTrafficWebhook(ctx context.Context, hook domain.TrafficWebhook, trust tlsTrust, body []byte, headers map[string]string) domain.TrafficWebhookResult {
	result := domain.TrafficWebhookResult{Method: hook.Method, URL: hook.URL}
	timeout := time.Duration(hook.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = webhookTimeout
	}
	client, err := s.outbound.httpClient(trust, timeout)
	if err != nil {
		result.Problem = err.Error()
		result.Summary = "the webhook was not sent: " + result.Problem
		return result
	}
	// Whether the request reached the wire, from the transport itself rather
	// than guessed from the words of an error. It is the only thing that tells
	// a far end holding a request it may have acted on from one that was never
	// spoken to, and the difference is what somebody does next.
	wrote := false
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteRequest: func(httptrace.WroteRequestInfo) { wrote = true },
	})
	request, err := http.NewRequestWithContext(ctx, hook.Method, hook.URL, bytes.NewReader(body))
	if err != nil {
		result.Problem = "this switch's webhook URL cannot be requested"
		result.Summary = "the webhook was not sent: " + result.Problem
		return result
	}
	request.Header.Set("Content-Type", "application/json")
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := client.Do(request)
	if err != nil {
		// The URL is in the error the transport builds, and a credential is
		// not: it travels in a header, which http never prints. The URL is
		// already in the record, so the error is kept as it stands apart from
		// the request's own prefix, which repeats it.
		result.Problem = trafficRequestProblem(err, hook.URL)
		// A request that was answered, however it was answered, is one whose
		// outcome is known: a refused redirect is the far end saying no. A
		// request that went out and was never answered is not. The far end may
		// have received it and moved the traffic, and saying "it was not
		// accepted" about that is what invites a second send. A request that
		// never left -- no connection, a certificate this server would not
		// accept -- did nothing at all, and says so.
		if wrote && !errors.Is(err, errRefusedRedirect) {
			result.AnswerLost = true
			result.Summary = fmt.Sprintf("the webhook at %s was sent and never answered (%s): the far end may have received it and acted on it, so whether traffic moved is unknown. Do not send this switch again; have somebody read the far end's own record",
				hook.URL, result.Problem)
			return result
		}
		result.Summary = fmt.Sprintf("the webhook at %s was not accepted: %s", hook.URL, result.Problem)
		return result
	}
	defer func() { _ = response.Body.Close() }()
	result.StatusCode = response.StatusCode
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		result.Accepted = true
		result.Summary = fmt.Sprintf("the webhook at %s answered %d, which says it received the request and says nothing about whether traffic moved",
			hook.URL, response.StatusCode)
		return result
	}
	if detail := responseDetail(response.Body); detail != "" {
		result.Problem = fmt.Sprintf("it answered %d: %s", response.StatusCode, detail)
	} else {
		result.Problem = fmt.Sprintf("it answered %d with an empty body", response.StatusCode)
	}
	result.Summary = fmt.Sprintf("the webhook at %s refused the request: %s", hook.URL, result.Problem)
	return result
}

// trafficRequestProblem is a transport error in words, with the repeated
// method and URL the standard library prefixes it with taken off.
func trafficRequestProblem(err error, url string) string {
	text := err.Error()
	for _, prefix := range []string{"Post ", "Put ", "Get "} {
		if trimmed, found := strings.CutPrefix(text, prefix+`"`+url+`": `); found {
			return trimmed
		}
	}
	return text
}

// trafficTrust is how this webhook's certificate is checked, with the
// certificate authority read out of the credential directory. It is called
// while the switch is being prepared, before anything is sent, so a missing
// authority refuses the whole switch rather than the DNS half going out and
// the webhook half failing after it.
//
// A plain http URL is not checked at all because there is nothing to check; it
// is allowed because a load balancer's API on a management network often speaks
// it, and refusing it would push an operator into not recording the switch at
// all. It is allowed only while the switch carries no credential: see
// trafficCredentialOverPlainHTTP.
func (s *Server) trafficTrust(hook domain.TrafficWebhook) (tlsTrust, error) {
	if strings.HasPrefix(hook.URL, "http://") {
		return tlsTrust{Mode: trustSystem}, nil
	}
	trust := tlsTrust{Mode: hook.TrustMode, Pin: hook.Pin, ServerName: hook.ServerName}
	if hook.TrustMode == trustCA {
		pem, err := s.credentials.pem(hook.CARef)
		if err != nil {
			return tlsTrust{}, err
		}
		trust.CAPEM = pem
	}
	return trust, nil
}

// trafficHeaders reads each header's value out of the credential directory. The
// values live in the returned map for the length of one request and are never
// written anywhere else; the refusal names the reference and the field and
// never anything the file holds.
func (s *Server) trafficHeaders(hook domain.TrafficWebhook) (map[string]string, error) {
	// Before a file is opened, never mind sent: see
	// trafficCredentialOverPlainHTTP.
	if err := trafficCredentialOverPlainHTTP(hook); err != nil {
		return nil, err
	}
	wanted := map[string][]string{}
	for _, header := range hook.Headers {
		wanted[header.CredentialRef] = append(wanted[header.CredentialRef], header.Field)
	}
	fields := map[string]map[string]string{}
	for ref, names := range wanted {
		sort.Strings(names)
		read, err := s.credentials.fields(ref, names, nil)
		if err != nil {
			return nil, err
		}
		fields[ref] = read
	}
	headers := make(map[string]string, len(hook.Headers))
	for _, header := range hook.Headers {
		headers[header.Name] = fields[header.CredentialRef][header.Field]
	}
	return headers, nil
}

// ---- the body ----

// trafficPayload is what a body template may say, and what {{json}} renders.
// It is about the group and the switch: which services fail over together,
// between which sites, and which names are being moved. Nothing about an
// alert, because a switch is not sent because of one.
func trafficPayload(group domain.ProtectionGroup, primarySite, recoverySite string, records []domain.TrafficRecord, switchedAt time.Time) map[string]any {
	moved := make([]map[string]any, 0, len(records))
	names := make([]string, 0, len(records))
	for _, record := range records {
		moved = append(moved, map[string]any{
			"name": strings.TrimSuffix(record.Name, "."), "type": record.Type,
			"value": record.Value, "ttl": record.TTL,
		})
		names = append(names, strings.TrimSuffix(record.Name, "."))
	}
	title := fmt.Sprintf("traffic switch for %s", group.Name)
	text := fmt.Sprintf("%s moves from %s to %s", group.Name, siteOrUnnamed(primarySite), siteOrUnnamed(recoverySite))
	if len(names) > 0 {
		text += ", taking " + strings.Join(names, ", ") + " with it"
	}
	return map[string]any{
		"group": map[string]any{
			"id": group.ID, "name": group.Name, "tier": group.Tier,
			"coreBusinessFunction": group.CoreBusinessFunction,
		},
		"primarySite": primarySite, "recoverySite": recoverySite,
		"records": moved, "switchedAt": switchedAt,
		"title": title, "text": text, "message": title + ": " + text,
	}
}

func siteOrUnnamed(name string) string {
	if strings.TrimSpace(name) == "" {
		return "a site this group does not name"
	}
	return name
}

// renderTrafficBody is the request body this switch sends. A switch with no
// template sends the payload whole, which is a shape a receiver can read
// without this product having guessed at theirs.
func renderTrafficBody(hook domain.TrafficWebhook, payload map[string]any) []byte {
	template := strings.TrimSpace(hook.BodyTemplate)
	if template == "" {
		template = "{{" + rawPrefix + "}}"
	}
	scalars, raws := templateValues(payload)
	return []byte(renderBody(template, scalars, raws))
}

// sampleTrafficPayload is what a template is checked against when a switch is
// saved, so the names a template may use do not depend on which group it is on.
func sampleTrafficPayload(records []domain.TrafficRecord) map[string]any {
	group := domain.ProtectionGroup{ID: "pg-sample", Name: "Core banking", Tier: "core", CoreBusinessFunction: true}
	return trafficPayload(group, "Seoul IDC", "Busan DR", records, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
}

// sampleTrafficRecord is one name being moved, for the sample above. It uses a
// documentation address, as every address in this repository's code and
// comments does.
func sampleTrafficRecord() domain.TrafficRecord {
	return domain.TrafficRecord{Name: "core.example.com.", Type: domain.TrafficRecordA, Value: "192.0.2.10", TTL: 60}
}

// trafficVariableNames is every name a body template may use, for the refusal a
// typo produces and for the help beside the field.
func trafficVariableNames() []string {
	scalars, raws := templateValues(sampleTrafficPayload([]domain.TrafficRecord{sampleTrafficRecord()}))
	names := map[string]bool{rawPrefix: true}
	for name := range scalars {
		names[name] = true
	}
	for name := range raws {
		if name != "" {
			names[rawPrefix+"."+name] = true
		}
	}
	list := make([]string, 0, len(names))
	for name := range names {
		list = append(list, name)
	}
	sort.Strings(list)
	return list
}

// validateTrafficBodyTemplate refuses a template that names something that does
// not exist or that does not render valid JSON. It is the notification
// template's check against the switch's own variables, and it is run when the
// switch is saved: a template that only fails when it is sent is a template
// that fails on a disaster day.
//
// It is checked twice: once for a switch that moves names, and once for one
// that moves none, because a template that writes {{json.records}} into a
// position where an empty list is not valid would otherwise pass review and
// fail on a webhook-only group.
func validateTrafficBodyTemplate(template string) error {
	template = strings.TrimSpace(template)
	if template == "" {
		return nil
	}
	if len(template) > trafficBodyLimit {
		return fmt.Errorf("a body template is %d characters or fewer", trafficBodyLimit)
	}
	known := map[string]bool{}
	for _, name := range trafficVariableNames() {
		known[name] = true
	}
	for _, match := range templateVariable.FindAllStringSubmatch(template, -1) {
		if name := strings.TrimSpace(match[1]); !known[name] {
			return fmt.Errorf("unknown variable %q; a traffic switch's template may use: %s", name, strings.Join(trafficVariableNames(), ", "))
		}
	}
	for _, records := range [][]domain.TrafficRecord{{sampleTrafficRecord()}, {}} {
		scalars, raws := templateValues(sampleTrafficPayload(records))
		if body := renderBody(template, scalars, raws); !json.Valid([]byte(body)) {
			return fmt.Errorf("this template does not render valid JSON for a switch of %d records: %s", len(records), strings.TrimSpace(body))
		}
	}
	return nil
}
