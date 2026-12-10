-- Self-service Junior Lead access requests.
-- A club volunteer can ask for portal access from the public register page,
-- for an existing club or for a club that is new to GMCL junior cricket.
-- Requests from an email already recorded as the club's current Junior Lead
-- contact are invited automatically (the link only goes to that mailbox);
-- every other request waits for one-click staff approval.
CREATE TABLE junior_access_requests (
    id BIGSERIAL PRIMARY KEY,
    club_id INTEGER REFERENCES clubs(id) ON DELETE RESTRICT,
    new_club_name TEXT NOT NULL DEFAULT '',
    full_name TEXT NOT NULL CHECK (BTRIM(full_name) <> '' AND length(full_name) <= 200),
    email TEXT NOT NULL CHECK (email = lower(btrim(email)) AND length(email) BETWEEN 3 AND 254),
    phone TEXT NOT NULL DEFAULT '' CHECK (length(phone) <= 80),
    club_role TEXT NOT NULL DEFAULT '' CHECK (length(club_role) <= 120),
    notes TEXT NOT NULL DEFAULT '' CHECK (length(notes) <= 1000),
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','approved','auto_approved','declined')),
    resolved_club_id INTEGER REFERENCES clubs(id) ON DELETE RESTRICT,
    decided_by_admin_id INTEGER REFERENCES admin_users(id) ON DELETE RESTRICT,
    decided_at TIMESTAMPTZ,
    decision_note TEXT NOT NULL DEFAULT '' CHECK (length(decision_note) <= 1000),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- Exactly one of: an existing club, or the name of a new club.
    CHECK ((club_id IS NULL) <> (BTRIM(new_club_name) = '')),
    CHECK (length(new_club_name) <= 200),
    CHECK ((status = 'pending') = (decided_at IS NULL)),
    CHECK (status NOT IN ('approved','auto_approved') OR resolved_club_id IS NOT NULL)
);
CREATE INDEX junior_access_requests_queue ON junior_access_requests(status, created_at DESC);
-- Re-submitting the same request updates the pending row instead of piling up duplicates.
CREATE UNIQUE INDEX junior_access_requests_one_pending
    ON junior_access_requests(email, COALESCE(club_id, 0), lower(BTRIM(new_club_name)))
    WHERE status = 'pending';

-- An invitation is created either by a member of staff or from an access
-- request (automatic or approved). Replace the original invite/login check so
-- an automatic invitation can carry its request instead of a staff id.
ALTER TABLE junior_access_tokens ADD COLUMN access_request_id BIGINT REFERENCES junior_access_requests(id) ON DELETE RESTRICT;
DO $$
DECLARE
    constraint_name TEXT;
BEGIN
    SELECT conname INTO constraint_name
    FROM pg_constraint
    WHERE conrelid = 'junior_access_tokens'::regclass
      AND contype = 'c'
      AND pg_get_constraintdef(oid) LIKE '%created_by_admin_id IS NOT NULL%';
    IF constraint_name IS NULL THEN
        RAISE EXCEPTION 'junior_access_tokens invite/login check constraint not found';
    END IF;
    EXECUTE format('ALTER TABLE junior_access_tokens DROP CONSTRAINT %I', constraint_name);
END $$;
ALTER TABLE junior_access_tokens ADD CONSTRAINT junior_access_tokens_origin_check CHECK (
    (purpose = 'invite' AND membership_id IS NULL AND (created_by_admin_id IS NOT NULL OR access_request_id IS NOT NULL))
 OR (purpose = 'login' AND membership_id IS NOT NULL AND expected_membership_id IS NULL AND access_request_id IS NULL)
);
