-- Designate at most one official registration/onboarding form per junior season
-- and retain an immutable snapshot of approved club registration syncs.
ALTER TABLE junior_forms ADD COLUMN is_onboarding BOOLEAN NOT NULL DEFAULT false;
CREATE UNIQUE INDEX junior_forms_one_onboarding_per_season
 ON junior_forms(season_id) WHERE is_onboarding;

CREATE TABLE junior_registration_approvals (
 submission_id BIGINT PRIMARY KEY,
 assignment_id BIGINT NOT NULL,
 preview_hash TEXT NOT NULL,
 summary JSONB NOT NULL,
 approved_by_admin_id INTEGER NOT NULL REFERENCES admin_users(id),
 approved_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 FOREIGN KEY(submission_id,assignment_id) REFERENCES junior_form_submissions(id,assignment_id)
);
CREATE TRIGGER junior_registration_approval_immutable BEFORE UPDATE OR DELETE ON junior_registration_approvals
 FOR EACH ROW EXECUTE FUNCTION junior_form_immutable();
