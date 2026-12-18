package httpserver

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"cricket-ground-feedback/internal/junior"
	"cricket-ground-feedback/internal/middleware"
	"github.com/go-chi/chi/v5"
)

func juniorPortalTestRequest(t *testing.T, router http.Handler, grant junior.SessionGrant, method, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "https://junior.example.invalid"+path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(&http.Cookie{Name: juniorSessionCookie, Value: grant.Token})
	r.AddCookie(&http.Cookie{Name: middleware.CSRFCookieName, Value: "synthetic-csrf-token"})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	return w
}
func TestJuniorFormsFirstRunHasActionableSeasonSetupPostgres(t *testing.T) {
	ctx, pool := newAdminWorkspaceMigratedDB(t)
	t.Setenv("ADMIN_SESSION_SECRET", "synthetic-junior-first-run-secret")
	t.Setenv("SUPER_ADMIN_EMAILS", "")
	admin, club, _ := seedJuniorAccessAdminClub(t, ctx, pool)
	server := &Server{DB: pool, LondonLoc: juniorLondon()}
	router := chi.NewRouter()
	router.Mount("/admin", server.adminRouter())
	for _, path := range []string{"/admin/juniors/forms", "/admin/juniors/forms/new", "/admin/juniors/forms?status=outstanding", "/admin/juniors/forms?status=overdue", "/admin/juniors/forms?status=review"} {
		page := adminWorkspaceHandlerRequest(t, router, admin, "GET", path, nil)
		assertAdminWorkspaceHandlerHTML(t, page, []string{"Configure the first junior season", `href="/admin/juniors/clubs"`}, []string{"season_id=0", "Create official form"})
	}
	for _, path := range []string{"/admin/juniors/fixtures", "/admin/juniors/concessions", fmt.Sprintf("/admin/juniors/clubs/%d/preview?view=forms", club), fmt.Sprintf("/admin/juniors/clubs/%d/preview?view=fixtures", club), fmt.Sprintf("/admin/juniors/clubs/%d/preview?view=concessions", club)} {
		page := adminWorkspaceHandlerRequest(t, router, admin, "GET", path, nil)
		assertAdminWorkspaceHandlerHTML(t, page, nil, []string{"season_id=0"})
	}
}
func TestJuniorFormHTTPWorkflowPostgres(t *testing.T) {
	ctx, pool := newAdminWorkspaceMigratedDB(t)
	t.Setenv("JUNIOR_PORTAL_ENABLED", "true")
	t.Setenv("JUNIOR_OUTBOUND_EMAIL_ENABLED", "false")
	t.Setenv("ADMIN_SESSION_SECRET", "synthetic-junior-form-test-secret")
	t.Setenv("SUPER_ADMIN_EMAILS", "")
	seed := seedJuniorFixtureProgramme(t, ctx, pool)
	svc := junior.NewService(pool)
	grant := seedJuniorAccess(t, pool, seed.Clubs[0], seed.Admin.AdminID, "form-lead-a@example.invalid")
	type sentReceipt struct{ to, subject, body string }
	var receipts []sentReceipt
	server := &Server{DB: pool, LondonLoc: juniorLondon(), JuniorAccessMailer: func(_ context.Context, to, subject, body string) error {
		receipts = append(receipts, sentReceipt{to, subject, body})
		return nil
	}}
	router := chi.NewRouter()
	router.Mount("/admin", server.adminRouter())
	router.Mount("/junior", server.juniorPortalRouter())
	staffRequest := func(method, path string, values url.Values) *httptest.ResponseRecorder {
		return adminWorkspaceHandlerRequest(t, router, seed.Admin.AdminID, method, path, values)
	}
	builder := staffRequest("GET", fmt.Sprintf("/admin/juniors/forms/new?season_id=%d", seed.SeasonID), nil)
	assertAdminWorkspaceHandlerHTML(t, builder, []string{"Publish official form", "Add question", "Add section", "More information", "Target clubs", "Answer type", "Save draft", "Your draft saves to the server"}, []string{">JSON"})
	values := url.Values{"csrf_token": {"synthetic-csrf-token"}, "action": {"publish"}, "season_id": {strconv.FormatInt(seed.SeasonID, 10)}, "title": {"Synthetic official form"}, "description": {"Synthetic instructions"}, "due_date": {"2027-05-01"}, "requires_review": {"1"}, "field_label_1": {"Official answer"}, "field_type_1": {"text"}, "field_required_1": {"1"}, "field_label_2": {"Contact email"}, "field_type_2": {"email"}}
	values.Set("field_label_3", "U11s")
	values.Set("field_type_3", "section")
	values.Set("field_key_3", "u11s")
	values.Set("field_description_3", "Details for U11 teams")
	values.Set("field_description_2", "Use your club email address")
	values.Set("due_date", time.Now().AddDate(0, 0, -1).In(juniorLondon()).Format("2006-01-02"))
	for _, club := range seed.Clubs {
		values.Add("club_id", strconv.FormatInt(int64(club), 10))
	}
	published := staffRequest("POST", "/admin/juniors/forms/new", values)
	if published.Code != 303 {
		t.Fatalf("publish handler: %d %s", published.Code, published.Body.String())
	}
	location, err := url.Parse(published.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	formID, err := strconv.ParseInt(strings.TrimPrefix(location.Path, "/admin/juniors/forms/"), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	assignments, err := svc.FormAssignments(ctx, seed.Admin, formID)
	if err != nil || len(assignments) != 3 {
		t.Fatalf("assignments: %+v %v", assignments, err)
	}
	assertQueues := func() {
		t.Helper()
		dashboard, err := svc.Dashboard(ctx, seed.Admin, seed.SeasonID)
		if err != nil {
			t.Fatal(err)
		}
		for status, want := range map[string]int64{"outstanding": dashboard.OutstandingForms, "overdue": dashboard.OverdueForms, "review": dashboard.ReviewForms} {
			path := fmt.Sprintf("/admin/juniors/forms?season_id=%d&status=%s", seed.SeasonID, status)
			page := staffRequest("GET", path, nil)
			assertAdminWorkspaceHandlerHTML(t, page, []string{fmt.Sprintf("%d matching club assignments.", want)}, nil)
			export := staffRequest("GET", path+"&export=csv", nil)
			rows, err := csv.NewReader(strings.NewReader(export.Body.String())).ReadAll()
			if export.Code != 200 || err != nil || int64(len(rows)) != 1+want*2 {
				t.Fatalf("%s card/list/export mismatch count=%d rows=%d status=%d err=%v", status, want, len(rows), export.Code, err)
			}
		}
	}
	assertQueues()
	var own, other junior.FormAssignment
	for _, a := range assignments {
		if a.ClubID == seed.Clubs[0] {
			own = a
		} else {
			other = a
		}
	}
	path := fmt.Sprintf("/junior/forms/%d", own.ID)
	cross := juniorPortalTestRequest(t, router, grant, "GET", fmt.Sprintf("/junior/forms/%d", other.ID), nil)
	if cross.Code != 403 {
		t.Fatalf("cross-club response leak: %d", cross.Code)
	}
	clubForm := juniorPortalTestRequest(t, router, grant, "GET", path, nil)
	assertAdminWorkspaceHandlerHTML(t, clubForm, []string{"U11s</h3>", "Details for U11 teams", "Use your club email address"}, []string{`name="answer_u11s"`})
	noCSRF := juniorPortalTestRequest(t, router, grant, "POST", path, url.Values{"action": {"save"}, "draft_revision": {"0"}})
	if noCSRF.Code != 403 {
		t.Fatalf("club CSRF bypass: %d", noCSRF.Code)
	}
	draft := url.Values{"csrf_token": {"synthetic-csrf-token"}, "action": {"save"}, "draft_revision": {"0"}, "answer_question_1": {"Gathering answer"}, "answer_question_2": {""}}
	saved := juniorPortalTestRequest(t, router, grant, "POST", path, draft)
	if saved.Code != 303 {
		t.Fatalf("draft handler: %d %s", saved.Code, saved.Body.String())
	}
	stale := juniorPortalTestRequest(t, router, grant, "POST", path, draft)
	if stale.Code != 409 {
		t.Fatalf("stale draft overwrite: %d %s", stale.Code, stale.Body.String())
	}
	missing := url.Values{"csrf_token": {"synthetic-csrf-token"}, "action": {"submit"}, "draft_revision": {"1"}, "answer_question_1": {""}, "answer_question_2": {""}}
	if w := juniorPortalTestRequest(t, router, grant, "POST", path, missing); w.Code != 400 {
		t.Fatalf("required answer omitted: %d %s", w.Code, w.Body.String())
	}
	draft.Set("action", "submit")
	draft.Set("draft_revision", "1")
	draft.Set("answer_question_1", "Original submitted answer")
	draft.Set("answer_question_2", "form-lead-a@example.invalid")
	submitted := juniorPortalTestRequest(t, router, grant, "POST", path, draft)
	if submitted.Code != 303 {
		t.Fatalf("submit: %d %s", submitted.Code, submitted.Body.String())
	}
	own, err = svc.FormAssignment(ctx, grant.Principal, own.ID)
	if err != nil || own.Status != "submitted" || own.SubmissionID == 0 {
		t.Fatalf("receipt: %+v %v", own, err)
	}
	firstReceipt := own.SubmissionID
	if len(receipts) != 1 || receipts[0].to != "form-lead-a@example.invalid" || receipts[0].subject != "Received: Synthetic official form" || !strings.Contains(receipts[0].body, "The league will now review it") {
		t.Fatalf("submission confirmation email: %+v", receipts)
	}
	if !strings.Contains(submitted.Header().Get("Location"), url.QueryEscape("confirmation email has been sent")) {
		t.Fatalf("submit success message: %s", submitted.Header().Get("Location"))
	}
	assertQueues()
	repeated := juniorPortalTestRequest(t, router, grant, "POST", path, draft)
	if repeated.Code != 303 {
		t.Fatalf("repeated submit: %d %s", repeated.Code, repeated.Body.String())
	}
	if len(receipts) != 1 {
		t.Fatalf("identical resubmission sent a second confirmation: %+v", receipts)
	}
	history, err := svc.FormSubmissionHistory(ctx, grant.Principal, own.ID)
	if err != nil || len(history) != 1 {
		t.Fatalf("repeated submission duplicated receipt: %+v %v", history, err)
	}
	receiptPage := juniorPortalTestRequest(t, router, grant, "GET", path, nil)
	assertAdminWorkspaceHandlerHTML(t, receiptPage, []string{"Submitted response history", "Original submitted answer", fmt.Sprintf("Receipt %d", firstReceipt)}, []string{"Submit official response", "Save draft"})
	reviewPath := fmt.Sprintf("/admin/juniors/forms/assignments/%d", own.ID)
	returned := staffRequest("POST", reviewPath, url.Values{"csrf_token": {"synthetic-csrf-token"}, "action": {"return"}, "submission_id": {strconv.FormatInt(firstReceipt, 10)}, "reason": {"Please clarify this synthetic answer"}})
	if returned.Code != 303 {
		t.Fatalf("return review: %d %s", returned.Code, returned.Body.String())
	}
	draft.Set("draft_revision", "2")
	draft.Set("answer_question_1", "Revised submitted answer")
	revised := juniorPortalTestRequest(t, router, grant, "POST", path, draft)
	if revised.Code != 303 {
		t.Fatalf("resubmit: %d %s", revised.Code, revised.Body.String())
	}
	if len(receipts) != 2 || !strings.Contains(receipts[1].body, "Receipt: submission 2") {
		t.Fatalf("revised submission confirmation: %+v", receipts)
	}
	own, err = svc.FormAssignment(ctx, grant.Principal, own.ID)
	if err != nil {
		t.Fatal(err)
	}
	badReview := staffRequest("POST", reviewPath, url.Values{"csrf_token": {"synthetic-csrf-token"}, "action": {"complete"}, "submission_id": {strconv.FormatInt(firstReceipt, 10)}})
	if badReview.Code != 409 {
		t.Fatalf("stale review completed wrong submission: %d", badReview.Code)
	}
	complete := staffRequest("POST", reviewPath, url.Values{"csrf_token": {"synthetic-csrf-token"}, "action": {"complete"}, "submission_id": {strconv.FormatInt(own.SubmissionID, 10)}, "reason": {"Verified revised answer"}})
	if complete.Code != 303 {
		t.Fatalf("complete: %d %s", complete.Code, complete.Body.String())
	}
	historyPage := juniorPortalTestRequest(t, router, grant, "GET", path, nil)
	assertAdminWorkspaceHandlerHTML(t, historyPage, []string{"Completed", "Original submitted answer", "Revised submitted answer", "Verified revised answer"}, []string{"Submit official response", "Save draft"})
	filtered := staffRequest("GET", fmt.Sprintf("/admin/juniors/forms/%d?status=completed&q=Synthetic+Junior+Club+A&export=csv", formID), nil)
	if filtered.Code != 200 {
		t.Fatalf("response export: %d %s", filtered.Code, filtered.Body.String())
	}
	rows, err := csv.NewReader(strings.NewReader(filtered.Body.String())).ReadAll()
	if err != nil || len(rows) != 3 || rows[1][0] != strconv.FormatInt(own.ID, 10) || rows[1][9] != "Revised submitted answer" {
		t.Fatalf("matching export rows=%v err=%v", rows, err)
	}
	reminder := staffRequest("POST", fmt.Sprintf("/admin/juniors/forms/%d", formID), url.Values{"csrf_token": {"synthetic-csrf-token"}, "action": {"remind"}})
	if reminder.Code != 303 {
		t.Fatalf("remind: %d %s", reminder.Code, reminder.Body.String())
	}
	var completedReminders, attempts int
	if err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM junior_messages WHERE kind='form_reminder' AND record_id=$1),(SELECT count(*) FROM junior_message_attempts)`, own.ID).Scan(&completedReminders, &attempts); err != nil || completedReminders != 0 || attempts != 0 {
		t.Fatalf("completed club reminded or real transport attempted: reminders=%d attempts=%d err=%v", completedReminders, attempts, err)
	}
	forms, err := svc.ListForms(ctx, seed.Admin, seed.SeasonID)
	if err != nil || len(forms) != 1 {
		t.Fatalf("form summary: %+v %v", forms, err)
	}
	values.Set("current_version_id", strconv.FormatInt(forms[0].VersionID, 10))
	values.Set("title", "Synthetic new version")
	versioned := staffRequest("POST", fmt.Sprintf("/admin/juniors/forms/%d", formID), values)
	if versioned.Code != 303 {
		t.Fatalf("new version: %d %s", versioned.Code, versioned.Body.String())
	}
	ownAfter, err := svc.FormAssignment(ctx, grant.Principal, own.ID)
	if err != nil || ownAfter.Status != "completed" || ownAfter.Title != "Synthetic official form" {
		t.Fatalf("new version rewrote completed response: %+v %v", ownAfter, err)
	}
	otherAfter, err := svc.FormAssignment(ctx, seed.Admin, other.ID)
	if err != nil || otherAfter.Status != "superseded" {
		t.Fatalf("outstanding previous version not superseded: %+v %v", otherAfter, err)
	}
	clubList := juniorPortalTestRequest(t, router, grant, "GET", "/junior/forms", nil)
	assertAdminWorkspaceHandlerHTML(t, clubList, []string{"Synthetic official form", "Synthetic new version", "Completed"}, []string{"Synthetic Junior Club B"})
	all, err := svc.FormAssignments(ctx, seed.Admin, formID)
	if err != nil {
		t.Fatal(err)
	}
	assertQueues()
	var newest junior.FormAssignment
	for _, a := range all {
		if a.ClubID == seed.Clubs[0] && a.VersionID != own.VersionID {
			newest = a
		}
	}
	preview := staffRequest("GET", fmt.Sprintf("/admin/juniors/clubs/%d/preview?view=forms&assignment_id=%d", seed.Clubs[0], newest.ID), nil)
	assertAdminWorkspaceHandlerHTML(t, preview, []string{"read-only staff preview", "Current draft — read-only"}, []string{"Submit official response", "Save draft", "Mark completed"})
	if _, err = svc.SaveFormResponse(ctx, junior.Principal{AdminID: seed.Admin.AdminID, ClubID: seed.Clubs[0], ReadOnly: true}, newest.ID, 0, map[string]string{}, false); !errors.Is(err, junior.ErrForbidden) {
		t.Fatalf("staff preview submitted club response: %v", err)
	}
	if _, err = pool.Exec(ctx, `UPDATE junior_form_submissions SET values='{}' WHERE id=$1`, firstReceipt); err == nil {
		t.Fatal("submitted form response mutable")
	}
	captureAdminWorkspaceHandlerHTML(t, "junior-form-builder", builder.Body.String())
	captureAdminWorkspaceHandlerHTML(t, "junior-form-club-receipt", historyPage.Body.String())
	captureAdminWorkspaceHandlerHTML(t, "junior-form-club-list", clubList.Body.String())
}

func TestJuniorFormBuilderServerDraftsSharedAcrossStaffPostgres(t *testing.T) {
	ctx, pool := newAdminWorkspaceMigratedDB(t)
	t.Setenv("ADMIN_SESSION_SECRET", "synthetic-server-drafts-secret")
	t.Setenv("SUPER_ADMIN_EMAILS", "")

	adminOne, _, _ := seedJuniorAccessAdminClub(t, ctx, pool)
	var adminTwo int32
	if err := pool.QueryRow(ctx, `INSERT INTO admin_users(username,email,password_hash,role,is_active) VALUES('warren_review','warren@example.invalid','unused','super_admin',true) RETURNING id`).Scan(&adminTwo); err != nil {
		t.Fatal(err)
	}
	svc := junior.NewService(pool)
	seasonID, err := svc.SaveSeason(ctx, junior.Principal{AdminID: adminOne}, junior.SeasonInput{
		Name:      "2027 Shared Drafts Season",
		StartDate: time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC),
		EndDate:   time.Date(2027, 9, 30, 0, 0, 0, 0, time.UTC),
		State:     "open",
	})
	if err != nil {
		t.Fatal(err)
	}

	server := &Server{DB: pool, LondonLoc: juniorLondon()}
	router := chi.NewRouter()
	router.Mount("/admin", server.adminRouter())

	// 1. Admin 1 (Joe) saves a work-in-progress draft with no deadline and no active clubs yet.
	saveResp := adminWorkspaceHandlerRequest(t, router, adminOne, "POST", "/admin/juniors/forms/new", url.Values{
		"csrf_token":          {"synthetic-csrf-token"},
		"action":              {"save_draft"},
		"season_id":           {strconv.FormatInt(seasonID, 10)},
		"title":               {"Joe 2027 Registration WIP"},
		"description":         {"Draft instructions in progress"},
		"is_onboarding":       {"1"},
		"field_label_1":       {"Club kit"},
		"field_type_1":        {"text"},
		"field_description_1": {"Tell us your main colours"},
		"field_required_1":    {"1"},
	})
	if saveResp.Code != http.StatusSeeOther {
		t.Fatalf("save_draft failed: %d %s", saveResp.Code, saveResp.Body.String())
	}
	loc, err := url.Parse(saveResp.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	draftID := loc.Query().Get("draft_id")
	if draftID == "" {
		t.Fatalf("expected draft_id in redirect %s", loc.String())
	}

	// 2. Admin 1 updates the same draft via the JSON autosave endpoint.
	autosaveResp := adminWorkspaceHandlerRequest(t, router, adminOne, "POST", "/admin/juniors/forms/drafts/autosave", url.Values{
		"csrf_token":          {"synthetic-csrf-token"},
		"draft_id":            {draftID},
		"season_id":           {strconv.FormatInt(seasonID, 10)},
		"title":               {"Joe 2027 Registration WIP v2"},
		"description":         {"Updated instructions"},
		"is_onboarding":       {"1"},
		"field_label_1":       {"Club kit"},
		"field_type_1":        {"text"},
		"field_description_1": {"Tell us your main colours"},
		"field_required_1":    {"1"},
	})
	if autosaveResp.Code != http.StatusOK || !strings.Contains(autosaveResp.Body.String(), `"draft_id":`+draftID) {
		t.Fatalf("autosave failed: %d %s", autosaveResp.Code, autosaveResp.Body.String())
	}

	// 3. Admin 2 (Warren) visits /admin/juniors/forms and sees Joe's saved draft!
	listPage := adminWorkspaceHandlerRequest(t, router, adminTwo, "GET", fmt.Sprintf("/admin/juniors/forms?season_id=%d", seasonID), nil)
	assertAdminWorkspaceHandlerHTML(t, listPage, []string{"Saved form drafts", "Joe 2027 Registration WIP v2", "Registration / Onboarding", "Continue editing"}, nil)

	// 4. Admin 2 opens the draft in the builder and sees all saved fields.
	editPage := adminWorkspaceHandlerRequest(t, router, adminTwo, "GET", fmt.Sprintf("/admin/juniors/forms/new?season_id=%d&draft_id=%s", seasonID, draftID), nil)
	assertAdminWorkspaceHandlerHTML(t, editPage, []string{"Joe 2027 Registration WIP v2", "Updated instructions", "Club kit", "Tell us your main colours"}, nil)

	// 5. Admin 2 publishes the draft -> official form is created and draft is cleared.
	pubResp := adminWorkspaceHandlerRequest(t, router, adminTwo, "POST", "/admin/juniors/forms/new", url.Values{
		"csrf_token":          {"synthetic-csrf-token"},
		"action":              {"publish"},
		"draft_id":            {draftID},
		"season_id":           {strconv.FormatInt(seasonID, 10)},
		"title":               {"2027 Registration Final"},
		"description":         {"Updated instructions"},
		"due_date":            {"2027-04-20"},
		"is_onboarding":       {"1"},
		"field_label_1":       {"Club kit"},
		"field_type_1":        {"text"},
		"field_description_1": {"Tell us your main colours"},
		"field_required_1":    {"1"},
	})
	if pubResp.Code != http.StatusSeeOther {
		t.Fatalf("publish from draft failed: %d %s", pubResp.Code, pubResp.Body.String())
	}
	listAfter := adminWorkspaceHandlerRequest(t, router, adminTwo, "GET", fmt.Sprintf("/admin/juniors/forms?season_id=%d", seasonID), nil)
	assertAdminWorkspaceHandlerHTML(t, listAfter, []string{"2027 Registration Final"}, []string{"Saved form drafts", "Joe 2027 Registration WIP v2"})

	// 6. Save another draft and delete it via the list delete action.
	secondDraftID, err := svc.SaveFormBuilderDraft(ctx, junior.Principal{AdminID: adminOne}, junior.FormBuilderDraft{
		SeasonID: seasonID, Title: "Discardable draft",
	})
	if err != nil {
		t.Fatal(err)
	}
	delResp := adminWorkspaceHandlerRequest(t, router, adminTwo, "POST", fmt.Sprintf("/admin/juniors/forms/drafts/%d/delete", secondDraftID), url.Values{
		"csrf_token": {"synthetic-csrf-token"},
		"season_id":  {strconv.FormatInt(seasonID, 10)},
	})
	if delResp.Code != http.StatusSeeOther {
		t.Fatalf("delete draft failed: %d %s", delResp.Code, delResp.Body.String())
	}
	remaining, err := svc.ListFormBuilderDrafts(ctx, junior.Principal{AdminID: adminTwo}, seasonID)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("expected 0 remaining drafts, got %+v err=%v", remaining, err)
	}
}
