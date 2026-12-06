-- Store unpublished junior form builder drafts in PostgreSQL so all authorised
-- junior staff can view, review, and continue editing drafts from any browser.
CREATE TABLE junior_form_builder_drafts (
 id BIGSERIAL PRIMARY KEY,
 season_id BIGINT NOT NULL REFERENCES junior_seasons(id) ON DELETE RESTRICT,
 form_id BIGINT REFERENCES junior_forms(id) ON DELETE RESTRICT,
 base_version_id BIGINT NOT NULL DEFAULT 0,
 title TEXT NOT NULL DEFAULT '' CHECK(length(title)<=200),
 description TEXT NOT NULL DEFAULT '',
 due_date TEXT NOT NULL DEFAULT '' CHECK(length(due_date)<=20),
 requires_review BOOLEAN NOT NULL DEFAULT true,
 is_onboarding BOOLEAN NOT NULL DEFAULT false,
 fields JSONB NOT NULL DEFAULT '[]'::jsonb CHECK(jsonb_typeof(fields)='array'),
 club_ids JSONB NOT NULL DEFAULT '[]'::jsonb CHECK(jsonb_typeof(club_ids)='array'),
 updated_by_admin_id INTEGER NOT NULL REFERENCES admin_users(id),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX junior_form_builder_drafts_season_idx
 ON junior_form_builder_drafts(season_id,updated_at DESC,id DESC);
