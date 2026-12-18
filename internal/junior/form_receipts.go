package junior

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// SendSubmissionReceipt emails the person who submitted an official form a
// short confirmation that the league has received it. It is best-effort: the
// submission is already saved, so a missing or failing mail transport is only
// recorded in the audit log and never undoes the submission. A receipt is sent
// at most once per submission, so pressing Submit again on an identical
// response does not send a second email.
func (s *Service) SendSubmissionReceipt(ctx context.Context, p Principal, assignmentID, submissionID int64) error {
	if p.AdminID > 0 || p.ReadOnly || p.AccountID < 1 || submissionID < 1 {
		return ErrForbidden
	}
	var to, clubName, title, status string
	var clubID int32
	var revision int
	var submittedBy int64
	var submittedAt time.Time
	err := s.DB.QueryRow(ctx, `SELECT acc.email,c.name,v.title,a.status,a.club_id,sub.revision,sub.submitted_by_account_id,sub.submitted_at
 FROM junior_form_submissions sub
 JOIN junior_form_assignments a ON a.id=sub.assignment_id
 JOIN junior_form_versions v ON v.id=a.version_id
 JOIN clubs c ON c.id=a.club_id
 JOIN junior_accounts acc ON acc.id=sub.submitted_by_account_id
 WHERE sub.id=$1 AND sub.assignment_id=$2`, submissionID, assignmentID).Scan(&to, &clubName, &title, &status, &clubID, &revision, &submittedBy, &submittedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if submittedBy != p.AccountID {
		return ErrForbidden
	}
	var alreadySent bool
	if err = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM junior_events WHERE entity_type='form_submission' AND entity_id=$1 AND action='receipt_sent')`, submissionID).Scan(&alreadySent); err != nil {
		return err
	}
	if alreadySent {
		return nil
	}

	london, locErr := time.LoadLocation("Europe/London")
	if locErr != nil {
		london = time.UTC
	}
	nextStep := "No further action is needed."
	if status == "submitted" {
		nextStep = "The league will now review it. If anything needs changing, the form will be returned to you with a note and you will be able to edit and resubmit it."
	}
	link := ""
	if base, e := accessBaseURL(); e == nil {
		link = fmt.Sprintf("\nYou can view your answers and receipt at any time here:\n%s/junior/forms/%d\n", base, assignmentID)
	}
	subject := "Received: " + title
	body := fmt.Sprintf("GMCL junior portal — %s\n\nThank you. We have received your club's response to \"%s\".\n\nReceipt: submission %d\nSubmitted: %s\n\n%s\n%s\nThis is an automatic confirmation. Please do not reply to this email; contact the league using the details in your portal if you have a question.\n", clubName, title, revision, submittedAt.In(london).Format("2 Jan 2006 15:04 MST"), nextStep, link)

	mailer := s.AccessMailer
	if mailer == nil {
		mailer = strictAccessMailer
	}
	sendErr := mailer(ctx, to, subject, body)
	action := "receipt_sent"
	if sendErr != nil {
		action = "receipt_failed"
	}
	// Record the outcome even if the request was cancelled mid-send. The SMTP
	// error text itself is not stored.
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), accessDeliveryRecordTimeout)
	defer cancel()
	if err = Audit(recordCtx, s.DB, p, clubID, "form_submission", submissionID, action, map[string]any{"assignment_id": assignmentID}); err != nil {
		return err
	}
	if sendErr != nil {
		return ErrTransportUnavailable
	}
	return nil
}
