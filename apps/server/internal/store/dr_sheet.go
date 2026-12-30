package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// drSheetSchema keeps one row per snapshot day, for good: the site signs the
// day off as the record of what could and could not be recovered that day. The
// date is the key, so taking a day again replaces it rather than adding a
// second snapshot of it.
//
// A DR sheet is a snapshot and not a period, so it carries no from and to: the
// date is the plain calendar date in the site's zone and generatedAt is the
// moment it was taken. The zone and the confirmation are columns because the
// list screen reads them for every day at once; the snapshots themselves stay
// in the document, read whole or not at all.
var drSheetSchema = `
CREATE TABLE IF NOT EXISTS dr_sheets (
    sheet_date date PRIMARY KEY,
    timezone text NOT NULL,
    generated_at timestamptz NOT NULL,
    status text NOT NULL,
    failure_reason text NOT NULL DEFAULT '',
    confirmed_at timestamptz,
    confirmed_by text NOT NULL DEFAULT '',
    confirm_note text NOT NULL DEFAULT '',
    payload jsonb NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
`

// Whether the evaluation job has reached a group, in one word. A group it has
// not reached is not a group with nothing wrong, so it is never shown as ready
// and says which of the two it is.
const (
	ReadinessEvaluated          = "evaluated"
	ReadinessAwaitingEvaluation = "awaiting-evaluation"
)

// ErrReadinessSheetConfirmed is a write refused because the day is signed off.
var ErrReadinessSheetConfirmed = errors.New("the DR sheet is confirmed and cannot be rewritten")

// ErrReadinessSheetMissing is a day that has not been taken.
var ErrReadinessSheetMissing = errors.New("no DR sheet for that date")

// ErrReadinessSheetFailed is a confirmation refused because the day could not
// be taken. A failed sheet holds no judgement to stand behind, and signing it
// off would freeze the day as untakeable: nothing rewrites a confirmed sheet,
// so the day could never be taken again.
var ErrReadinessSheetFailed = errors.New("the DR sheet failed to generate and cannot be confirmed")

// ErrReadinessSheetChanged is a confirmation refused because the day was taken
// again since it was read. A signature stands behind one snapshot of a day, and
// the groups of a snapshot the reader never saw are not it.
var ErrReadinessSheetChanged = errors.New("the DR sheet was taken again after it was read")

// DRSheetGroup is one protection group as it stood when the snapshot was
// taken, with whether it had been judged at all. The readiness is the stored
// verdict over the whole group; what a reader may see of it is decided when the
// day is read, never here.
type DRSheetGroup struct {
	Readiness domain.GroupReadiness `json:"readiness"`
	// Status is ReadinessEvaluated or ReadinessAwaitingEvaluation.
	Status string `json:"status"`
}

// DRSheet is one snapshot day.
type DRSheet struct {
	// Date is the plain calendar date in Timezone, not a period: a snapshot is
	// of a moment, and generatedAt is that moment.
	Date          string
	Timezone      string
	GeneratedAt   time.Time
	Status        string
	FailureReason string
	Groups        []DRSheetGroup
	Confirmation  *domain.JudgementConfirmation
}

// DRSheetVerdict is one group's verdict on one day, without its findings.
type DRSheetVerdict struct {
	GroupID string                  `json:"groupId"`
	Verdict domain.ReadinessVerdict `json:"verdict"`
}

// DRSheetSummary is one day with each group's verdict and without the
// snapshots. The list screen counts a day over the groups the reader may see,
// so a stored total would be the wrong total for a scoped reader; naming each
// group's verdict lets their scope decide without the findings travelling.
type DRSheetSummary struct {
	DRSheet
	Verdicts []DRSheetVerdict
}

// PostgresDRSheets reads and writes the DR sheets of a database.
type PostgresDRSheets struct {
	pool *pgxpool.Pool
}

// DRSheets is the DR sheet store of this database.
func (p *Postgres) DRSheets() *PostgresDRSheets {
	return &PostgresDRSheets{pool: p.pool}
}

// drSheetGroups is the document the snapshots are kept in.
type drSheetGroups struct {
	Groups []DRSheetGroup `json:"groups"`
}

// SaveDRSheet writes a day's snapshot, replacing an unconfirmed one for the
// same date. A confirmed day never changes: the write is refused with
// ErrReadinessSheetConfirmed rather than quietly ignored.
func (p *PostgresDRSheets) SaveDRSheet(ctx context.Context, sheet DRSheet) error {
	groups := sheet.Groups
	if groups == nil {
		groups = []DRSheetGroup{}
	}
	payload, err := json.Marshal(drSheetGroups{Groups: groups})
	if err != nil {
		return err
	}
	tag, err := p.pool.Exec(ctx, `
INSERT INTO dr_sheets (sheet_date, timezone, generated_at, status, failure_reason, payload, updated_at)
VALUES ($1::date, $2, $3, $4, $5, $6, now())
ON CONFLICT (sheet_date) DO UPDATE SET
    timezone = excluded.timezone, generated_at = excluded.generated_at, status = excluded.status,
    failure_reason = excluded.failure_reason, payload = excluded.payload, updated_at = now()
WHERE dr_sheets.confirmed_at IS NULL`,
		sheet.Date, sheet.Timezone, sheet.GeneratedAt, sheet.Status, sheet.FailureReason, payload)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrReadinessSheetConfirmed
	}
	return nil
}

const drSheetSelect = `
SELECT to_char(sheet_date, 'YYYY-MM-DD'), timezone, generated_at, status, failure_reason,
       confirmed_at, confirmed_by, confirm_note, payload
FROM dr_sheets`

// DRSheet reads one day whole, every group's snapshot with it.
func (p *PostgresDRSheets) DRSheet(ctx context.Context, date string) (DRSheet, bool, error) {
	if date == "" {
		return DRSheet{}, false, nil
	}
	sheet, err := scanDRSheet(p.pool.QueryRow(ctx, drSheetSelect+` WHERE sheet_date = $1::date`, date))
	if errors.Is(err, pgx.ErrNoRows) {
		return DRSheet{}, false, nil
	}
	return sheet, err == nil, err
}

// drSheetListSQL reads the newest days with each group's verdict and without
// the snapshots. A month of a fleet's snapshots is megabytes of document the
// list never shows; the verdicts are a few hundred short strings.
const drSheetListSQL = `
SELECT to_char(s.sheet_date, 'YYYY-MM-DD'), s.timezone, s.generated_at, s.status, s.failure_reason,
       s.confirmed_at, s.confirmed_by, s.confirm_note, coalesce(v.verdicts, '[]'::jsonb)
FROM dr_sheets s
LEFT JOIN LATERAL (
    SELECT jsonb_agg(jsonb_build_object(
        'groupId', g->'readiness'->>'groupId',
        'verdict', g->'readiness'->>'verdict')) AS verdicts
    FROM jsonb_array_elements(s.payload->'groups') g
) v ON true
ORDER BY s.sheet_date DESC
LIMIT $1`

// ListDRSheets reads the newest days first, each with its verdicts and without
// its snapshots.
func (p *PostgresDRSheets) ListDRSheets(ctx context.Context, limit int) ([]DRSheetSummary, error) {
	rows, err := p.pool.Query(ctx, drSheetListSQL, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	days := []DRSheetSummary{}
	for rows.Next() {
		var summary DRSheetSummary
		var verdicts []byte
		sheet, err := scanDRSheetInto(rows, &verdicts)
		summary.DRSheet = sheet
		if err != nil {
			return nil, err
		}
		summary.Verdicts = []DRSheetVerdict{}
		if len(verdicts) > 0 {
			if err := json.Unmarshal(verdicts, &summary.Verdicts); err != nil {
				return nil, err
			}
		}
		days = append(days, summary)
	}
	return days, rows.Err()
}

// DRSheetDay is one snapshot day as one group's report reads it: whether the
// day was taken, and the group's verdicts on it without the findings.
type DRSheetDay struct {
	Date          string
	Timezone      string
	GeneratedAt   time.Time
	Status        string
	FailureReason string
	Confirmation  *domain.JudgementConfirmation
	// Group is nil on a day whose snapshot does not hold this group.
	Group *DRSheetDayGroup
}

// DRSheetDayGroup is one group's line of one day.
type DRSheetDayGroup struct {
	Status      string                  `json:"status"`
	Verdict     domain.ReadinessVerdict `json:"verdict"`
	EvaluatedAt time.Time               `json:"evaluatedAt"`
	Events      []ReadinessEventVerdict `json:"events"`
	Target      *domain.RecoveryTarget  `json:"target"`
}

// drSheetDaysSQL reads one group out of each day's document. A year of a
// fleet's snapshots is not something to carry across to show one group's
// verdicts.
const drSheetDaysSQL = `
SELECT to_char(s.sheet_date, 'YYYY-MM-DD'), s.timezone, s.generated_at, s.status, s.failure_reason,
       s.confirmed_at, s.confirmed_by, s.confirm_note, held.line
FROM dr_sheets s
LEFT JOIN LATERAL (
    SELECT jsonb_build_object(
        'status', g->'status', 'verdict', g->'readiness'->'verdict',
        'evaluatedAt', g->'readiness'->'evaluatedAt', 'target', g->'readiness'->'target',
        'events', (SELECT jsonb_agg(jsonb_build_object('event', e->'event', 'verdict', e->'verdict') ORDER BY at)
                   FROM jsonb_array_elements(g->'readiness'->'events') WITH ORDINALITY AS listed(e, at))) AS line
    FROM jsonb_array_elements(s.payload->'groups') g
    WHERE g->'readiness'->>'groupId' = $1
    LIMIT 1
) held ON true
WHERE s.sheet_date BETWEEN $2::date AND $3::date
ORDER BY s.sheet_date`

// GroupDRSheetDays is one group on every day taken from one date to another,
// both included, oldest first. A day nobody took is absent, and the caller
// knows which days it asked for.
func (p *PostgresDRSheets) GroupDRSheetDays(ctx context.Context, groupID, from, to string) ([]DRSheetDay, error) {
	rows, err := p.pool.Query(ctx, drSheetDaysSQL, groupID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	days := []DRSheetDay{}
	for rows.Next() {
		var line []byte
		sheet, err := scanDRSheetInto(rows, &line)
		if err != nil {
			return nil, err
		}
		day := DRSheetDay{
			Date: sheet.Date, Timezone: sheet.Timezone, GeneratedAt: sheet.GeneratedAt,
			Status: sheet.Status, FailureReason: sheet.FailureReason, Confirmation: sheet.Confirmation,
		}
		if len(line) > 0 {
			if err := json.Unmarshal(line, &day.Group); err != nil {
				return nil, err
			}
		}
		days = append(days, day)
	}
	return days, rows.Err()
}

// drSheetConfirmSQL signs one snapshot of one day off. Every condition is in
// the UPDATE rather than read first and checked in Go: a snapshot runs against
// the same row, and a check made beforehand would be stale by the time the
// write lands. The version is one of those conditions, so a signature can only
// ever reach the snapshot it was written against.
const drSheetConfirmSQL = `
UPDATE dr_sheets SET confirmed_at = $2, confirmed_by = $3, confirm_note = $4, updated_at = now()
WHERE sheet_date = $1::date AND confirmed_at IS NULL AND status = $5 AND generated_at = $6`

// drSheetRefusalSQL reads the day a refused confirmation ran against, as it
// stands after the write. A refusal is read from this rather than from a row
// read alongside the UPDATE: a statement sees the snapshot it began with, while
// the UPDATE itself waits for the row and then tests the version it finds, so a
// day taken again in between is in the write's answer and not in that snapshot.
const drSheetRefusalSQL = `
SELECT status, confirmed_at IS NOT NULL FROM dr_sheets WHERE sheet_date = $1::date`

// ConfirmDRSheet records the person on duty signing one snapshot of a day off,
// naming the snapshot they read as generatedAt. A day already signed off is
// refused, one that could not be taken holds nothing to sign, one taken again
// since it was read is a snapshot they never saw, and one that does not exist
// cannot be signed at all.
func (p *PostgresDRSheets) ConfirmDRSheet(ctx context.Context, date string, generatedAt time.Time, confirmation domain.JudgementConfirmation) error {
	tag, err := p.pool.Exec(ctx, drSheetConfirmSQL,
		date, confirmation.At, confirmation.By, confirmation.Note, domain.SheetGenerated, generatedAt)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	var status string
	var confirmed bool
	switch err := p.pool.QueryRow(ctx, drSheetRefusalSQL, date).Scan(&status, &confirmed); {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrReadinessSheetMissing
	case err != nil:
		return err
	case confirmed:
		return ErrReadinessSheetConfirmed
	case status != domain.SheetGenerated:
		// A day taken again into a failure holds nothing to sign, which is more
		// use to the reader than being told the version moved.
		return ErrReadinessSheetFailed
	default:
		// The day is there, unsigned and taken, so the only condition left for
		// the write to have failed is the version: the day was taken again
		// since it was read.
		return ErrReadinessSheetChanged
	}
}

// scanDRSheet reads a day with its snapshots.
func scanDRSheet(row scanner) (DRSheet, error) {
	var payload []byte
	sheet, err := scanDRSheetInto(row, &payload)
	if err != nil {
		return sheet, err
	}
	sheet.Groups = []DRSheetGroup{}
	if len(payload) > 0 {
		var document drSheetGroups
		if err := json.Unmarshal(payload, &document); err != nil {
			return sheet, err
		}
		if document.Groups != nil {
			sheet.Groups = document.Groups
		}
	}
	return sheet, nil
}

// scanDRSheetInto reads the columns every DR sheet query selects, leaving the
// last one -- the snapshots, or the verdicts standing in for them -- to the
// caller.
func scanDRSheetInto(row scanner, last *[]byte) (DRSheet, error) {
	var sheet DRSheet
	var confirmedAt *time.Time
	var confirmedBy, note string
	if err := row.Scan(&sheet.Date, &sheet.Timezone, &sheet.GeneratedAt, &sheet.Status, &sheet.FailureReason,
		&confirmedAt, &confirmedBy, &note, last); err != nil {
		return sheet, err
	}
	sheet.Groups = []DRSheetGroup{}
	if confirmedAt != nil {
		sheet.Confirmation = &domain.JudgementConfirmation{By: confirmedBy, At: *confirmedAt, Note: note}
	}
	return sheet, nil
}
