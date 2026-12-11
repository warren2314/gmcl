package junior

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

// Outcomes of a public access request. The public page shows the same wording
// for both so that nobody can use it to discover who a club's Junior Lead is.
const (
	AccessRequestInvited = "invited"
	AccessRequestQueued  = "queued"

	// maxPendingRequestsPerEmail stops one mailbox from flooding the staff queue.
	maxPendingRequestsPerEmail = 3
)

// ClubChoice is a club offered on the public register page.
type ClubChoice struct {
	ID   int32
	Name string
}

// AccessRequestInput is what a volunteer types on the public register page.
// Exactly one of ClubID (an existing club) or NewClubName must be given.
type AccessRequestInput struct {
	ClubID      int32
	NewClubName string
	FullName    string
	Email       string
	Phone       string
	ClubRole    string
	Notes       string
}

// AccessRequest is a request as staff see it in the queue.
type AccessRequest struct {
	ID               int64
	ClubID           int32
	ClubName         string
	NewClubName      string
	FullName         string
	Email            string
	Phone            string
	ClubRole         string
	Notes            string
	Status           string
	ResolvedClubID   int32
	ResolvedClubName string
	DecidedBy        string
	DecisionNote     string
	CreatedAt        time.Time
	DecidedAt        *time.Time
	// Hints that help staff decide quickly.
	ClubHasLead      bool
	ClubHasInvite    bool
	LeadContactMatch bool
}

// IsNewClub reports whether the requester asked for a club that is not yet on record.
func (r AccessRequest) IsNewClub() bool { return r.ClubID == 0 }

// PublicClubChoices lists every club for the public register page. Club names
// are already public on the league's captain entry page.
func (s *Service) PublicClubChoices(ctx context.Context) ([]ClubChoice, error) {
	rows, err := s.DB.Query(ctx, `SELECT id,name FROM clubs ORDER BY lower(name),id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ClubChoice{}
	for rows.Next() {
		var c ClubChoice
		if err := rows.Scan(&c.ID, &c.Name); err != nil {
			return nil, err
		}
		result = append(result, c)
	}
	return result, rows.Err()
}

func cleanAccessText(value string, max int, label string, required bool) (string, error) {
	value = strings.Join(strings.Fields(value), " ")
	if required && value == "" {
		return "", fmt.Errorf("%w: enter %s", ErrValidation, label)
	}
	if len(value) > max || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("%w: %s must be at most %d characters", ErrValidation, label, max)
	}
	return value, nil
}

func normaliseAccessRequest(in AccessRequestInput) (AccessRequestInput, error) {
	var err error
	if in.FullName, err = cleanAccessText(in.FullName, 200, "your full name", true); err != nil {
		return in, err
	}
	if in.Email, err = CanonicalEmail(in.Email); err != nil {
		return in, err
	}
	if in.Phone, err = cleanAccessText(in.Phone, 80, "a phone number", false); err != nil {
		return in, err
	}
	if in.ClubRole, err = cleanAccessText(in.ClubRole, 120, "your role at the club", false); err != nil {
		return in, err
	}
	if in.NewClubName, err = cleanAccessText(in.NewClubName, 200, "the new club's name", false); err != nil {
		return in, err
	}
	notes := strings.TrimSpace(strings.ReplaceAll(in.Notes, "\r\n", "\n"))
	if len(notes) > 1000 || strings.IndexFunc(notes, func(r rune) bool { return unicode.IsControl(r) && r != '\n' }) >= 0 {
		return in, fmt.Errorf("%w: keep the note to at most 1000 characters", ErrValidation)
	}
	in.Notes = notes
	if (in.ClubID > 0) == (in.NewClubName != "") {
		return in, fmt.Errorf("%w: choose your club from the list, or choose \"My club isn't listed\" and enter its name", ErrValidation)
	}
	return in, nil
}

// SubmitAccessRequest records a public request for Junior Lead access.
//
// If the email is already recorded as the club's current Junior Lead contact
// and the club has no active portal lead, the invitation is sent straight away
// (it can only reach that recorded mailbox). Otherwise the request waits in the
// staff queue for one-click approval. The returned outcome is for tests and
// logging; the public page shows the same message either way.
func (s *Service) SubmitAccessRequest(ctx context.Context, in AccessRequestInput) (string, error) {
	in, err := normaliseAccessRequest(in)
	if err != nil {
		return "", err
	}
	if in.ClubID > 0 {
		var exists bool
		if err = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM clubs WHERE id=$1)`, in.ClubID).Scan(&exists); err != nil {
			return "", err
		}
		if !exists {
			return "", fmt.Errorf("%w: choose your club from the list", ErrValidation)
		}
	} else {
		// "New" clubs that are already on record are treated as that club.
		var existing int32
		err = s.DB.QueryRow(ctx, `SELECT id FROM clubs WHERE lower(btrim(name))=lower(btrim($1)) OR lower(btrim(COALESCE(short_name,'')))=lower(btrim($1)) ORDER BY id LIMIT 1`, in.NewClubName).Scan(&existing)
		if err == nil {
			in.ClubID, in.NewClubName = existing, ""
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
	}
	if in.ClubID > 0 && s.accessDeliveryReady() == nil {
		invited, err := s.tryAutomaticInvite(ctx, in)
		if err != nil {
			return "", err
		}
		if invited {
			return AccessRequestInvited, nil
		}
	}
	return AccessRequestQueued, s.queueAccessRequest(ctx, in)
}

// tryAutomaticInvite sends an invitation when the requester's email is the
// club's recorded current Junior Lead contact and nobody holds portal access.
func (s *Service) tryAutomaticInvite(ctx context.Context, in AccessRequestInput) (bool, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	// Lock the club first, the same order used by invitations and acceptance.
	var locked int32
	if err = tx.QueryRow(ctx, `SELECT id FROM clubs WHERE id=$1 FOR UPDATE`, in.ClubID).Scan(&locked); err != nil {
		return false, err
	}
	var eligible bool
	if err = tx.QueryRow(ctx, `SELECT
		NOT EXISTS(SELECT 1 FROM junior_memberships m WHERE m.club_id=$1 AND m.revoked_at IS NULL)
		AND NOT EXISTS(SELECT 1 FROM junior_access_tokens t JOIN junior_accounts a ON a.id=t.account_id
			WHERE t.club_id=$1 AND t.purpose='invite' AND t.consumed_at IS NULL AND t.revoked_at IS NULL AND t.expires_at>now() AND a.email<>$2)
		AND EXISTS(SELECT 1 FROM junior_contacts c
			JOIN junior_contact_roles r ON r.contact_id=c.id AND r.club_id=c.club_id
			JOIN junior_seasons s ON s.id=r.season_id
			WHERE c.club_id=$1 AND NOT c.archived AND lower(btrim(c.email))=$2
			  AND r.role='junior_lead' AND s.state='open'
			  AND r.starts_on<=CURRENT_DATE AND (r.ends_on IS NULL OR r.ends_on>=CURRENT_DATE))`, in.ClubID, in.Email).Scan(&eligible); err != nil {
		return false, err
	}
	if !eligible {
		return false, nil
	}
	var requestID int64
	err = tx.QueryRow(ctx, `SELECT id FROM junior_access_requests WHERE status='pending' AND email=$1 AND club_id=$2 FOR UPDATE`, in.Email, in.ClubID).Scan(&requestID)
	switch {
	case err == nil:
		_, err = tx.Exec(ctx, `UPDATE junior_access_requests SET full_name=$2,phone=$3,club_role=$4,notes=$5,status='auto_approved',resolved_club_id=club_id,decided_at=now(),decision_note='Email matched the club''s recorded Junior Lead contact',updated_at=now() WHERE id=$1`, requestID, in.FullName, in.Phone, in.ClubRole, in.Notes)
	case errors.Is(err, pgx.ErrNoRows):
		err = tx.QueryRow(ctx, `INSERT INTO junior_access_requests(club_id,full_name,email,phone,club_role,notes,status,resolved_club_id,decided_at,decision_note) VALUES($1,$2,$3,$4,$5,$6,'auto_approved',$1,now(),'Email matched the club''s recorded Junior Lead contact') RETURNING id`, in.ClubID, in.FullName, in.Email, in.Phone, in.ClubRole, in.Notes).Scan(&requestID)
	}
	if err != nil {
		return false, err
	}
	tokenID, raw, err := inviteLeadTx(ctx, tx, Principal{}, in.ClubID, in.Email, requestID)
	if errors.Is(err, ErrConflict) {
		// A link was emailed to this address less than a minute ago.
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if err = Audit(ctx, tx, Principal{}, in.ClubID, "access_request", requestID, "auto_approved", map[string]any{"email": in.Email}); err != nil {
		return false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	if err = s.deliverAccess(ctx, tokenID, in.Email, "GMCL Junior Lead invitation", raw, in.ClubID); err != nil {
		// The email did not go. Put the request back in the staff queue so
		// it is not lost; staff can approve it once email is working again.
		restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), accessDeliveryRecordTimeout)
		defer cancel()
		if _, e := s.DB.Exec(restoreCtx, `UPDATE junior_access_requests SET status='pending',resolved_club_id=NULL,decided_at=NULL,decision_note='',updated_at=now() WHERE id=$1 AND status='auto_approved'`, requestID); e != nil {
			slog.Error("junior access request could not be returned to the queue", "request_id", requestID, "error", e)
		}
		return false, nil
	}
	return true, nil
}

func (s *Service) queueAccessRequest(ctx context.Context, in AccessRequestInput) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Serialise requests from one mailbox so the per-email cap holds.
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "junior-access-request:"+in.Email); err != nil {
		return err
	}
	var pendingElsewhere int
	if err = tx.QueryRow(ctx, `SELECT COUNT(*) FROM junior_access_requests WHERE status='pending' AND email=$1 AND NOT (COALESCE(club_id,0)=$2 AND lower(btrim(new_club_name))=lower(btrim($3)))`, in.Email, in.ClubID, in.NewClubName).Scan(&pendingElsewhere); err != nil {
		return err
	}
	if pendingElsewhere >= maxPendingRequestsPerEmail {
		// Quietly ignore: staff already have several requests from this address.
		return nil
	}
	var requestID int64
	if err = tx.QueryRow(ctx, `INSERT INTO junior_access_requests(club_id,new_club_name,full_name,email,phone,club_role,notes)
		VALUES(NULLIF($1,0),$2,$3,$4,$5,$6,$7)
		ON CONFLICT (email, COALESCE(club_id,0), lower(BTRIM(new_club_name))) WHERE status='pending'
		DO UPDATE SET new_club_name=EXCLUDED.new_club_name,full_name=EXCLUDED.full_name,
			phone=COALESCE(NULLIF(EXCLUDED.phone,''),junior_access_requests.phone),
			club_role=COALESCE(NULLIF(EXCLUDED.club_role,''),junior_access_requests.club_role),
			notes=COALESCE(NULLIF(EXCLUDED.notes,''),junior_access_requests.notes),updated_at=now()
		RETURNING id`, in.ClubID, in.NewClubName, in.FullName, in.Email, in.Phone, in.ClubRole, in.Notes).Scan(&requestID); err != nil {
		return err
	}
	if err = Audit(ctx, tx, Principal{}, in.ClubID, "access_request", requestID, "requested", map[string]any{"email": in.Email, "new_club_name": in.NewClubName}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func authorizeAccessRequestStaff(ctx context.Context, q DBTX, p Principal, write bool) error {
	if p.AdminID <= 0 || p.ReadOnly {
		return ErrForbidden
	}
	return Authorize(ctx, q, p, 0, write)
}

// CountPendingAccessRequests is shown on Junior Home.
func (s *Service) CountPendingAccessRequests(ctx context.Context, p Principal) (int64, error) {
	if err := authorizeAccessRequestStaff(ctx, s.DB, p, false); err != nil {
		return 0, err
	}
	var count int64
	err := s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM junior_access_requests WHERE status='pending'`).Scan(&count)
	return count, err
}

// ListAccessRequests returns pending requests (oldest first) when pending is
// true, otherwise the 50 most recently decided requests.
func (s *Service) ListAccessRequests(ctx context.Context, p Principal, pending bool) ([]AccessRequest, error) {
	if err := authorizeAccessRequestStaff(ctx, s.DB, p, false); err != nil {
		return nil, err
	}
	where, order := `r.status='pending'`, `r.created_at ASC, r.id ASC`
	if !pending {
		where, order = `r.status<>'pending'`, `r.decided_at DESC, r.id DESC LIMIT 50`
	}
	rows, err := s.DB.Query(ctx, `SELECT r.id,COALESCE(r.club_id,0),COALESCE(c.name,''),r.new_club_name,r.full_name,r.email,r.phone,r.club_role,r.notes,r.status,
		COALESCE(r.resolved_club_id,0),COALESCE(rc.name,''),COALESCE(a.username,''),r.decision_note,r.created_at,r.decided_at,
		r.club_id IS NOT NULL AND EXISTS(SELECT 1 FROM junior_memberships m WHERE m.club_id=r.club_id AND m.revoked_at IS NULL),
		r.club_id IS NOT NULL AND EXISTS(SELECT 1 FROM junior_access_tokens t WHERE t.club_id=r.club_id AND t.purpose='invite' AND t.consumed_at IS NULL AND t.revoked_at IS NULL AND t.expires_at>now()),
		r.club_id IS NOT NULL AND EXISTS(SELECT 1 FROM junior_contacts jc JOIN junior_contact_roles jr ON jr.contact_id=jc.id AND jr.club_id=jc.club_id
			WHERE jc.club_id=r.club_id AND NOT jc.archived AND lower(btrim(jc.email))=r.email AND jr.role='junior_lead'
			  AND jr.starts_on<=CURRENT_DATE AND (jr.ends_on IS NULL OR jr.ends_on>=CURRENT_DATE))
		FROM junior_access_requests r
		LEFT JOIN clubs c ON c.id=r.club_id
		LEFT JOIN clubs rc ON rc.id=r.resolved_club_id
		LEFT JOIN admin_users a ON a.id=r.decided_by_admin_id
		WHERE `+where+` ORDER BY `+order)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []AccessRequest{}
	for rows.Next() {
		var item AccessRequest
		if err := rows.Scan(&item.ID, &item.ClubID, &item.ClubName, &item.NewClubName, &item.FullName, &item.Email, &item.Phone, &item.ClubRole, &item.Notes, &item.Status,
			&item.ResolvedClubID, &item.ResolvedClubName, &item.DecidedBy, &item.DecisionNote, &item.CreatedAt, &item.DecidedAt, &item.ClubHasLead, &item.ClubHasInvite, &item.LeadContactMatch); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

// ApproveAccessRequest invites the requester as their club's Junior Lead. For a
// new club it first creates the club record, unless staff link the request to
// an existing club (linkClubID). The invitation assigns the season's
// registration form, so the club lands on it as soon as they accept.
func (s *Service) ApproveAccessRequest(ctx context.Context, p Principal, requestID int64, linkClubID int32) (int32, error) {
	if err := authorizeAccessRequestStaff(ctx, s.DB, p, false); err != nil {
		return 0, err
	}
	if err := s.accessDeliveryReady(); err != nil {
		return 0, err
	}
	// Read first (unlocked) so the club can be locked before the request, the
	// same order the public automatic path uses.
	var clubID int32
	var newClubName string
	if err := s.DB.QueryRow(ctx, `SELECT COALESCE(club_id,0),new_club_name FROM junior_access_requests WHERE id=$1`, requestID).Scan(&clubID, &newClubName); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrNotFound
		}
		return 0, err
	}
	if clubID == 0 && linkClubID > 0 {
		clubID = linkClubID
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if err = authorizeAccessRequestStaff(ctx, tx, p, true); err != nil {
		return 0, err
	}
	if clubID > 0 {
		var locked int32
		if err = tx.QueryRow(ctx, `SELECT id FROM clubs WHERE id=$1 FOR UPDATE`, clubID).Scan(&locked); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, fmt.Errorf("%w: choose an existing club from the list", ErrValidation)
			}
			return 0, err
		}
	}
	var status, email string
	if err = tx.QueryRow(ctx, `SELECT status,email FROM junior_access_requests WHERE id=$1 FOR UPDATE`, requestID).Scan(&status, &email); err != nil {
		return 0, err
	}
	if status != "pending" {
		return 0, fmt.Errorf("%w: this request has already been dealt with", ErrConflict)
	}
	if clubID == 0 {
		clubID, err = createClubForAccessRequestTx(ctx, tx, p, requestID, newClubName)
		if err != nil {
			return 0, err
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE junior_access_requests SET status='approved',resolved_club_id=$2,decided_by_admin_id=$3,decided_at=now(),updated_at=now() WHERE id=$1`, requestID, clubID, p.AdminID); err != nil {
		return 0, err
	}
	tokenID, raw, err := inviteLeadTx(ctx, tx, p, clubID, email, requestID)
	if err != nil {
		return 0, err
	}
	if err = Audit(ctx, tx, p, clubID, "access_request", requestID, "approved", map[string]any{"email": email, "new_club_name": newClubName}); err != nil {
		return 0, err
	}
	if err = tx.Commit(ctx); err != nil {
		return 0, err
	}
	return clubID, s.deliverAccess(ctx, tokenID, email, "GMCL Junior Lead invitation", raw, clubID)
}

// createClubForAccessRequestTx adds a club that is new to GMCL. If a club with
// the same name was added meanwhile, that club is reused instead.
func createClubForAccessRequestTx(ctx context.Context, tx pgx.Tx, p Principal, requestID int64, name string) (int32, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, fmt.Errorf("%w: this request has no club name", ErrValidation)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "junior-new-club:"+strings.ToLower(name)); err != nil {
		return 0, err
	}
	var clubID int32
	err := tx.QueryRow(ctx, `SELECT id FROM clubs WHERE lower(btrim(name))=lower(btrim($1)) ORDER BY id LIMIT 1 FOR UPDATE`, name).Scan(&clubID)
	if err == nil {
		return clubID, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	if err = tx.QueryRow(ctx, `INSERT INTO clubs(name) VALUES($1) RETURNING id`, name).Scan(&clubID); err != nil {
		return 0, recordsError(err)
	}
	if err = Audit(ctx, tx, p, clubID, "club", int64(clubID), "club_saved", map[string]any{"name": name, "source": fmt.Sprintf("Junior access request %d", requestID)}); err != nil {
		return 0, err
	}
	return clubID, nil
}

// DeclineAccessRequest closes a request without sending anything.
func (s *Service) DeclineAccessRequest(ctx context.Context, p Principal, requestID int64, note string) error {
	note = strings.TrimSpace(note)
	if len(note) > 1000 {
		return fmt.Errorf("%w: keep the note to at most 1000 characters", ErrValidation)
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = authorizeAccessRequestStaff(ctx, tx, p, true); err != nil {
		return err
	}
	var clubID int32
	err = tx.QueryRow(ctx, `UPDATE junior_access_requests SET status='declined',decided_by_admin_id=$2,decided_at=now(),decision_note=$3,updated_at=now() WHERE id=$1 AND status='pending' RETURNING COALESCE(club_id,0)`, requestID, p.AdminID, note).Scan(&clubID)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: this request has already been dealt with", ErrConflict)
	}
	if err != nil {
		return err
	}
	if err = Audit(ctx, tx, p, clubID, "access_request", requestID, "declined", map[string]any{"note": note}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
