package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// readinessSchema keeps each protection group's verdict in two tables, exactly
// as protection_reports and protection_changes keep a node's evidence, and for
// the same reason: one row per group answers "can this be recovered now", one
// row per change answers "since when". A row per evaluation would be a sample
// log on a one-minute tick, and every group's answer to "how long has it been
// like this" would be "a few seconds".
//
// The verdict rides as a column as well as inside the document, because the
// alert layer and the sheet tallies read the verdict of every group at once and
// never need the findings.
var readinessSchema = `
CREATE TABLE IF NOT EXISTS dr_readiness (
    group_id text PRIMARY KEY,
    evaluated_at timestamptz NOT NULL,
    verdict text NOT NULL,
    signature text NOT NULL,
    -- The at of this group's newest change row, so the question an operator
    -- asks first is answered by the same row as the verdict itself.
    since timestamptz NOT NULL,
    readiness jsonb NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS dr_readiness_changes (
    group_id text NOT NULL,
    at timestamptz NOT NULL,
    verdict text NOT NULL,
    signature text NOT NULL,
    readiness jsonb NOT NULL,
    -- One group's changes, newest first, is the only way this is ever read.
    PRIMARY KEY (group_id, at)
);
`

// readinessTimeout cuts off any one readiness statement, as a protection
// statement is cut off, so a slow read cannot hold a pool connection the state
// save needs.
const readinessTimeout = 10 * time.Second

// ReadinessSave is what one evaluation did to a group's stored verdict: the
// verdict as it now stands, the verdict before it, and whether the group's
// state moved at all.
//
// Before is empty for a group that had never been judged. It is read under the
// same row lock as the write, because it is the dedupe state the alerts are
// decided from: a notification goes out when the stored verdict changes, so
// that state has to survive a restart and nothing may repeat while nothing
// changes.
type ReadinessSave struct {
	Readiness domain.GroupReadiness
	Before    domain.ReadinessVerdict
	Changed   bool
}

// PostgresReadiness reads and writes the readiness verdicts of a database.
type PostgresReadiness struct {
	pool *pgxpool.Pool
}

// Readiness is the readiness store of this database, and is what a production
// server is wired to: a verdict that does not outlive a restart cannot answer
// how long a group has been unrecoverable, and the alerts would fire again on
// every start.
func (p *Postgres) Readiness() *PostgresReadiness {
	return &PostgresReadiness{pool: p.pool}
}

// ReadinessSignature is the part of a group's readiness that a person would
// call a change: the group's verdict, each event's verdict, each item's
// verdict, and the code and subject of every finding, sorted.
//
// It leaves out every timestamp, every figure and all the evidence, so a group
// that has been needs-work for a week reads since a week ago rather than since
// the last round. A byte count and a reading time move on every round and are
// not news; a new finding, a finding gone, or any verdict moving is.
//
// The item verdicts are in it although the group and event verdicts are read
// from them: an item whose question could not be asked carries no finding, so
// it moves from ready to unknown with nothing else in the signature changing,
// and that is a change a reader sees on the page.
func ReadinessSignature(group domain.GroupReadiness) string {
	lines := []string{"verdict\x1f" + string(group.Verdict)}
	for _, event := range group.Events {
		lines = append(lines, "event\x1f"+string(event.Event)+"\x1f"+string(event.Verdict))
		for _, item := range event.Items {
			lines = append(lines, "item\x1f"+string(event.Event)+"\x1f"+string(item.Item)+"\x1f"+string(item.Verdict))
			for _, finding := range item.Findings {
				lines = append(lines, "finding\x1f"+string(event.Event)+"\x1f"+finding.Code+"\x1f"+finding.Subject)
			}
		}
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:16])
}

// readinessAdvance decides what one evaluation does to a group's stored
// verdict: whether it is news at all, what since is afterwards, and when each
// finding was first true. Both stores run on it, so a server answers the same
// with a database and without one.
func readinessAdvance(stored domain.GroupReadiness, found bool, incoming domain.GroupReadiness) (next domain.GroupReadiness, changed, delayed bool) {
	incoming.Signature = ReadinessSignature(incoming)
	// An evaluation older than the stored one would roll the verdict backwards
	// and read as the group having changed twice.
	if found && incoming.EvaluatedAt.Before(stored.EvaluatedAt) {
		return stored, false, true
	}
	// A finding that was already there keeps the time it was first true,
	// whether or not the group as a whole moved: one more finding does not
	// restart the clock on the ones beside it.
	carryFindingSince(stored, found, &incoming)
	if found && stored.Signature == incoming.Signature {
		incoming.Since = stored.Since
		return incoming, false, false
	}
	// The first verdict of a group is a change too: the state it is in began,
	// as far as anyone here knows, when it was first judged.
	incoming.Since = incoming.EvaluatedAt
	return incoming, true, false
}

// carryFindingSince dates each finding: the time it was first true where the
// stored readiness already carried it, and the moment of this evaluation where
// it is new.
func carryFindingSince(stored domain.GroupReadiness, found bool, incoming *domain.GroupReadiness) {
	first := map[string]*time.Time{}
	if found {
		for _, event := range stored.Events {
			for _, item := range event.Items {
				for _, finding := range item.Findings {
					if finding.Since != nil {
						first[readinessFindingKey(event.Event, finding)] = finding.Since
					}
				}
			}
		}
	}
	at := incoming.EvaluatedAt
	for eventIndex := range incoming.Events {
		event := &incoming.Events[eventIndex]
		for itemIndex := range event.Items {
			item := &event.Items[itemIndex]
			for findingIndex := range item.Findings {
				finding := &item.Findings[findingIndex]
				if since, ok := first[readinessFindingKey(event.Event, *finding)]; ok {
					finding.Since = since
					continue
				}
				since := at
				finding.Since = &since
			}
		}
	}
}

// readinessFindingKey names one finding across evaluations: the same rule about
// the same thing under the same event is the same finding, whatever its figures
// now say.
func readinessFindingKey(event domain.RecoveryEvent, finding domain.ReadinessFinding) string {
	return string(event) + "\x1f" + finding.Code + "\x1f" + finding.Subject
}

const readinessColumns = `group_id, evaluated_at, verdict, signature, since, readiness`

const readinessUpsert = `
INSERT INTO dr_readiness (group_id, evaluated_at, verdict, signature, since, readiness, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, now())
ON CONFLICT (group_id) DO UPDATE SET
    evaluated_at = excluded.evaluated_at, verdict = excluded.verdict, signature = excluded.signature,
    since = excluded.since, readiness = excluded.readiness, updated_at = now()`

// readinessChangeInsert writes the change the verdict moved to. An evaluation
// repeated after its commit reply was lost carries the same moment and writes
// the same row.
const readinessChangeInsert = `
INSERT INTO dr_readiness_changes (group_id, at, verdict, signature, readiness) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (group_id, at) DO UPDATE SET verdict = excluded.verdict, signature = excluded.signature, readiness = excluded.readiness`

// readinessChangePrune drops a group's oldest changes once it holds more than
// the cap, keeping the newest: the oldest change of a group that has flapped a
// hundred times says nothing anybody will ask about.
const readinessChangePrune = `
DELETE FROM dr_readiness_changes WHERE group_id = $1 AND at < (
    SELECT min(at) FROM (
        SELECT at FROM dr_readiness_changes WHERE group_id = $1 ORDER BY at DESC LIMIT $2
    ) AS newest
)`

// SaveGroupReadiness stores one group's verdict and returns what it did: the
// verdict as it now stands, the verdict before it, and whether the group's
// state moved. An evaluation older than the stored one is kept out and the
// stored verdict is returned unchanged.
func (p *PostgresReadiness) SaveGroupReadiness(ctx context.Context, incoming domain.GroupReadiness) (ReadinessSave, error) {
	ctx, cancel := context.WithTimeout(ctx, readinessTimeout)
	defer cancel()
	var save ReadinessSave
	err := p.run(ctx, false, func(tx pgx.Tx) error {
		// The row is locked for the whole decision: two evaluations of one
		// group landing together would otherwise each read the state before the
		// other and write two change rows for one move.
		stored, found, err := readinessRow(ctx, tx, `SELECT `+readinessColumns+` FROM dr_readiness WHERE group_id = $1 FOR UPDATE`, incoming.GroupID)
		if err != nil {
			return err
		}
		next, changed, delayed := readinessAdvance(stored, found, incoming)
		save = ReadinessSave{Readiness: next, Before: stored.Verdict, Changed: changed}
		if delayed {
			save.Changed = false
			return nil
		}
		document, err := json.Marshal(next)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, readinessUpsert, next.GroupID, next.EvaluatedAt, next.Verdict, next.Signature, next.Since, document); err != nil {
			return fmt.Errorf("dr readiness: %w", err)
		}
		if !changed {
			return nil
		}
		if _, err := tx.Exec(ctx, readinessChangeInsert, next.GroupID, next.Since, next.Verdict, next.Signature, document); err != nil {
			return fmt.Errorf("dr readiness change: %w", err)
		}
		if _, err := tx.Exec(ctx, readinessChangePrune, next.GroupID, domain.MaxReadinessHistory); err != nil {
			return fmt.Errorf("dr readiness history: %w", err)
		}
		return nil
	})
	return save, err
}

// GroupReadinessRows is the stored verdict of each group named. A group nothing
// has judged is absent rather than empty: the caller knows which groups it
// asked about, and a zero verdict would read as a group with nothing wrong.
func (p *PostgresReadiness) GroupReadinessRows(ctx context.Context, groupIDs []string) ([]domain.GroupReadiness, error) {
	rows := []domain.GroupReadiness{}
	if len(groupIDs) == 0 {
		return rows, nil
	}
	ctx, cancel := context.WithTimeout(ctx, readinessTimeout)
	defer cancel()
	err := p.run(ctx, true, func(tx pgx.Tx) error {
		found, err := tx.Query(ctx, `SELECT `+readinessColumns+` FROM dr_readiness WHERE group_id = ANY($1)`, groupIDs)
		if err != nil {
			return err
		}
		defer found.Close()
		for found.Next() {
			group, err := scanReadinessRow(found)
			if err != nil {
				return err
			}
			rows = append(rows, group)
		}
		return found.Err()
	})
	return rows, err
}

// ReadinessEventVerdict is one event's verdict without what decided it.
type ReadinessEventVerdict struct {
	Event   domain.RecoveryEvent    `json:"event"`
	Verdict domain.ReadinessVerdict `json:"verdict"`
}

// ReadinessChange is one moment a group's readiness became what it says.
type ReadinessChange struct {
	At      time.Time
	Verdict domain.ReadinessVerdict
	Events  []ReadinessEventVerdict
}

// ReadinessHistory is one group's kept changes over a stretch of time.
type ReadinessHistory struct {
	// Before is the change in force when the stretch began, nil where none is
	// kept from before it.
	Before  *ReadinessChange
	Changes []ReadinessChange
	// KeptSince is the oldest change still held, and Full whether the group
	// holds as many as are ever kept, so that older ones may have been dropped.
	KeptSince *time.Time
	Full      bool
}

const readinessHistorySQL = `
SELECT at, verdict, (SELECT jsonb_agg(jsonb_build_object('event', e->'event', 'verdict', e->'verdict') ORDER BY n)
                     FROM jsonb_array_elements(readiness->'events') WITH ORDINALITY AS listed(e, n))
FROM dr_readiness_changes
WHERE group_id = $1 AND at < $3 AND at >= coalesce(
    (SELECT max(at) FROM dr_readiness_changes WHERE group_id = $1 AND at < $2), $2)
ORDER BY at`

// GroupReadinessHistory is the changes of one group's readiness from one moment
// up to another, oldest first, with the one in force when it began.
func (p *PostgresReadiness) GroupReadinessHistory(ctx context.Context, groupID string, from, to time.Time) (ReadinessHistory, error) {
	ctx, cancel := context.WithTimeout(ctx, readinessTimeout)
	defer cancel()
	history := ReadinessHistory{Changes: []ReadinessChange{}}
	err := p.run(ctx, true, func(tx pgx.Tx) error {
		var kept int
		if err := tx.QueryRow(ctx, `SELECT count(*), min(at) FROM dr_readiness_changes WHERE group_id = $1`, groupID).
			Scan(&kept, &history.KeptSince); err != nil {
			return err
		}
		history.Full = kept >= domain.MaxReadinessHistory
		rows, err := tx.Query(ctx, readinessHistorySQL, groupID, from, to)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var change ReadinessChange
			var events []byte
			if err := rows.Scan(&change.At, &change.Verdict, &events); err != nil {
				return err
			}
			if len(events) > 0 {
				if err := json.Unmarshal(events, &change.Events); err != nil {
					return err
				}
			}
			if change.At.Before(from) {
				history.Before = &change
				continue
			}
			history.Changes = append(history.Changes, change)
		}
		return rows.Err()
	})
	return history, err
}

// DeleteGroupReadiness drops a group's verdict and its history. A verdict for a
// group nobody can name is a row nothing will read and a name nobody deleted.
func (p *PostgresReadiness) DeleteGroupReadiness(ctx context.Context, groupID string) error {
	ctx, cancel := context.WithTimeout(ctx, readinessTimeout)
	defer cancel()
	return p.run(ctx, false, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM dr_readiness WHERE group_id = $1`, groupID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM dr_readiness_changes WHERE group_id = $1`, groupID)
		return err
	})
}

// run holds one readiness statement set to a transaction whose statements are
// cut off after readinessTimeout, as a protection statement is.
func (p *PostgresReadiness) run(ctx context.Context, readOnly bool, work func(pgx.Tx) error) error {
	options := pgx.TxOptions{}
	if readOnly {
		options.AccessMode = pgx.ReadOnly
	}
	tx, err := p.pool.BeginTx(ctx, options)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL statement_timeout = %d", readinessTimeout.Milliseconds())); err != nil {
		return err
	}
	if err := work(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func readinessRow(ctx context.Context, tx pgx.Tx, statement, groupID string) (domain.GroupReadiness, bool, error) {
	group, err := scanReadinessRow(tx.QueryRow(ctx, statement, groupID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.GroupReadiness{}, false, nil
	}
	return group, err == nil, err
}

// scanReadinessRow reads one stored verdict. The columns win over the
// document's copy of the same fields, so a row written by an older build still
// reads as the row says it is.
func scanReadinessRow(row scanner) (domain.GroupReadiness, error) {
	var group domain.GroupReadiness
	var document []byte
	var groupID, verdict, signature string
	var evaluatedAt, since time.Time
	if err := row.Scan(&groupID, &evaluatedAt, &verdict, &signature, &since, &document); err != nil {
		return group, err
	}
	if err := json.Unmarshal(document, &group); err != nil {
		return group, err
	}
	group.GroupID, group.EvaluatedAt = groupID, evaluatedAt
	group.Verdict, group.Signature, group.Since = domain.ReadinessVerdict(verdict), signature, since
	return group, nil
}

// MemoryReadiness keeps each group's verdict in memory, so a server with no
// database answers the readiness routes rather than 503ing: the verdict is read
// from evidence the agents resend every round, and it is judged again a minute
// from now whatever happens to this copy.
//
// It keeps no change history, exactly as MemoryProtection keeps none and for
// the same reason: "since when" is answered by the since of the stored verdict,
// and the rows themselves are read from the database by whatever shows a
// group's history, so a history here would be a list nothing could ask for.
// What such a server does lose is the dedupe state across a restart, so the
// first evaluation after it reports every group's verdict as news once.
type MemoryReadiness struct {
	mu     sync.Mutex
	latest map[string]domain.GroupReadiness
}

func NewMemoryReadiness() *MemoryReadiness {
	return &MemoryReadiness{latest: map[string]domain.GroupReadiness{}}
}

func (m *MemoryReadiness) SaveGroupReadiness(_ context.Context, incoming domain.GroupReadiness) (ReadinessSave, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored, found := m.latest[incoming.GroupID]
	next, changed, delayed := readinessAdvance(stored, found, incoming)
	if !delayed {
		m.latest[incoming.GroupID] = next
	}
	return ReadinessSave{Readiness: next, Before: stored.Verdict, Changed: changed && !delayed}, nil
}

func (m *MemoryReadiness) GroupReadinessRows(_ context.Context, groupIDs []string) ([]domain.GroupReadiness, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows := []domain.GroupReadiness{}
	for _, groupID := range groupIDs {
		if stored, ok := m.latest[groupID]; ok {
			rows = append(rows, stored)
		}
	}
	return rows, nil
}

// GroupReadinessHistory holds nothing: see the note on MemoryReadiness. Full is
// set, so a caller says that changes are missing rather than that there were
// none.
func (m *MemoryReadiness) GroupReadinessHistory(_ context.Context, _ string, _, _ time.Time) (ReadinessHistory, error) {
	return ReadinessHistory{Changes: []ReadinessChange{}, Full: true}, nil
}

func (m *MemoryReadiness) DeleteGroupReadiness(_ context.Context, groupID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.latest, groupID)
	return nil
}
