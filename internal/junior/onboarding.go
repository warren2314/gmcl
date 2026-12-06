package junior

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

const (
	MaxRegistrationContacts = 15
	MaxRegistrationGrounds  = 5
)

type OnboardingFormInfo struct {
	FormID    int64
	VersionID int64
	SeasonID  int64
	Season    string
	Title     string
}

// OnboardingState captures a club's registration status for the active open season.
// GateActive blocks the rest of the club portal until submission; TeamsLocked stays
// active until league staff approve and complete the registration.
type OnboardingState struct {
	HasForm      bool
	SeasonID     int64
	SeasonName   string
	FormID       int64
	FormTitle    string
	AssignmentID int64
	SubmissionID int64
	Status       string
	ReviewReason string
}

func (o OnboardingState) GateActive() bool {
	return o.HasForm && o.AssignmentID > 0 && (o.Status == "assigned" || o.Status == "returned")
}

func (o OnboardingState) AwaitingReview() bool {
	return o.HasForm && o.AssignmentID > 0 && o.Status == "submitted"
}

func (o OnboardingState) TeamsLocked() bool {
	return o.GateActive() || o.AwaitingReview()
}

type RegistrationContactEntry struct {
	FullName string `json:"full_name"`
	Email    string `json:"email,omitempty"`
	Phone    string `json:"phone,omitempty"`
	Role     string `json:"role"`
	AgeGroup string `json:"age_group,omitempty"`
}

type RegistrationGroundEntry struct {
	Name        string `json:"name"`
	Address     string `json:"address"`
	Postcode    string `json:"postcode"`
	LayoutNotes string `json:"layout_notes,omitempty"`
}

type RegistrationGroundDecision struct {
	Save           bool           `json:"save"`
	RulesConfirmed bool           `json:"rules_confirmed"`
	Layouts        []GroundLayout `json:"layouts,omitempty"`
}

type RegistrationContactPlan struct {
	RegistrationContactEntry
	ContactID int64  `json:"contact_id,omitempty"`
	Effect    string `json:"effect"`
}

type RegistrationGroundPlan struct {
	RegistrationGroundEntry
	GroundID       int64          `json:"ground_id,omitempty"`
	Save           bool           `json:"save"`
	RulesConfirmed bool           `json:"rules_confirmed,omitempty"`
	Layouts        []GroundLayout `json:"layouts,omitempty"`
	Effect         string         `json:"effect"`
}

type RegistrationPlan struct {
	AssignmentID        int64                     `json:"assignment_id"`
	SubmissionID        int64                     `json:"submission_id"`
	SeasonID            int64                     `json:"season_id"`
	ClubID              int32                     `json:"club_id"`
	ActivateClub        bool                      `json:"activate_club"`
	ParticipationEffect string                    `json:"participation_effect"`
	Contacts            []RegistrationContactPlan `json:"contacts,omitempty"`
	Grounds             []RegistrationGroundPlan  `json:"grounds,omitempty"`
	Teams               []TeamEntryChoice         `json:"teams,omitempty"`
	Hash                string                    `json:"hash,omitempty"`
}

type RegistrationApprovalInput struct {
	Competitions    []int64
	GroundDecisions []RegistrationGroundDecision
}

type RegistrationRecord struct {
	Assignment *FormAssignment
	Approval   *RegistrationPlan
	ApprovedAt *time.Time
}

func HasClubContacts(fields []FormField) bool {
	for _, f := range fields {
		if f.Type == "club_contacts" {
			return true
		}
	}
	return false
}

func HasClubGrounds(fields []FormField) bool {
	for _, f := range fields {
		if f.Type == "club_grounds" {
			return true
		}
	}
	return false
}

func RequiresRegistrationApproval(a FormAssignment) bool {
	return a.IsOnboarding || HasClubContacts(a.Fields) || HasClubGrounds(a.Fields)
}

func ParseRegistrationContacts(raw string, required bool) ([]RegistrationContactEntry, error) {
	entries := []RegistrationContactEntry{}
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &entries); err != nil {
			return nil, fixtureValidation("check the club contact rows")
		}
	}
	if len(entries) > MaxRegistrationContacts || (required && len(entries) == 0) {
		return nil, fixtureValidation(fmt.Sprintf("enter between one and %d club contacts", MaxRegistrationContacts))
	}
	seen := map[string]bool{}
	for i := range entries {
		e := &entries[i]
		e.FullName = strings.TrimSpace(e.FullName)
		e.Email = strings.TrimSpace(e.Email)
		e.Phone = strings.TrimSpace(e.Phone)
		e.Role = strings.TrimSpace(e.Role)
		e.AgeGroup = strings.ToUpper(strings.TrimSpace(e.AgeGroup))
		if e.Role == "" {
			return nil, fixtureValidation("choose a role for each club contact")
		}
		tmp := ContactInput{
			FullName: e.FullName,
			Email:    e.Email,
			Phone:    e.Phone,
			Role:     e.Role,
			AgeGroup: e.AgeGroup,
			StartsOn: time.Now(),
		}
		if err := validateRecordContact(&tmp); err != nil {
			return nil, err
		}
		e.FullName = tmp.FullName
		e.Email = tmp.Email
		e.Phone = tmp.Phone
		idPart := strings.ToLower(e.Email)
		if idPart == "" {
			idPart = strings.ToLower(strings.Join(strings.Fields(e.FullName), " "))
		}
		key := idPart + "|" + e.Role + "|" + e.AgeGroup
		if seen[key] {
			return nil, fixtureValidation("the same club contact and role appears more than once")
		}
		seen[key] = true
	}
	return entries, nil
}

func ParseRegistrationGrounds(raw string, required bool) ([]RegistrationGroundEntry, error) {
	entries := []RegistrationGroundEntry{}
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &entries); err != nil {
			return nil, fixtureValidation("check the home ground rows")
		}
	}
	if len(entries) > MaxRegistrationGrounds || (required && len(entries) == 0) {
		return nil, fixtureValidation(fmt.Sprintf("enter between one and %d home grounds", MaxRegistrationGrounds))
	}
	seen := map[string]bool{}
	for i := range entries {
		e := &entries[i]
		e.Name = strings.TrimSpace(e.Name)
		e.Address = strings.Join(strings.Fields(e.Address), " ")
		e.LayoutNotes = strings.TrimSpace(e.LayoutNotes)
		p := strings.ToUpper(strings.Join(strings.Fields(e.Postcode), ""))
		if !groundPostcode.MatchString(p) {
			return nil, fixtureValidation("enter a UK-format postcode for each home ground")
		}
		e.Postcode = p[:len(p)-3] + " " + p[len(p)-3:]
		if e.Name == "" || len(e.Name) > 200 || e.Address == "" || len(e.Address) > 500 || len(e.LayoutNotes) > 500 || strings.IndexFunc(e.Name+e.Address+e.LayoutNotes, unicode.IsControl) >= 0 {
			return nil, fixtureValidation("enter a ground name, address, valid postcode and short layout notes")
		}
		key := strings.ToLower(e.Address) + "|" + e.Postcode
		if seen[key] {
			return nil, fixtureValidation("the same ground address and postcode appears more than once")
		}
		seen[key] = true
	}
	return entries, nil
}

func AssignmentRegistrationContacts(a FormAssignment) ([]RegistrationContactEntry, bool, error) {
	for _, f := range a.Fields {
		if f.Type == "club_contacts" {
			items, err := ParseRegistrationContacts(a.SubmittedValues[f.Key], f.Required)
			return items, true, err
		}
	}
	return nil, false, nil
}

func AssignmentRegistrationGrounds(a FormAssignment) ([]RegistrationGroundEntry, bool, error) {
	for _, f := range a.Fields {
		if f.Type == "club_grounds" {
			items, err := ParseRegistrationGrounds(a.SubmittedValues[f.Key], f.Required)
			return items, true, err
		}
	}
	return nil, false, nil
}

// ActiveOnboardingForm returns the designated onboarding/registration form for the
// latest open junior season, if one has been published.
func (s *Service) ActiveOnboardingForm(ctx context.Context, p Principal) (*OnboardingFormInfo, error) {
	if p.AdminID <= 0 || p.ReadOnly {
		return nil, ErrForbidden
	}
	if err := Authorize(ctx, s.DB, p, 0, false); err != nil {
		return nil, err
	}
	return activeOnboardingForm(ctx, s.DB, 0)
}

func activeOnboardingForm(ctx context.Context, q DBTX, seasonID int64) (*OnboardingFormInfo, error) {
	var info OnboardingFormInfo
	err := q.QueryRow(ctx, `SELECT f.id,f.current_version_id,s.id,s.name,v.title
 FROM junior_forms f
 JOIN junior_seasons s ON s.id=f.season_id
 JOIN junior_form_versions v ON v.id=f.current_version_id
 WHERE f.is_onboarding AND f.current_version_id IS NOT NULL
 AND (($1::bigint=0 AND s.state='open') OR ($1::bigint>0 AND s.id=$1))
 ORDER BY s.start_date DESC,s.id DESC
 LIMIT 1`, seasonID).Scan(&info.FormID, &info.VersionID, &info.SeasonID, &info.Season, &info.Title)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &info, nil
}

// ensureOnboardingAssignedTx assigns the latest open season's onboarding form to a
// club when invited, unless the club already has a non-superseded assignment for it.
func ensureOnboardingAssignedTx(ctx context.Context, tx pgx.Tx, p Principal, clubID int32) (int64, error) {
	info, err := activeOnboardingForm(ctx, tx, 0)
	if err != nil || info == nil {
		return 0, err
	}
	var existingID int64
	err = tx.QueryRow(ctx, `SELECT id FROM junior_form_assignments WHERE form_id=$1 AND club_id=$2 AND status<>'superseded' ORDER BY id DESC LIMIT 1 FOR UPDATE`, info.FormID, clubID).Scan(&existingID)
	if err == nil {
		return existingID, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	var createdID int64
	err = tx.QueryRow(ctx, `INSERT INTO junior_form_assignments(form_id,version_id,club_id) VALUES($1,$2,$3) ON CONFLICT(version_id,club_id) DO NOTHING RETURNING id`, info.FormID, info.VersionID, clubID).Scan(&createdID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `SELECT id FROM junior_form_assignments WHERE version_id=$1 AND club_id=$2`, info.VersionID, clubID).Scan(&createdID)
		return createdID, err
	}
	if err != nil {
		return 0, err
	}
	if err = Audit(ctx, tx, p, clubID, "form_assignment", createdID, "onboarding_assigned", map[string]any{"form_id": info.FormID, "version_id": info.VersionID, "season_id": info.SeasonID}); err != nil {
		return 0, err
	}
	return createdID, nil
}

func (s *Service) ClubOnboardingState(ctx context.Context, p Principal, clubID int32) (OnboardingState, error) {
	if clubID <= 0 {
		return OnboardingState{}, ErrNotFound
	}
	if err := Authorize(ctx, s.DB, p, clubID, false); err != nil {
		return OnboardingState{}, err
	}
	return clubOnboardingState(ctx, s.DB, clubID)
}

func clubOnboardingState(ctx context.Context, q DBTX, clubID int32) (OnboardingState, error) {
	var state OnboardingState
	err := q.QueryRow(ctx, `SELECT f.season_id,s.name,f.id,v.title,a.id,COALESCE(a.latest_submission_id,0),a.status,
 COALESCE((SELECT r.reason FROM junior_form_reviews r WHERE r.assignment_id=a.id ORDER BY r.id DESC LIMIT 1),'')
 FROM junior_form_assignments a
 JOIN junior_forms f ON f.id=a.form_id
 JOIN junior_seasons s ON s.id=f.season_id
 JOIN junior_form_versions v ON v.id=a.version_id
 WHERE a.club_id=$1 AND f.is_onboarding AND s.state='open' AND a.status<>'superseded'
 ORDER BY s.start_date DESC,s.id DESC,a.id DESC
 LIMIT 1`, clubID).Scan(&state.SeasonID, &state.SeasonName, &state.FormID, &state.FormTitle, &state.AssignmentID, &state.SubmissionID, &state.Status, &state.ReviewReason)
	if errors.Is(err, pgx.ErrNoRows) {
		return OnboardingState{}, nil
	}
	if err != nil {
		return OnboardingState{}, err
	}
	state.HasForm = true
	return state, nil
}

func (s *Service) RegistrationReceipt(ctx context.Context, p Principal, assignmentID int64) (*RegistrationPlan, *time.Time, error) {
	if _, err := s.FormAssignment(ctx, p, assignmentID); err != nil {
		return nil, nil, err
	}
	var raw []byte
	var approvedAt time.Time
	err := s.DB.QueryRow(ctx, `SELECT summary,approved_at FROM junior_registration_approvals WHERE assignment_id=$1 ORDER BY approved_at DESC LIMIT 1`, assignmentID).Scan(&raw, &approvedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var plan RegistrationPlan
	if err = json.Unmarshal(raw, &plan); err != nil {
		return nil, nil, err
	}
	return &plan, &approvedAt, nil
}

func (s *Service) registrationPlan(ctx context.Context, tx pgx.Tx, p Principal, assignmentID, submissionID int64, input RegistrationApprovalInput) (RegistrationPlan, error) {
	plan := RegistrationPlan{AssignmentID: assignmentID, SubmissionID: submissionID}
	if p.AdminID < 1 || p.ReadOnly {
		return plan, ErrForbidden
	}
	var status string
	var isOnboarding bool
	var rawFields, rawValues []byte
	var latest int64
	err := tx.QueryRow(ctx, `SELECT a.club_id,f.season_id,f.is_onboarding,a.status,COALESCE(a.latest_submission_id,0),v.fields,s.values
 FROM junior_form_assignments a
 JOIN junior_forms f ON f.id=a.form_id
 JOIN junior_form_versions v ON v.id=a.version_id
 JOIN junior_form_submissions s ON s.assignment_id=a.id AND s.id=$2
 WHERE a.id=$1 FOR UPDATE OF a`, assignmentID, submissionID).Scan(&plan.ClubID, &plan.SeasonID, &isOnboarding, &status, &latest, &rawFields, &rawValues)
	if errors.Is(err, pgx.ErrNoRows) {
		return plan, ErrNotFound
	}
	if err != nil {
		return plan, err
	}
	if err = Authorize(ctx, tx, p, plan.ClubID, true); err != nil {
		return plan, err
	}
	if status != "submitted" || latest != submissionID {
		return plan, ErrConflict
	}
	if err = lockFormAssignmentSeasonOpen(ctx, tx, assignmentID); err != nil {
		return plan, err
	}
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('junior-team-creation:'||$1::integer::text,0))`, plan.ClubID); err != nil {
		return plan, err
	}
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, fmt.Sprintf("junior-participation:%d:%d", plan.ClubID, plan.SeasonID)); err != nil {
		return plan, err
	}
	var inactive bool
	if err = tx.QueryRow(ctx, `SELECT COALESCE((SELECT inactive FROM junior_club_status WHERE club_id=$1),false)`, plan.ClubID).Scan(&inactive); err != nil {
		return plan, err
	}
	if inactive {
		return plan, fixtureValidation("reactivate this inactive junior club before approving registration")
	}
	var partState string
	err = tx.QueryRow(ctx, `SELECT state FROM junior_club_seasons WHERE club_id=$1 AND season_id=$2`, plan.ClubID, plan.SeasonID).Scan(&partState)
	if errors.Is(err, pgx.ErrNoRows) {
		partState = "not_entered"
	} else if err != nil {
		return plan, err
	}
	if isOnboarding {
		if partState == "active" {
			plan.ParticipationEffect = "Already active for this season"
		} else {
			plan.ActivateClub = true
			plan.ParticipationEffect = "Activate club participation for this season"
		}
	} else if partState != "active" {
		return plan, fixtureValidation("club must have active junior participation")
	} else {
		plan.ParticipationEffect = "Retain active season participation"
	}

	var fields []FormField
	var values map[string]string
	if err = json.Unmarshal(rawFields, &fields); err != nil {
		return plan, err
	}
	if err = json.Unmarshal(rawValues, &values); err != nil {
		return plan, err
	}
	assign := FormAssignment{Fields: fields, SubmittedValues: values, IsOnboarding: isOnboarding}

	// 1. Plan contacts sync.
	contacts, hasContacts, err := AssignmentRegistrationContacts(assign)
	if err != nil {
		return plan, err
	}
	if hasContacts {
		leadCount := 0
		for _, c := range contacts {
			if c.Role == "junior_lead" {
				leadCount++
			}
		}
		if leadCount > 1 {
			return plan, fixtureValidation("only one Junior Lead role can be active per club in a season")
		}
		for _, c := range contacts {
			item := RegistrationContactPlan{RegistrationContactEntry: c, Effect: "Create contact and assign role"}
			var rows pgx.Rows
			if c.Email != "" {
				rows, err = tx.Query(ctx, `SELECT id FROM junior_contacts WHERE club_id=$1 AND NOT archived AND lower(btrim(email))=lower($2) ORDER BY id FOR UPDATE`, plan.ClubID, c.Email)
			} else {
				rows, err = tx.Query(ctx, `SELECT id FROM junior_contacts WHERE club_id=$1 AND NOT archived AND lower(regexp_replace(btrim(full_name),'\s+',' ','g'))=lower(regexp_replace(btrim($2),'\s+',' ','g')) ORDER BY id FOR UPDATE`, plan.ClubID, c.FullName)
			}
			if err != nil {
				return plan, err
			}
			count := 0
			for rows.Next() {
				count++
				if err = rows.Scan(&item.ContactID); err != nil {
					rows.Close()
					return plan, err
				}
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return plan, err
			}
			if count > 1 {
				return plan, fixtureValidation(fmt.Sprintf("ambiguous existing club contact for %q; resolve the club record before approval", c.FullName))
			}
			if item.ContactID > 0 {
				item.Effect = "Reuse existing contact and assign role"
			}
			if c.Role == "junior_lead" {
				var otherLead bool
				err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM junior_contact_roles WHERE club_id=$1 AND season_id=$2 AND role='junior_lead' AND contact_id<>$3 AND (ends_on IS NULL OR ends_on>=(now() AT TIME ZONE 'Europe/London')::date))`, plan.ClubID, plan.SeasonID, item.ContactID).Scan(&otherLead)
				if err != nil {
					return plan, err
				}
				if otherLead {
					return plan, fixtureValidation("another contact already holds the Junior Lead role in this season; end that role on the club profile before approval")
				}
			}
			plan.Contacts = append(plan.Contacts, item)
		}
	}

	// 2. Plan grounds sync.
	grounds, hasGrounds, err := AssignmentRegistrationGrounds(assign)
	if err != nil {
		return plan, err
	}
	if hasGrounds {
		for i, g := range grounds {
			item := RegistrationGroundPlan{RegistrationGroundEntry: g}
			var existingID int64
			var existingName string
			err = tx.QueryRow(ctx, `SELECT id,name FROM junior_grounds WHERE lower(regexp_replace(btrim(address),'\s+',' ','g'))=lower(regexp_replace(btrim($1),'\s+',' ','g')) AND postcode=$2 ORDER BY id LIMIT 1`, g.Address, g.Postcode).Scan(&existingID, &existingName)
			if err == nil {
				item.GroundID = existingID
				item.Save = false
				item.Effect = fmt.Sprintf("Already saved in grounds directory as %s", existingName)
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return plan, err
			} else {
				var dec RegistrationGroundDecision
				if i < len(input.GroundDecisions) {
					dec = input.GroundDecisions[i]
				}
				if dec.Save {
					candidate := Ground{
						Name:           g.Name,
						Address:        g.Address,
						Postcode:       g.Postcode,
						Source:         fmt.Sprintf("Club registration receipt #%d", submissionID),
						Layouts:        dec.Layouts,
						RulesConfirmed: dec.RulesConfirmed,
					}
					if err = validateGround(&candidate); err != nil {
						return plan, err
					}
					item.Save = true
					item.RulesConfirmed = true
					item.Layouts = candidate.Layouts
					item.Effect = "Add to saved grounds directory (" + GroundLayoutsText(candidate.Layouts) + ")"
				} else {
					item.Save = false
					item.Effect = "Keep on registration receipt only (do not add to grounds directory yet)"
				}
			}
			plan.Grounds = append(plan.Grounds, item)
		}
	}

	// 3. Plan teams & league allocations if team_entries field is present.
	if HasTeamEntries(fields) {
		entries, err := AssignmentTeamEntries(assign)
		if err != nil {
			return plan, err
		}
		if len(input.Competitions) != len(entries) {
			return plan, fixtureValidation("choose a league for every submitted team")
		}
		ordered := append([]int64(nil), input.Competitions...)
		sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
		comps := map[int64]Competition{}
		for _, id := range ordered {
			if _, ok := comps[id]; ok {
				continue
			}
			c, e := loadCompetition(ctx, tx, id, true)
			if e != nil {
				return plan, e
			}
			if c.SeasonID != plan.SeasonID {
				return plan, fixtureValidation("league must belong to this form's season")
			}
			comps[id] = c
		}
		for i, entry := range entries {
			c := comps[input.Competitions[i]]
			if c.AgeGroup != entry.AgeGroup {
				return plan, fixtureValidation("league age group must match the submitted team")
			}
			item := TeamEntryChoice{TeamEntry: entry, CompetitionID: c.ID, CompetitionRevision: c.Revision, Competition: c.Name + " · " + c.Division, Effect: "Create team and allocate"}
			rows, e := tx.Query(ctx, `SELECT id,archived FROM junior_teams WHERE club_id=$1 AND lower(regexp_replace(btrim(name),'\s+',' ','g'))=lower($2) ORDER BY id FOR UPDATE`, plan.ClubID, entry.Name)
			if e != nil {
				return plan, e
			}
			count := 0
			archived := false
			for rows.Next() {
				count++
				if e = rows.Scan(&item.TeamID, &archived); e != nil {
					rows.Close()
					return plan, e
				}
			}
			e = rows.Err()
			rows.Close()
			if e != nil {
				return plan, e
			}
			if count > 1 {
				return plan, fixtureValidation("ambiguous existing team names; resolve the club record before approval")
			}
			if archived {
				return plan, fixtureValidation("an existing team is archived; review/reactivate it before approval")
			}
			if item.TeamID > 0 {
				item.Effect = "Reuse existing team and allocate"
				var other bool
				if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM junior_competition_entries e JOIN junior_competitions c ON c.id=e.competition_id WHERE e.team_id=$1 AND e.active AND c.season_id=$2 AND c.age_group=$3 AND c.id<>$4)`, item.TeamID, plan.SeasonID, entry.AgeGroup, c.ID).Scan(&other); err != nil {
					return plan, err
				}
				if other {
					return plan, fixtureValidation("team is already allocated to another league at this age; review its existing entry before approval")
				}
				var exists bool
				if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM junior_competition_entries WHERE team_id=$1 AND competition_id=$2 AND active)`, item.TeamID, c.ID).Scan(&exists); err != nil {
					return plan, err
				}
				if exists {
					item.Effect = "Already entered - retain existing team and entry"
				}
			}
			plan.Teams = append(plan.Teams, item)
		}
	}

	raw, err := json.Marshal(plan)
	if err != nil {
		return plan, err
	}
	sum := sha256.Sum256(raw)
	plan.Hash = hex.EncodeToString(sum[:])
	return plan, nil
}

func (s *Service) PreviewRegistration(ctx context.Context, p Principal, assignmentID, submissionID int64, input RegistrationApprovalInput) (RegistrationPlan, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return RegistrationPlan{}, err
	}
	defer tx.Rollback(ctx)
	return s.registrationPlan(ctx, tx, p, assignmentID, submissionID, input)
}

func (s *Service) ApproveRegistration(ctx context.Context, p Principal, assignmentID, submissionID int64, input RegistrationApprovalInput, hash string) error {
	if p.AdminID < 1 || p.ReadOnly {
		return ErrForbidden
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var club int32
	var latest int64
	if err = tx.QueryRow(ctx, `SELECT club_id,COALESCE(latest_submission_id,0) FROM junior_form_assignments WHERE id=$1 FOR UPDATE`, assignmentID).Scan(&club, &latest); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if err = Authorize(ctx, tx, p, club, true); err != nil {
		return err
	}
	var prior string
	err = tx.QueryRow(ctx, `SELECT preview_hash FROM junior_registration_approvals WHERE assignment_id=$1 AND submission_id=$2`, assignmentID, submissionID).Scan(&prior)
	if err == nil {
		if prior != hash || hash == "" || latest != submissionID {
			return ErrConflict
		}
		return tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}

	// Lock grounds/fixtures if any new ground will be saved.
	for _, dec := range input.GroundDecisions {
		if dec.Save {
			if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('junior-fixtures',0))`); err != nil {
				return err
			}
			break
		}
	}

	plan, err := s.registrationPlan(ctx, tx, p, assignmentID, submissionID, input)
	if err != nil {
		return err
	}
	if hash == "" || plan.Hash != hash {
		return ErrConflict
	}

	// 1. Activate club participation for the season if required.
	if plan.ActivateClub {
		provenance, _ := json.Marshal(map[string]any{"source": "registration_form", "assignment_id": assignmentID, "submission_id": submissionID})
		if _, err = tx.Exec(ctx, `INSERT INTO junior_club_seasons(club_id,season_id,state,provenance) VALUES($1,$2,'active',$3::jsonb) ON CONFLICT(club_id,season_id) DO UPDATE SET state='active',provenance=EXCLUDED.provenance,updated_at=now()`, club, plan.SeasonID, string(provenance)); err != nil {
			return recordsError(err)
		}
	}

	// 2. Sync contacts and roles.
	london, err := time.LoadLocation("Europe/London")
	if err != nil {
		london = time.UTC
	}
	today := time.Now().In(london)
	startDate := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	for i := range plan.Contacts {
		c := &plan.Contacts[i]
		if c.ContactID == 0 {
			err = tx.QueryRow(ctx, `INSERT INTO junior_contacts(club_id,full_name,email,phone,archived) VALUES($1,$2,$3,$4,false) RETURNING id`, club, c.FullName, c.Email, c.Phone).Scan(&c.ContactID)
			if err != nil {
				return recordsError(err)
			}
		} else {
			// Fill blank email/phone without wiping existing details.
			if _, err = tx.Exec(ctx, `UPDATE junior_contacts SET email=CASE WHEN btrim(email)='' THEN $3 ELSE email END, phone=CASE WHEN btrim(phone)='' THEN $4 ELSE phone END, updated_at=now() WHERE id=$1 AND club_id=$2`, c.ContactID, club, c.Email, c.Phone); err != nil {
				return recordsError(err)
			}
		}
		roleIn := ContactInput{
			ID:       c.ContactID,
			ClubID:   club,
			SeasonID: plan.SeasonID,
			FullName: c.FullName,
			Email:    c.Email,
			Phone:    c.Phone,
			Role:     c.Role,
			AgeGroup: c.AgeGroup,
			StartsOn: startDate,
		}
		if _, _, err = recordsAddRole(ctx, tx, roleIn); err != nil {
			return err
		}
	}

	// 3. Sync confirmed grounds into saved grounds directory.
	for i := range plan.Grounds {
		g := &plan.Grounds[i]
		if !g.Save {
			continue
		}
		rawLayouts, err := json.Marshal(g.Layouts)
		if err != nil {
			return err
		}
		source := fmt.Sprintf("Club registration receipt #%d", submissionID)
		if g.LayoutNotes != "" {
			source += " — " + g.LayoutNotes
			if len(source) > 500 {
				source = source[:500]
			}
		}
		err = tx.QueryRow(ctx, `INSERT INTO junior_grounds(name,address,postcode,source,layouts,updated_by_admin_id) VALUES($1,$2,$3,$4,$5::jsonb,$6) RETURNING id`, g.Name, g.Address, g.Postcode, source, string(rawLayouts), p.AdminID).Scan(&g.GroundID)
		if err != nil {
			return recordsError(err)
		}
	}

	// 4. Sync teams and league allocations.
	changedComps := map[int64]bool{}
	for i := range plan.Teams {
		item := &plan.Teams[i]
		if item.TeamID == 0 {
			err = tx.QueryRow(ctx, `INSERT INTO junior_teams(club_id,name) VALUES($1,$2) ON CONFLICT DO NOTHING RETURNING id`, club, item.Name).Scan(&item.TeamID)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrConflict
			}
			if err != nil {
				return err
			}
		}
		tag, e := tx.Exec(ctx, `INSERT INTO junior_competition_entries(competition_id,team_id,active,requested_grade,grading_notes,zone,source_assignment_id,source_submission_id) VALUES($1,$2,true,$3,$4,$5,$6,$7) ON CONFLICT(competition_id,team_id) DO UPDATE SET active=true,requested_grade=EXCLUDED.requested_grade,grading_notes=EXCLUDED.grading_notes,zone=EXCLUDED.zone,source_assignment_id=EXCLUDED.source_assignment_id,source_submission_id=EXCLUDED.source_submission_id`, item.CompetitionID, item.TeamID, item.RequestedGrade, item.GradingNotes, item.Zone, assignmentID, submissionID)
		if e != nil {
			return e
		}
		if tag.RowsAffected() > 0 {
			changedComps[item.CompetitionID] = true
		}
	}
	for compID := range changedComps {
		if _, err = tx.Exec(ctx, `UPDATE junior_competitions SET revision=revision+1 WHERE id=$1`, compID); err != nil {
			return err
		}
	}
	if len(plan.Teams) > 0 {
		rawTeams, err := json.Marshal(plan.Teams)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO junior_team_entry_approvals(submission_id,assignment_id,preview_hash,items,approved_by_admin_id) VALUES($1,$2,$3,$4::jsonb,$5) ON CONFLICT(submission_id) DO NOTHING`, submissionID, assignmentID, hash, string(rawTeams), p.AdminID); err != nil {
			return err
		}
	}

	rawSummary, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO junior_registration_approvals(submission_id,assignment_id,preview_hash,summary,approved_by_admin_id) VALUES($1,$2,$3,$4::jsonb,$5)`, submissionID, assignmentID, hash, string(rawSummary), p.AdminID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO junior_form_reviews(assignment_id,submission_id,action,reason,reviewed_by_admin_id) VALUES($1,$2,'complete','Club registration approved and synced; see approval receipt.',$3)`, assignmentID, submissionID, p.AdminID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE junior_form_assignments SET status='completed' WHERE id=$1`, assignmentID); err != nil {
		return err
	}
	if err = Audit(ctx, tx, p, club, "form_assignment", assignmentID, "registration_approved", plan); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
