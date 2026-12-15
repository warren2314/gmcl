package junior

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
)

var groundCode = regexp.MustCompile(`^[A-Z0-9]{2,8}$`)

// validateGroundDetails tidies the optional directory fields. Links must be
// https so that nothing else can end up in a page's href.
func validateGroundDetails(d *GroundDetails) error {
	tidy := func(v string, max int) (string, bool) {
		v = strings.Join(strings.Fields(v), " ")
		return v, len(v) <= max && strings.IndexFunc(v, unicode.IsControl) < 0
	}
	ok := true
	check := func(field *string, max int) {
		v, good := tidy(*field, max)
		*field = v
		ok = ok && good
	}
	check(&d.LocalName, 200)
	check(&d.Area, 100)
	check(&d.Borough, 100)
	check(&d.Phone, 40)
	d.Code = strings.ToUpper(strings.TrimSpace(d.Code))
	if d.Code != "" && !groundCode.MatchString(d.Code) {
		return fixtureValidation("ground codes are 2 to 8 letters or numbers, for example ADL")
	}
	if !ok {
		return fixtureValidation("ground details are too long or contain invalid characters")
	}
	for _, link := range []*string{&d.MapsURL, &d.W3WAccess, &d.W3WEntrance, &d.ParkingOffSite} {
		v := strings.TrimSpace(*link)
		if v == "" {
			*link = ""
			continue
		}
		if strings.HasPrefix(v, "what3words.com/") || strings.HasPrefix(v, "w3w.co/") {
			v = "https://" + v
		}
		if strings.HasPrefix(v, "http://") {
			v = "https://" + strings.TrimPrefix(v, "http://")
		}
		if !strings.HasPrefix(v, "https://") || len(v) > 1000 || strings.ContainsAny(v, " \"'<>") {
			return fixtureValidation("map and what3words links must be web addresses starting https://")
		}
		*link = v
	}
	return nil
}

// attachGroundClubs fills Ground.Clubs for every ground in the slice.
func attachGroundClubs(ctx context.Context, q DBTX, grounds []Ground) error {
	rows, err := q.Query(ctx, `SELECT cg.ground_id,c.id,c.name FROM club_grounds cg JOIN clubs c ON c.id=cg.club_id ORDER BY lower(c.name),c.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	byGround := map[int64][]GroundClub{}
	for rows.Next() {
		var groundID int64
		var c GroundClub
		if err = rows.Scan(&groundID, &c.ID, &c.Name); err != nil {
			return err
		}
		byGround[groundID] = append(byGround[groundID], c)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for i := range grounds {
		grounds[i].Clubs = byGround[grounds[i].ID]
	}
	return nil
}

// ClubGrounds lists the grounds a club plays at. Staff and the club's own
// portal users can read it.
func (s *Service) ClubGrounds(ctx context.Context, p Principal, clubID int32) ([]Ground, error) {
	if err := Authorize(ctx, s.DB, p, clubID, false); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT `+groundColumns+` FROM grounds g JOIN club_grounds cg ON cg.ground_id=g.id WHERE cg.club_id=$1 AND NOT g.archived ORDER BY g.in_league_use IS NOT TRUE,g.name,g.id`, clubID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Ground{}
	for rows.Next() {
		g, err := scanGround(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, attachGroundClubs(ctx, s.DB, out)
}

func (s *Service) groundAdminTx(ctx context.Context, p Principal) (pgx.Tx, error) {
	if p.AdminID < 1 || p.ReadOnly {
		return nil, ErrForbidden
	}
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	if err = Authorize(ctx, tx, p, 0, true); err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	return tx, nil
}

// LinkClubGround records that a club plays at a ground.
func (s *Service) LinkClubGround(ctx context.Context, p Principal, clubID int32, groundID int64) error {
	tx, err := s.groundAdminTx(ctx, p)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = linkClubGround(ctx, tx, p, clubID, groundID, "Linked by staff"); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func linkClubGround(ctx context.Context, tx pgx.Tx, p Principal, clubID int32, groundID int64, source string) error {
	var valid bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM clubs WHERE id=$1) AND EXISTS(SELECT 1 FROM grounds WHERE id=$2)`, clubID, groundID).Scan(&valid); err != nil {
		return err
	}
	if !valid {
		return ErrNotFound
	}
	tag, err := tx.Exec(ctx, `INSERT INTO club_grounds(club_id,ground_id,source) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, clubID, groundID, source)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	return Audit(ctx, tx, p, 0, "ground", groundID, "club_ground_linked", map[string]any{"club_id": clubID, "source": source})
}

// UnlinkClubGround removes a club from a ground. The ground itself and any
// fixture history are kept.
func (s *Service) UnlinkClubGround(ctx context.Context, p Principal, clubID int32, groundID int64) error {
	tx, err := s.groundAdminTx(ctx, p)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `DELETE FROM club_grounds WHERE club_id=$1 AND ground_id=$2`, clubID, groundID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if err = Audit(ctx, tx, p, 0, "ground", groundID, "club_ground_unlinked", map[string]any{"club_id": clubID}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// GroundImportRow is a club row from the league grounds list that could not
// be linked to exactly one club automatically.
type GroundImportRow struct {
	ID                   int64
	ClubLabel, Note      string
	Status               string
	GroundID             int64
	GroundName, Postcode string
	Candidates           []GroundClub
}

// GroundImportReview lists the spreadsheet club rows still needing a decision.
func (s *Service) GroundImportReview(ctx context.Context, p Principal) ([]GroundImportRow, error) {
	if p.AdminID < 1 || p.ReadOnly {
		return nil, ErrForbidden
	}
	if err := Authorize(ctx, s.DB, p, 0, false); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT i.id,i.club_label,i.note,i.status,g.id,g.name,g.postcode,
		COALESCE((SELECT array_agg(c.id ORDER BY c.id) FROM clubs c WHERE c.id=ANY(i.candidate_club_ids)),'{}'),
		COALESCE((SELECT array_agg(c.name ORDER BY c.id) FROM clubs c WHERE c.id=ANY(i.candidate_club_ids)),'{}')
		FROM ground_club_import i JOIN grounds g ON g.id=i.ground_id
		WHERE i.status IN ('unmatched','ambiguous') ORDER BY i.status,lower(i.club_label)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GroundImportRow{}
	for rows.Next() {
		var r GroundImportRow
		var ids []int32
		var names []string
		if err = rows.Scan(&r.ID, &r.ClubLabel, &r.Note, &r.Status, &r.GroundID, &r.GroundName, &r.Postcode, &ids, &names); err != nil {
			return nil, err
		}
		for i := range ids {
			r.Candidates = append(r.Candidates, GroundClub{ID: ids[i], Name: names[i]})
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// groundImportMatchSQL is the same matching run by the import migration. It
// links rows whose club name now matches exactly one club, for example after
// a club has been added to the system.
const groundImportMatchSQL = `
WITH found AS (
 SELECT i.id, COALESCE(array_agg(c.id ORDER BY c.id) FILTER (WHERE c.id IS NOT NULL),'{}') AS ids
 FROM ground_club_import i
 LEFT JOIN clubs c ON ground_club_match_key(c.name) <> '' AND ground_club_match_key(c.name) = ground_club_match_key(i.match_name)
 WHERE i.status IN ('unmatched','ambiguous')
 GROUP BY i.id
)
UPDATE ground_club_import i SET
 candidate_club_ids = found.ids,
 status = CASE cardinality(found.ids) WHEN 0 THEN 'unmatched' WHEN 1 THEN 'matched' ELSE 'ambiguous' END,
 club_id = CASE WHEN cardinality(found.ids) = 1 THEN found.ids[1] END,
 updated_at = now()
FROM found WHERE found.id = i.id`

// RecheckGroundImport re-runs name matching and returns how many rows were linked.
func (s *Service) RecheckGroundImport(ctx context.Context, p Principal) (int, error) {
	tx, err := s.groundAdminTx(ctx, p)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, groundImportMatchSQL); err != nil {
		return 0, err
	}
	rows, err := tx.Query(ctx, `SELECT club_id,ground_id FROM ground_club_import WHERE status='matched' AND club_id IS NOT NULL AND NOT EXISTS(SELECT 1 FROM club_grounds cg WHERE cg.club_id=ground_club_import.club_id AND cg.ground_id=ground_club_import.ground_id)`)
	if err != nil {
		return 0, err
	}
	type pair struct {
		club   int32
		ground int64
	}
	pairs := []pair{}
	for rows.Next() {
		var x pair
		if err = rows.Scan(&x.club, &x.ground); err != nil {
			rows.Close()
			return 0, err
		}
		pairs = append(pairs, x)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return 0, err
	}
	for _, x := range pairs {
		if err = linkClubGround(ctx, tx, p, x.club, x.ground, "GMCL grounds list (matched by club name)"); err != nil {
			return 0, err
		}
	}
	return len(pairs), tx.Commit(ctx)
}

// ResolveGroundImport links a reviewed spreadsheet row to a club, or dismisses
// it when clubID is 0 (for example a club that is not in the league system).
func (s *Service) ResolveGroundImport(ctx context.Context, p Principal, importID int64, clubID int32) error {
	tx, err := s.groundAdminTx(ctx, p)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var groundID int64
	var label string
	err = tx.QueryRow(ctx, `SELECT ground_id,club_label FROM ground_club_import WHERE id=$1 AND status IN ('unmatched','ambiguous') FOR UPDATE`, importID).Scan(&groundID, &label)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	status := "dismissed"
	if clubID > 0 {
		status = "linked"
		if err = linkClubGround(ctx, tx, p, clubID, groundID, "GMCL grounds list ("+label+"), reviewed by staff"); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE ground_club_import SET status=$2,club_id=NULLIF($3,0),reviewed_by_admin_id=$4,updated_at=now() WHERE id=$1`, importID, status, clubID, p.AdminID); err != nil {
		return err
	}
	if err = Audit(ctx, tx, p, 0, "ground", groundID, "ground_import_"+status, map[string]any{"import_id": importID, "club_label": label, "club_id": clubID}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
