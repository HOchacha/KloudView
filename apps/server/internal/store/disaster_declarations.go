package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

// A declaration is the record of a person deciding that a group's site or
// server is lost, and of a second person agreeing. It is the first thing an
// examiner asks for and the last thing that may be written twice, so it lives
// in a table of its own rather than in the state document the operator's
// records are snapshotted into every few seconds.
//
// Two properties are the reason for the table and not the document:
//
//   - One live declaration per group, enforced by the database. Two people
//     declaring the same disaster in the same minute is the ordinary case, not
//     a race somebody contrived: the second is refused and told whose
//     declaration already stands, rather than both being accepted and one
//     silently winning the snapshot.
//   - Committed before the answer. A declaration authorises a run against real
//     hosts. One that was accepted and then lost in an unsaved snapshot would
//     leave a run nothing authorised, and one whose withdrawal was lost would
//     leave an authorisation somebody thought they had taken back.

// declarationLiveStatuses is domain's three live statuses written as SQL, for
// the partial index and the lookup that both need it.
// TestTheLiveDeclarationStatusesAgreeWithTheDomain walks every status and fails
// if this list and domain.DisasterDeclaration.Live ever disagree.
const declarationLiveStatuses = `('declared', 'approved', 'started')`

// declarationOneLivePerGroupIndex is the index that holds a group to one live
// declaration. Its name is what Postgres reports when a second insert is
// refused, and what tells that refusal apart from any other unique violation.
const declarationOneLivePerGroupIndex = "disaster_declarations_one_live_per_group"

// disasterDeclarationSchema is the declaration record.
//
// Why each column is a column rather than a field of the document:
//   - group_id and status carry the partial unique index above, which is the
//     whole point.
//   - declared_by, declared_at and expires_at are what a list screen reads and
//     what the sweep that expires overdue declarations reads, so neither has
//     to open every document.
//   - run_id is how a run is traced back to what authorised it, which is the
//     question the record page answers.
//   - updated_at is the version a save is held to, so two consoles editing one
//     declaration cannot overwrite each other without noticing.
//
// The document carries the evidence, the expected loss and the words the
// declarer wrote, which are only ever read whole with the declaration.
const disasterDeclarationSchema = `
CREATE TABLE IF NOT EXISTS disaster_declarations (
    id text PRIMARY KEY,
    group_id text NOT NULL,
    status text NOT NULL,
    drill boolean NOT NULL DEFAULT false,
    declared_by text NOT NULL,
    declared_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    run_id text NOT NULL DEFAULT '',
    payload jsonb NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS ` + declarationOneLivePerGroupIndex + `
    ON disaster_declarations (group_id)
    WHERE status IN ` + declarationLiveStatuses + `;
CREATE INDEX IF NOT EXISTS disaster_declarations_by_group
    ON disaster_declarations (group_id, declared_at DESC);
CREATE INDEX IF NOT EXISTS disaster_declarations_overdue
    ON disaster_declarations (expires_at)
    WHERE status IN ('declared', 'approved');
CREATE INDEX IF NOT EXISTS disaster_declarations_by_run
    ON disaster_declarations (run_id)
    WHERE run_id <> '';
`

// ErrDeclarationExists is a second live declaration for a group that already
// has one. The caller turns it into a conflict that names the first.
var ErrDeclarationExists = errors.New("this group already has a live declaration")

// ErrDeclarationChanged is a save whose base version is no longer the live one:
// somebody else approved, withdrew or started this declaration in between.
var ErrDeclarationChanged = errors.New("this declaration changed while you were reading it")

// PostgresDeclarations is the declaration record in the database.
type PostgresDeclarations struct{ pool *pgxpool.Pool }

// Declarations is the declaration store on this database.
func (p *Postgres) Declarations() *PostgresDeclarations {
	return &PostgresDeclarations{pool: p.pool}
}

// CreateDeclaration writes a new declaration, and refuses a second live one for
// the same group.
func (d *PostgresDeclarations) CreateDeclaration(ctx context.Context, declaration domain.DisasterDeclaration) error {
	payload, err := json.Marshal(declaration)
	if err != nil {
		return err
	}
	_, err = d.pool.Exec(ctx, `
        INSERT INTO disaster_declarations
            (id, group_id, status, drill, declared_by, declared_at, expires_at, updated_at, run_id, payload)
        VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		declaration.ID, declaration.GroupID, declaration.Status, declaration.Drill, declaration.DeclaredBy,
		declaration.DeclaredAt, declaration.ExpiresAt, declaration.UpdatedAt, declaration.RunID, payload)
	var violation *pgconn.PgError
	if errors.As(err, &violation) && violation.Code == "23505" &&
		violation.ConstraintName == declarationOneLivePerGroupIndex {
		return ErrDeclarationExists
	}
	return err
}

// SaveDeclaration replaces a declaration, holding the caller to the version it
// read. An approval, a withdrawal and a start all go through here, so two
// people acting on one declaration at the same moment cannot both succeed.
func (d *PostgresDeclarations) SaveDeclaration(ctx context.Context, declaration domain.DisasterDeclaration, expected time.Time) error {
	payload, err := json.Marshal(declaration)
	if err != nil {
		return err
	}
	tag, err := d.pool.Exec(ctx, `
        UPDATE disaster_declarations
           SET status = $2, drill = $3, expires_at = $4, updated_at = $5, run_id = $6, payload = $7
         WHERE id = $1 AND updated_at = $8`,
		declaration.ID, declaration.Status, declaration.Drill, declaration.ExpiresAt, declaration.UpdatedAt,
		declaration.RunID, payload, expected)
	var violation *pgconn.PgError
	if errors.As(err, &violation) && violation.Code == "23505" &&
		violation.ConstraintName == declarationOneLivePerGroupIndex {
		// Going from withdrawn or expired back to live is not something the
		// API offers, and if it ever did, the index would be what stopped it
		// creating a second live declaration.
		return ErrDeclarationExists
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrDeclarationChanged
	}
	return nil
}

// Declaration reads one by its id.
func (d *PostgresDeclarations) Declaration(ctx context.Context, id string) (domain.DisasterDeclaration, bool, error) {
	return d.one(ctx, `SELECT payload FROM disaster_declarations WHERE id = $1`, id)
}

// LiveDeclaration is the group's declaration that still stands, if it has one.
// It is what a second declarer is refused with, and what the failover route
// reads to find its authorisation.
func (d *PostgresDeclarations) LiveDeclaration(ctx context.Context, groupID string) (domain.DisasterDeclaration, bool, error) {
	return d.one(ctx, `
        SELECT payload FROM disaster_declarations
         WHERE group_id = $1 AND status IN `+declarationLiveStatuses+`
         ORDER BY declared_at DESC LIMIT 1`, groupID)
}

// DeclarationForRun is what authorised one run, for the record page.
func (d *PostgresDeclarations) DeclarationForRun(ctx context.Context, runID string) (domain.DisasterDeclaration, bool, error) {
	if runID == "" {
		return domain.DisasterDeclaration{}, false, nil
	}
	return d.one(ctx, `SELECT payload FROM disaster_declarations WHERE run_id = $1 LIMIT 1`, runID)
}

// ListDeclarations is a group's declarations newest first, or every group's
// where the group is empty.
func (d *PostgresDeclarations) ListDeclarations(ctx context.Context, groupID string, limit int) ([]domain.DisasterDeclaration, error) {
	if limit <= 0 || limit > declarationListLimit {
		limit = declarationListLimit
	}
	sql := `SELECT payload FROM disaster_declarations ORDER BY declared_at DESC LIMIT $1`
	args := []any{limit}
	if groupID != "" {
		sql = `SELECT payload FROM disaster_declarations WHERE group_id = $2 ORDER BY declared_at DESC LIMIT $1`
		args = append(args, groupID)
	}
	rows, err := d.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	declarations := []domain.DisasterDeclaration{}
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		var declaration domain.DisasterDeclaration
		if err := json.Unmarshal(payload, &declaration); err != nil {
			return nil, err
		}
		declarations = append(declarations, declaration)
	}
	return declarations, rows.Err()
}

// declarationListLimit is how many one read returns. A group declares a
// disaster rarely and drills it a few times a year, so a hundred is a long
// history; the cap is here so a caller cannot ask for the whole table.
const declarationListLimit = 100

// ExpireDeclarations marks every declaration whose window has closed. It is
// run before a declaration is read for a decision, so that nothing is ever
// approved or started against a record this server has not yet got round to
// ageing. The returned ids are what the audit log records.
//
// A started declaration is never expired here: its run is what says whether it
// is finished, and a failover that is still fencing a server is not something a
// clock takes the authorisation away from half way through.
func (d *PostgresDeclarations) ExpireDeclarations(ctx context.Context, now time.Time) ([]string, error) {
	rows, err := d.pool.Query(ctx, `
        UPDATE disaster_declarations
           SET status = $1, updated_at = $2,
               payload = jsonb_set(jsonb_set(payload, '{status}', to_jsonb($1::text)),
                                   '{updatedAt}', to_jsonb($2::timestamptz))
         WHERE status IN ('declared', 'approved') AND expires_at <= $2
        RETURNING id`, domain.DeclarationExpired, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	expired := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		expired = append(expired, id)
	}
	return expired, rows.Err()
}

func (d *PostgresDeclarations) one(ctx context.Context, sql string, args ...any) (domain.DisasterDeclaration, bool, error) {
	var payload []byte
	if err := d.pool.QueryRow(ctx, sql, args...).Scan(&payload); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.DisasterDeclaration{}, false, nil
		}
		return domain.DisasterDeclaration{}, false, err
	}
	var declaration domain.DisasterDeclaration
	if err := json.Unmarshal(payload, &declaration); err != nil {
		return domain.DisasterDeclaration{}, false, err
	}
	return declaration, true, nil
}
