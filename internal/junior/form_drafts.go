package junior

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type FormBuilderDraft struct {
	ID               int64
	SeasonID         int64
	FormID           int64
	BaseVersionID    int64
	Season           string
	Title            string
	Description      string
	DueDate          string
	RequiresReview   bool
	IsOnboarding     bool
	Fields           []FormField
	ClubIDs          []int32
	UpdatedByAdminID int32
	UpdatedByName    string
	UpdatedAt        time.Time
}

func validateFormBuilderDraft(d *FormBuilderDraft) error {
	d.Title = strings.TrimSpace(d.Title)
	d.Description = strings.ReplaceAll(d.Description, "\r\n", "\n")
	d.DueDate = strings.TrimSpace(d.DueDate)
	if d.SeasonID < 1 {
		return fmt.Errorf("%w: choose a junior season", ErrValidation)
	}
	if len(d.Title) > 200 || strings.ContainsAny(d.Title, "\x00\r\n") {
		return fmt.Errorf("%w: draft title must be 200 characters or fewer", ErrValidation)
	}
	if FormTextLength(d.Description) > MaxFormTextLength || strings.ContainsRune(d.Description, 0) {
		return fmt.Errorf("%w: draft instructions must be %d characters or fewer", ErrValidation, MaxFormTextLength)
	}
	if d.DueDate != "" {
		if _, err := time.Parse("2006-01-02", d.DueDate); err != nil {
			return fmt.Errorf("%w: enter a valid calendar deadline or leave it blank for now", ErrValidation)
		}
	}
	if len(d.Fields) > MaxFormFields {
		return fmt.Errorf("%w: add up to %d questions and section headings", ErrValidation, MaxFormFields)
	}
	for i := range d.Fields {
		f := &d.Fields[i]
		f.Label = strings.TrimSpace(f.Label)
		f.Description = strings.ReplaceAll(f.Description, "\r\n", "\n")
		if len(f.Label) > 160 || strings.ContainsAny(f.Label, "\x00\r\n") {
			return fmt.Errorf("%w: each draft question label must be 160 characters or fewer", ErrValidation)
		}
		if FormTextLength(f.Description) > MaxFormTextLength || strings.ContainsRune(f.Description, 0) {
			return fmt.Errorf("%w: the More information text for item %d must be %d characters or fewer", ErrValidation, i+1, MaxFormTextLength)
		}
		if len(f.Options) > 30 {
			return fmt.Errorf("%w: choice fields support up to 30 choices", ErrValidation)
		}
		for _, opt := range f.Options {
			if len(opt) > 160 || strings.ContainsRune(opt, 0) {
				return fmt.Errorf("%w: each choice must be 160 characters or fewer", ErrValidation)
			}
		}
	}
	if len(d.ClubIDs) > 1000 {
		return fmt.Errorf("%w: too many selected clubs", ErrValidation)
	}
	if d.Fields == nil {
		d.Fields = []FormField{}
	}
	if d.ClubIDs == nil {
		d.ClubIDs = []int32{}
	}
	return nil
}

func (s *Service) ListFormBuilderDrafts(ctx context.Context, p Principal, seasonID int64) ([]FormBuilderDraft, error) {
	if p.AdminID < 1 || p.ReadOnly {
		return nil, ErrForbidden
	}
	if err := Authorize(ctx, s.DB, p, 0, false); err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT d.id,d.season_id,COALESCE(d.form_id,0),d.base_version_id,s.name,d.title,d.description,d.due_date,
 d.requires_review,d.is_onboarding,d.fields,d.club_ids,d.updated_by_admin_id,
 COALESCE(NULLIF(btrim(u.username),''),NULLIF(btrim(u.email),''),'Admin #'||u.id::text),d.updated_at
 FROM junior_form_builder_drafts d
 JOIN junior_seasons s ON s.id=d.season_id
 JOIN admin_users u ON u.id=d.updated_by_admin_id
 WHERE ($1::bigint=0 OR d.season_id=$1)
 ORDER BY d.updated_at DESC,d.id DESC`, seasonID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FormBuilderDraft{}
	for rows.Next() {
		var d FormBuilderDraft
		var rawFields, rawClubs []byte
		if err = rows.Scan(&d.ID, &d.SeasonID, &d.FormID, &d.BaseVersionID, &d.Season, &d.Title, &d.Description, &d.DueDate, &d.RequiresReview, &d.IsOnboarding, &rawFields, &rawClubs, &d.UpdatedByAdminID, &d.UpdatedByName, &d.UpdatedAt); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(rawFields, &d.Fields); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(rawClubs, &d.ClubIDs); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Service) GetFormBuilderDraft(ctx context.Context, p Principal, draftID int64) (FormBuilderDraft, error) {
	var d FormBuilderDraft
	if p.AdminID < 1 || p.ReadOnly {
		return d, ErrForbidden
	}
	if err := Authorize(ctx, s.DB, p, 0, false); err != nil {
		return d, err
	}
	if draftID < 1 {
		return d, ErrNotFound
	}
	var rawFields, rawClubs []byte
	err := s.DB.QueryRow(ctx, `SELECT d.id,d.season_id,COALESCE(d.form_id,0),d.base_version_id,s.name,d.title,d.description,d.due_date,
 d.requires_review,d.is_onboarding,d.fields,d.club_ids,d.updated_by_admin_id,
 COALESCE(NULLIF(btrim(u.username),''),NULLIF(btrim(u.email),''),'Admin #'||u.id::text),d.updated_at
 FROM junior_form_builder_drafts d
 JOIN junior_seasons s ON s.id=d.season_id
 JOIN admin_users u ON u.id=d.updated_by_admin_id
 WHERE d.id=$1`, draftID).Scan(&d.ID, &d.SeasonID, &d.FormID, &d.BaseVersionID, &d.Season, &d.Title, &d.Description, &d.DueDate, &d.RequiresReview, &d.IsOnboarding, &rawFields, &rawClubs, &d.UpdatedByAdminID, &d.UpdatedByName, &d.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, ErrNotFound
	}
	if err != nil {
		return d, err
	}
	if err = json.Unmarshal(rawFields, &d.Fields); err != nil {
		return d, err
	}
	if err = json.Unmarshal(rawClubs, &d.ClubIDs); err != nil {
		return d, err
	}
	return d, nil
}

func (s *Service) SaveFormBuilderDraft(ctx context.Context, p Principal, d FormBuilderDraft) (int64, error) {
	if p.AdminID < 1 || p.ReadOnly {
		return 0, ErrForbidden
	}
	if err := validateFormBuilderDraft(&d); err != nil {
		return 0, err
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if err = Authorize(ctx, tx, p, 0, true); err != nil {
		return 0, err
	}
	var seasonOpen bool
	if err = tx.QueryRow(ctx, `SELECT state='open' FROM junior_seasons WHERE id=$1 FOR SHARE`, d.SeasonID).Scan(&seasonOpen); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrNotFound
		}
		return 0, err
	}
	if !seasonOpen {
		return 0, fmt.Errorf("%w: this junior season is closed", ErrValidation)
	}
	if d.FormID > 0 {
		var formSeason int64
		if err = tx.QueryRow(ctx, `SELECT season_id FROM junior_forms WHERE id=$1`, d.FormID).Scan(&formSeason); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, ErrNotFound
			}
			return 0, err
		}
		if formSeason != d.SeasonID {
			return 0, ErrConflict
		}
	}
	rawFields, err := json.Marshal(d.Fields)
	if err != nil {
		return 0, err
	}
	rawClubs, err := json.Marshal(d.ClubIDs)
	if err != nil {
		return 0, err
	}
	var formIDArg any
	if d.FormID > 0 {
		formIDArg = d.FormID
	}
	if d.ID > 0 {
		err = tx.QueryRow(ctx, `UPDATE junior_form_builder_drafts
 SET season_id=$2,form_id=$3,base_version_id=$4,title=$5,description=$6,due_date=$7,
 requires_review=$8,is_onboarding=$9,fields=$10::jsonb,club_ids=$11::jsonb,
 updated_by_admin_id=$12,updated_at=now()
 WHERE id=$1 RETURNING id`, d.ID, d.SeasonID, formIDArg, d.BaseVersionID, d.Title, d.Description, d.DueDate, d.RequiresReview, d.IsOnboarding, string(rawFields), string(rawClubs), p.AdminID).Scan(&d.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrNotFound
		}
	} else {
		err = tx.QueryRow(ctx, `INSERT INTO junior_form_builder_drafts(season_id,form_id,base_version_id,title,description,due_date,requires_review,is_onboarding,fields,club_ids,updated_by_admin_id)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10::jsonb,$11) RETURNING id`, d.SeasonID, formIDArg, d.BaseVersionID, d.Title, d.Description, d.DueDate, d.RequiresReview, d.IsOnboarding, string(rawFields), string(rawClubs), p.AdminID).Scan(&d.ID)
	}
	if err != nil {
		return 0, err
	}
	if err = Audit(ctx, tx, p, 0, "form_builder_draft", d.ID, "form_builder_draft_saved", map[string]any{"season_id": d.SeasonID, "form_id": d.FormID, "title": d.Title, "fields": len(d.Fields)}); err != nil {
		return 0, err
	}
	return d.ID, tx.Commit(ctx)
}

func (s *Service) DeleteFormBuilderDraft(ctx context.Context, p Principal, draftID int64) error {
	if p.AdminID < 1 || p.ReadOnly {
		return ErrForbidden
	}
	if draftID < 1 {
		return ErrNotFound
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = Authorize(ctx, tx, p, 0, true); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM junior_form_builder_drafts WHERE id=$1`, draftID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if err = Audit(ctx, tx, p, 0, "form_builder_draft", draftID, "form_builder_draft_deleted", map[string]any{}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
