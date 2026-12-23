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

// ListJudgementSheets reads the newest days first, rows and all: the list
// screen counts each day's verdicts over the part of the site the reader may
// see, so the counts cannot be precomputed.
func (p *PostgresSheets) ListJudgementSheets(ctx context.Context, limit int) ([]domain.JudgementSheet, error) {
	rows, err := p.pool.Query(ctx, sheetSelect+` ORDER BY sheet_date DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sheets := []domain.JudgementSheet{}
	for rows.Next() {
		sheet, err := scanSheet(rows)
		if err != nil {
			return nil, err
		}
		sheets = append(sheets, sheet)
	}
	return sheets, rows.Err()
}

// ConfirmJudgementSheet records the person on duty signing a sheet off. A
// sheet already signed off is refused, and one that does not exist cannot be.
func (p *PostgresSheets) ConfirmJudgementSheet(ctx context.Context, date string, confirmation domain.JudgementConfirmation) error {
	tag, err := p.pool.Exec(ctx, `
UPDATE judgement_sheets SET confirmed_at = $2, confirmed_by = $3, confirm_note = $4, updated_at = now()
WHERE sheet_date = $1::date AND confirmed_at IS NULL`, date, confirmation.At, confirmation.By, confirmation.Note)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	var confirmed bool
	switch err := p.pool.QueryRow(ctx, `SELECT confirmed_at IS NOT NULL FROM judgement_sheets WHERE sheet_date = $1::date`, date).Scan(&confirmed); {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrSheetMissing
	case err != nil:
		return err
	default:
		return ErrSheetConfirmed
	}
}

const sheetSelect = `
SELECT to_char(sheet_date, 'YYYY-MM-DD'), period_start, period_end, timezone, generated_at,
       status, failure_reason, confirmed_at, confirmed_by, confirm_note, payload
FROM judgement_sheets`

type scanner interface{ Scan(dest ...any) error }

func scanSheet(row scanner) (domain.JudgementSheet, error) {
	var sheet domain.JudgementSheet
	var from, to time.Time
	var confirmedAt *time.Time
	var confirmedBy, note string
	var payload []byte
	if err := row.Scan(&sheet.Date, &from, &to, &sheet.Timezone, &sheet.GeneratedAt,
		&sheet.Status, &sheet.FailureReason, &confirmedAt, &confirmedBy, &note, &payload); err != nil {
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
