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

// judgementSheetSchema keeps one row per inspection day, for good: a sheet is
// a few hundred rows of JSON and the site signs it off as the record of that
// day. The date is the key, so regenerating a day replaces it rather than
// adding a second judgement of it.
//
// The period, the zone and the confirmation are columns rather than document
// fields because the list screen reads them for every day at once and never
// needs the rows. The rows, and the rule snapshot each carries, stay in the
// document: they are read whole or not at all.
var judgementSheetSchema = `
CREATE TABLE IF NOT EXISTS judgement_sheets (
    sheet_date date PRIMARY KEY,
    period_start timestamptz NOT NULL,
    period_end timestamptz NOT NULL,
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

// ErrSheetConfirmed is a write refused because the sheet is signed off.
var ErrSheetConfirmed = errors.New("the sheet is confirmed and cannot be rewritten")

// ErrSheetMissing is a sheet that has not been generated.
var ErrSheetMissing = errors.New("no sheet for that date")

// ErrSheetFailed is a confirmation refused because the day could not be
// judged. A failed sheet holds no judgement to stand behind, and signing it
// off would freeze the day as unjudgeable: nothing may rewrite a confirmed
// sheet, so the day could never be judged again.
var ErrSheetFailed = errors.New("the sheet failed to generate and cannot be confirmed")

// PostgresSheets reads and writes the judgement sheets of a database.
type PostgresSheets struct {
	pool *pgxpool.Pool
}

// Sheets is the sheet store of this database.
func (p *Postgres) Sheets() *PostgresSheets {
	return &PostgresSheets{pool: p.pool}
}

// sheetRows is the document the rows and their evidence are kept in.
type sheetRows struct {
	Rows []domain.JudgementRow `json:"rows"`
}

// SaveJudgementSheet writes a day's judgement, replacing an unconfirmed sheet
// for the same date. A confirmed sheet never changes: the write is refused
// with ErrSheetConfirmed rather than quietly ignored.
func (p *PostgresSheets) SaveJudgementSheet(ctx context.Context, sheet domain.JudgementSheet) error {
	payload, err := json.Marshal(sheetRows{Rows: sheet.Rows})
	if err != nil {
		return err
	}
	from, to, err := sheetPeriod(sheet)
	if err != nil {
		return err
	}
	tag, err := p.pool.Exec(ctx, `
INSERT INTO judgement_sheets (sheet_date, period_start, period_end, timezone, generated_at, status, failure_reason, payload, updated_at)
VALUES ($1::date, $2, $3, $4, $5, $6, $7, $8, now())
ON CONFLICT (sheet_date) DO UPDATE SET
    period_start = excluded.period_start, period_end = excluded.period_end, timezone = excluded.timezone,
    generated_at = excluded.generated_at, status = excluded.status, failure_reason = excluded.failure_reason,
    payload = excluded.payload, updated_at = now()
WHERE judgement_sheets.confirmed_at IS NULL`,
		sheet.Date, from, to, sheet.Timezone, sheet.GeneratedAt, sheet.Status, sheet.FailureReason, payload)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrSheetConfirmed
	}
	return nil
}

// JudgementSheet reads one day whole, rows and all.
func (p *PostgresSheets) JudgementSheet(ctx context.Context, date string) (domain.JudgementSheet, bool, error) {
	if date == "" {
		return domain.JudgementSheet{}, false, nil
	}
	row := p.pool.QueryRow(ctx, sheetSelect+` WHERE sheet_date = $1::date`, date)
	sheet, err := scanSheet(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.JudgementSheet{}, false, nil
	}
	return sheet, err == nil, err
}

// JudgementTally is how many rows of one verdict one resource holds on one
// day. The list screen counts a day over the part of the site the reader may
// see, so a stored total would be the wrong total for most readers; tallying
// by resource lets the reader's scope decide without the rows travelling.
type JudgementTally struct {
	ResourceID string         `json:"resourceId"`
	Verdict    domain.Verdict `json:"verdict"`
	Rows       int            `json:"rows"`
}

// JudgementSheetSummary is one day without its rows.
type JudgementSheetSummary struct {
	domain.JudgementSheet
	Tallies []JudgementTally
}

// sheetListSQL reads the newest days with their tallies and without their
// rows. The console lists sheets on a page that refreshes every ten seconds,
// and a month of a production fleet's rows is tens of megabytes of document
// that the list never shows; the tallies are a few hundred small numbers.
const sheetListSQL = `
SELECT to_char(s.sheet_date, 'YYYY-MM-DD'), s.period_start, s.period_end, s.timezone, s.generated_at,
       s.status, s.failure_reason, s.confirmed_at, s.confirmed_by, s.confirm_note,
       coalesce(c.tallies, '[]'::jsonb)
FROM judgement_sheets s
LEFT JOIN LATERAL (
    SELECT jsonb_agg(jsonb_build_object('resourceId', g.resource_id, 'verdict', g.verdict, 'rows', g.n)) AS tallies
    FROM (SELECT r->>'resourceId' AS resource_id, r->>'verdict' AS verdict, count(*) AS n
          FROM jsonb_array_elements(s.payload->'rows') r
          GROUP BY 1, 2) g
) c ON true
ORDER BY s.sheet_date DESC
LIMIT $1`

// ListJudgementSheets reads the newest days first, each with its tallies and
// without its rows.
func (p *PostgresSheets) ListJudgementSheets(ctx context.Context, limit int) ([]JudgementSheetSummary, error) {
	rows, err := p.pool.Query(ctx, sheetListSQL, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sheets := []JudgementSheetSummary{}
	for rows.Next() {
		summary, err := scanSheetSummary(rows)
		if err != nil {
			return nil, err
		}
		sheets = append(sheets, summary)
	}
	return sheets, rows.Err()
}

func scanSheetSummary(row scanner) (JudgementSheetSummary, error) {
	var summary JudgementSheetSummary
	var tallies []byte
	sheet, err := scanSheetInto(row, &tallies)
	summary.JudgementSheet = sheet
	if err != nil {
		return summary, err
	}
	summary.Tallies = []JudgementTally{}
	if len(tallies) > 0 {
		if err := json.Unmarshal(tallies, &summary.Tallies); err != nil {
			return summary, err
		}
	}
	return summary, nil
}

// sheetConfirmSQL signs one day off and says what it found, in one statement.
// Only a generated day that nobody has signed off may be confirmed, and both
// conditions are in the UPDATE rather than read first and checked in Go: a
// regeneration that turns the day into a failure runs against the same row,
// and a check made beforehand would be stale by the time the write lands.
//
// The row the statement reports is the row the UPDATE tested, so the reason a
// confirmation was refused is the reason the database refused it.
const sheetConfirmSQL = `
WITH existing AS (
    SELECT status, confirmed_at IS NOT NULL AS confirmed
    FROM judgement_sheets WHERE sheet_date = $1::date
), signed AS (
    UPDATE judgement_sheets SET confirmed_at = $2, confirmed_by = $3, confirm_note = $4, updated_at = now()
    WHERE sheet_date = $1::date AND confirmed_at IS NULL AND status = $5
    RETURNING sheet_date
)
SELECT existing.status, existing.confirmed, (SELECT count(*) FROM signed) = 1 FROM existing`

// ConfirmJudgementSheet records the person on duty signing a sheet off. A
// sheet already signed off is refused, one that could not be judged holds
// nothing to sign, and one that does not exist cannot be signed at all.
func (p *PostgresSheets) ConfirmJudgementSheet(ctx context.Context, date string, confirmation domain.JudgementConfirmation) error {
	var status string
	var confirmed, signed bool
	switch err := p.pool.QueryRow(ctx, sheetConfirmSQL,
		date, confirmation.At, confirmation.By, confirmation.Note, domain.SheetGenerated,
	).Scan(&status, &confirmed, &signed); {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrSheetMissing
	case err != nil:
		return err
	case signed:
		return nil
	case confirmed:
		return ErrSheetConfirmed
	case status != domain.SheetGenerated:
		return ErrSheetFailed
	default:
		// The day was there to sign and the write still did not take it, so
		// another confirmation won the row between the read and the lock.
		return ErrSheetConfirmed
	}
}

const sheetSelect = `
SELECT to_char(sheet_date, 'YYYY-MM-DD'), period_start, period_end, timezone, generated_at,
       status, failure_reason, confirmed_at, confirmed_by, confirm_note, payload
FROM judgement_sheets`

type scanner interface{ Scan(dest ...any) error }

// scanSheet reads a sheet with its rows.
func scanSheet(row scanner) (domain.JudgementSheet, error) {
	var payload []byte
	sheet, err := scanSheetInto(row, &payload)
	if err != nil {
		return sheet, err
	}
	sheet.Rows = []domain.JudgementRow{}
	if len(payload) > 0 {
		var document sheetRows
		if err := json.Unmarshal(payload, &document); err != nil {
			return sheet, err
		}
		if document.Rows != nil {
			sheet.Rows = document.Rows
		}
	}
	return sheet, nil
}

// scanSheetInto reads the columns every sheet query selects, leaving the last
// one -- the rows, or the tallies standing in for them -- to the caller.
func scanSheetInto(row scanner, last *[]byte) (domain.JudgementSheet, error) {
	var sheet domain.JudgementSheet
	var from, to time.Time
	var confirmedAt *time.Time
	var confirmedBy, note string
	if err := row.Scan(&sheet.Date, &from, &to, &sheet.Timezone, &sheet.GeneratedAt,
		&sheet.Status, &sheet.FailureReason, &confirmedAt, &confirmedBy, &note, last); err != nil {
		return sheet, err
	}
	location, err := time.LoadLocation(sheet.Timezone)
	if err != nil {
		location = time.UTC
	}
	sheet.From, sheet.To = sheetTime(from, location), sheetTime(to, location)
	if confirmedAt != nil {
		sheet.Confirmation = &domain.JudgementConfirmation{By: confirmedBy, At: *confirmedAt, Note: note}
	}
	return sheet, nil
}

// sheetTime writes a stored boundary the way the sheet reports it: to the
// minute in the sheet's own zone, as the daily summary writes its times.
func sheetTime(value time.Time, location *time.Location) string {
	return value.In(location).Format("2006-01-02T15:04Z07:00")
}

// sheetPeriod reads back the boundaries a sheet reports, so the columns and
// the document never disagree about which day was judged.
func sheetPeriod(sheet domain.JudgementSheet) (time.Time, time.Time, error) {
	from, err := time.Parse("2006-01-02T15:04Z07:00", sheet.From)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	to, err := time.Parse("2006-01-02T15:04Z07:00", sheet.To)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	return from.UTC(), to.UTC(), nil
}
