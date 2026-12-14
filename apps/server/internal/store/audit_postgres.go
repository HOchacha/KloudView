package store

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// PostgresAudit is the audit log kept in the audit_events table. A request
// only appends to a buffer; Flush writes the buffer in one transaction. Until
// then the events are in memory alone, and a crash loses them. The buffer
// keeps the in-memory caps, so a database that stays unreachable bounds it.
type PostgresAudit struct {
	pool      *pgxpool.Pool
	retention AuditRetention
	mu        sync.Mutex
	pending   auditLog
	// One flush at a time, so a page read that flushes and the background
	// flush never write the same events twice.
	flushMu sync.Mutex
}

func (p *Postgres) Audit(retention AuditRetention) *PostgresAudit {
	return &PostgresAudit{pool: p.pool, retention: retention, pending: auditLog{retention: retention}}
}

func (a *PostgresAudit) AddAudit(event domain.AuditEvent) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pending.add(event)
}

// Flush writes what is buffered and trims machine rows to the machine cap in
// the same transaction. Events that fail to write go back to the buffer.
func (a *PostgresAudit) Flush(ctx context.Context) error {
	a.flushMu.Lock()
	defer a.flushMu.Unlock()
	a.mu.Lock()
	people, machine := a.pending.people, a.pending.machine
	a.pending.people, a.pending.machine = nil, nil
	a.mu.Unlock()
	if len(people)+len(machine) == 0 {
		return nil
	}
	if err := a.write(ctx, people, machine); err != nil {
		a.mu.Lock()
		a.pending.people = append(people, a.pending.people...)
		a.pending.machine = append(machine, a.pending.machine...)
		a.pending.prune(time.Now())
		a.mu.Unlock()
		return err
	}
	return nil
}

func (a *PostgresAudit) write(ctx context.Context, people, machine []domain.AuditEvent) error {
	events := append(append(make([]domain.AuditEvent, 0, len(people)+len(machine)), people...), machine...)
	sort.SliceStable(events, func(i, j int) bool { return events[i].Timestamp.Before(events[j].Timestamp) })
	rows := make([][]any, len(events))
	for index, event := range events {
		metadata := make(map[string]string, len(event.Metadata))
		for name, value := range event.Metadata {
			metadata[pgText(name)] = pgText(value)
		}
		key := auditKey(event)
		rows[index] = []any{pgText(event.ID), event.Timestamp, pgText(event.Actor), !event.ByPerson(), pgText(event.Action), pgText(event.Target),
			pgText(event.Result), pgText(event.SourceIP), pgText(key.ResourceID), pgText(key.Scope), metadata}
	}
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	columns := []string{"id", "at", "actor", "machine", "action", "target", "result", "source_ip", "resource_id", "scope", "metadata"}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"audit_events"}, columns, pgx.CopyFromRows(rows)); err != nil {
		return err
	}
	if len(machine) > 0 {
		if _, err := tx.Exec(ctx, auditPrune); err != nil {
			return err
		}
		// Everything older than the newest MaxMachine machine rows. The partial
		// index on seq makes this a walk of MaxMachine index entries.
		if _, err := tx.Exec(ctx, `DELETE FROM audit_events WHERE machine AND seq <= (
    SELECT seq FROM audit_events WHERE machine ORDER BY seq DESC OFFSET $1 LIMIT 1)`, a.retention.MaxMachine); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// pgText is s as Postgres text and jsonb accept it. Both refuse a NUL byte and
// invalid UTF-8, and a request path can carry either, so one unwritable event
// would otherwise hold every event behind it in the buffer.
func pgText(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "\uFFFD")
}

// auditPrune lets the rest of its transaction delete audit rows, which the
// table's trigger otherwise refuses. It ends with the transaction.
const auditPrune = `SET LOCAL kloudview.audit_prune = 'on'`

// Prune deletes rows past the retention window.
func (a *PostgresAudit) Prune(ctx context.Context) (int64, error) {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, auditPrune); err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM audit_events WHERE at < $1`, time.Now().Add(-a.retention.MaxAge))
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), tx.Commit(ctx)
}

// AuditPage writes what is buffered first, so a reader sees their own action,
// then answers from one snapshot: the keys the reader may see are decided from
// the same rows the count and the page are read from.
func (a *PostgresAudit) AuditPage(ctx context.Context, query AuditQuery) (AuditPage, error) {
	if err := a.Flush(ctx); err != nil {
		return AuditPage{}, err
	}
	tx, err := a.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return AuditPage{}, err
	}
	defer tx.Rollback(ctx)
	conditions, args := []string{"true"}, []any{}
	arg := func(value any) string {
		args = append(args, value)
		return "$" + strconv.Itoa(len(args))
	}
	switch query.Actor {
	case "":
	case "people":
		conditions = append(conditions, "NOT machine")
	default:
		conditions = append(conditions, "actor = "+arg(query.Actor))
	}
	if query.Action != "" {
		conditions = append(conditions, "lower(action) = lower("+arg(query.Action)+")")
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT resource_id, scope FROM audit_events WHERE `+strings.Join(conditions, " AND "), args...)
	if err != nil {
		return AuditPage{}, err
	}
	defer rows.Close()
	var resources, scopes []string
	hidden := false
	for rows.Next() {
		var key AuditKey
		if err := rows.Scan(&key.ResourceID, &key.Scope); err != nil {
			return AuditPage{}, err
		}
		if query.Visible(key) {
			resources, scopes = append(resources, key.ResourceID), append(scopes, key.Scope)
		} else {
			hidden = true
		}
	}
	if err := rows.Err(); err != nil {
		return AuditPage{}, err
	}
	if len(resources) == 0 {
		return AuditPage{Items: []domain.AuditEvent{}}, nil
	}
	if hidden {
		conditions = append(conditions, "(resource_id, scope) IN (SELECT * FROM unnest("+arg(resources)+"::text[], "+arg(scopes)+"::text[]))")
	}
	where := strings.Join(conditions, " AND ")
	page := AuditPage{Items: []domain.AuditEvent{}}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE `+where, args...).Scan(&page.Total); err != nil {
		return AuditPage{}, err
	}
	page.Offset = min(query.Offset, page.Total)
	rows, err = tx.Query(ctx, `SELECT id, at, actor, action, target, result, source_ip, metadata FROM audit_events WHERE `+where+
		` ORDER BY at DESC, seq DESC LIMIT `+arg(query.Limit)+` OFFSET `+arg(page.Offset), args...)
	if err != nil {
		return AuditPage{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var event domain.AuditEvent
		if err := rows.Scan(&event.ID, &event.Timestamp, &event.Actor, &event.Action, &event.Target, &event.Result, &event.SourceIP, &event.Metadata); err != nil {
			return AuditPage{}, err
		}
		event.Timestamp = event.Timestamp.UTC()
		if len(event.Metadata) == 0 {
			event.Metadata = nil
		}
		page.Items = append(page.Items, event)
	}
	return page, rows.Err()
}
