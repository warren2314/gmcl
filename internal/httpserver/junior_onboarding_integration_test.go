package httpserver

import (
	"context"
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

func TestJuniorOnboardingEndToEndPostgres(t *testing.T) {
	ctx, pool := newAdminWorkspaceMigratedDB(t)
	clearImportedLeagueGrounds(t, ctx, pool)
	t.Setenv("ADMIN_SESSION_SECRET", "synthetic-onboarding-test-secret")
	t.Setenv("SUPER_ADMIN_EMAILS", "")
	t.Setenv("JUNIOR_PORTAL_ENABLED", "true")
	t.Setenv("PUBLIC_BASE_URL", "https://junior.example.invalid")

	adminID, clubID, _ := seedJuniorAccessAdminClub(t, ctx, pool)
	staff := junior.Principal{AdminID: adminID}
	svc := junior.NewService(pool)

	// 1. Configure an open season with NO active clubs yet.
	seasonID, err := svc.SaveSeason(ctx, staff, junior.SeasonInput{
		Name:      "2027 Junior Season",
		StartDate: time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC),
		EndDate:   time.Date(2027, 9, 30, 0, 0, 0, 0, time.UTC),
		State:     "open",
	})
	if err != nil {
		t.Fatal(err)
	}
	u13CompID, err := svc.CreateCompetition(ctx, staff, junior.Competition{
		SeasonID: seasonID, Name: "U13 Junior League", AgeGroup: "U13", Division: "North", Format: "once",
		StartDate: "2027-05-01", EndDate: "2027-07-31", DefaultStartTime: "18:00",
	})
	if err != nil {
		t.Fatal(err)
	}

	var sentInviteBody string
	server := &Server{
		DB:        pool,
		LondonLoc: juniorLondon(),
		JuniorAccessMailer: func(_ context.Context, _, _, body string) error {
			sentInviteBody = body
			return nil
		},
	}
	router := chi.NewRouter()
	router.Mount("/admin", server.adminRouter())
	router.Mount("/junior", server.juniorPortalRouter())

	// 2. Joe builds & publishes the Season Onboarding / Registration form with ZERO active clubs.
	publishValues := url.Values{
		"csrf_token":       {"synthetic-csrf-token"},
		"action":           {"publish"},
		"season_id":        {strconv.FormatInt(seasonID, 10)},
		"title":            {"2027 Club Registration Form"},
		"description":      {"Complete your club contacts, grounds and teams before accessing the portal."},
		"due_date":         {"2027-04-20"},
		"is_onboarding":    {"1"},
		"field_label_1":    {"Club kit colours"},
		"field_type_1":     {"text"},
		"field_required_1": {"1"},
		"field_label_2":    {"Club contacts"},
		"field_type_2":     {"club_contacts"},
		"field_required_2": {"1"},
		"field_label_3":    {"Home grounds"},
		"field_type_3":     {"club_grounds"},
		"field_required_3": {"1"},
		"field_label_4":    {"Teams entering"},
		"field_type_4":     {"team_entries"},
		"field_required_4": {"1"},
	}
	pubResp := adminWorkspaceHandlerRequest(t, router, adminID, "POST", "/admin/juniors/forms/new", publishValues)
	if pubResp.Code != http.StatusSeeOther {
		t.Fatalf("publish onboarding form with 0 clubs: got %d %s", pubResp.Code, pubResp.Body.String())
	}

	// Admin club page shows onboarding notice on invite box.
	clubAdminPage := adminWorkspaceHandlerRequest(t, router, adminID, "GET", fmt.Sprintf("/admin/juniors/clubs/%d?season_id=%d", clubID, seasonID), nil)
	assertAdminWorkspaceHandlerHTML(t, clubAdminPage, []string{"First-time onboarding form:", "2027 Club Registration Form"}, nil)

	// 3. Joe sends first-time invitation -> auto-assigns registration form to the club.
	inviteResp := adminWorkspaceHandlerRequest(t, router, adminID, "POST", fmt.Sprintf("/admin/juniors/clubs/%d/invite", clubID), url.Values{
		"csrf_token": {"synthetic-csrf-token"},
		"email":      {"newlead@example.invalid"},
	})
	if inviteResp.Code != http.StatusSeeOther {
		t.Fatalf("invite failed: %d %s", inviteResp.Code, inviteResp.Body.String())
	}
	token := juniorAccessTokenFromBody(t, sentInviteBody)

	state, err := svc.ClubOnboardingState(ctx, staff, clubID)
	if err != nil || !state.GateActive() || state.AssignmentID == 0 {
		t.Fatalf("expected active onboarding gate after invite, got %+v err=%v", state, err)
	}
	formPath := fmt.Sprintf("/junior/forms/%d", state.AssignmentID)

	// 4. Club accepts invitation -> redirected directly to onboarding form (NOT /junior).
	acceptReq := httptestRequestWithCSRF("POST", "/junior/access", url.Values{
		"csrf_token": {"synthetic-csrf-token"},
		"token":      {token},
	})
	acceptRec := executeRequest(router, acceptReq)
	if acceptRec.Code != http.StatusSeeOther || acceptRec.Header().Get("Location") != formPath {
		t.Fatalf("expected redirect to onboarding form %s, got %d -> %s", formPath, acceptRec.Code, acceptRec.Header().Get("Location"))
	}
	var sessCookie *http.Cookie
	for _, c := range acceptRec.Result().Cookies() {
		if c.Name == juniorSessionCookie {
			sessCookie = c
		}
	}
	if sessCookie == nil {
		t.Fatal("missing junior session cookie")
	}
	p, err := svc.SessionPrincipal(ctx, sessCookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	grant := junior.SessionGrant{Token: sessCookie.Value, Principal: p}

	// 5. While gated, every other GET redirects to the onboarding form and POSTs to teams/contacts are blocked.
	for _, blockedGET := range []string{"/junior", "/junior/contacts", "/junior/forms", "/junior/fixtures", "/junior/concessions", "/junior/messages"} {
		w := juniorPortalTestRequest(t, router, grant, "GET", blockedGET, nil)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != formPath {
			t.Fatalf("GET %s should redirect to %s, got %d -> %s", blockedGET, formPath, w.Code, w.Header().Get("Location"))
		}
	}
	for _, blockedPOST := range []string{"/junior/teams", "/junior/contacts"} {
		w := juniorPortalTestRequest(t, router, grant, "POST", blockedPOST, url.Values{"csrf_token": {"synthetic-csrf-token"}, "name": {"U13 Rogue"}})
		if w.Code != http.StatusForbidden {
			t.Fatalf("POST %s should be forbidden while gated, got %d", blockedPOST, w.Code)
		}
	}
	// Service-layer defense in depth: direct SaveTeam & SaveContact also rejected.
	if _, err := svc.SaveTeam(ctx, p, junior.TeamInput{ClubID: clubID, Name: "U13 Bypass"}); !errors.Is(err, junior.ErrForbidden) {
		t.Fatalf("expected ErrForbidden from SaveTeam while gated, got %v", err)
	}
	if _, err := svc.SaveContact(ctx, p, junior.ContactInput{ClubID: clubID, SeasonID: seasonID, FullName: "Bypass", Email: "b@example.invalid"}); !errors.Is(err, junior.ErrForbidden) {
		t.Fatalf("expected ErrForbidden from SaveContact while gated, got %v", err)
	}

	// Onboarding form renders minimal nav without other portal links.
	formPage := juniorPortalTestRequest(t, router, grant, "GET", formPath, nil)
	assertAdminWorkspaceHandlerHTML(t, formPage, []string{"Club registration required before portal access", "Complete your club registration form first", "Contact 1 name", "Ground 1 name", "Team 1 name"}, []string{"Contacts and teams", "Official fixtures", "Back to forms"})

	// Staff preview shows onboarding gate banner without redirecting staff.
	previewPage := adminWorkspaceHandlerRequest(t, router, adminID, "GET", fmt.Sprintf("/admin/juniors/clubs/%d/preview?season_id=%d", clubID, seasonID), nil)
	assertAdminWorkspaceHandlerHTML(t, previewPage, []string{"Onboarding gate active for this club:", "2027 Club Registration Form"}, nil)

	// 6. Club submits the registration form.
	submitForm := url.Values{
		"csrf_token":                   {"synthetic-csrf-token"},
		"action":                       {"submit"},
		"draft_revision":               {"0"},
		"answer_question_1":            {"Navy and gold"},
		"contact_question_2_0_name":    {"Alex Lead"},
		"contact_question_2_0_email":   {"newlead@example.invalid"},
		"contact_question_2_0_phone":   {"07700 900100"},
		"contact_question_2_0_role":    {"junior_lead"},
		"contact_question_2_1_name":    {"Jamie Safe"},
		"contact_question_2_1_email":   {"safe@example.invalid"},
		"contact_question_2_1_phone":   {"07700 900101"},
		"contact_question_2_1_role":    {"safeguarding_officer"},
		"ground_question_3_0_name":     {"Oakfield Meadow"},
		"ground_question_3_0_address":  {"10 Cricket Lane, Oldham"},
		"ground_question_3_0_postcode": {"OL1 1AA"},
		"ground_question_3_0_notes":    {"2 U13 pitches side by side"},
		"team_question_4_0_name":       {"U13 A"},
		"team_question_4_0_age":        {"U13"},
		"team_question_4_0_grade":      {"Division 1"},
		"team_question_4_0_zone":       {"North"},
		"team_question_4_0_notes":      {"Strong squad"},
	}
	subResp := juniorPortalTestRequest(t, router, grant, "POST", formPath, submitForm)
	if subResp.Code != http.StatusSeeOther || subResp.Header().Get("Location") != "/junior/welcome" {
		t.Fatalf("club registration submit should open the contacts step: %d -> %s %s", subResp.Code, subResp.Header().Get("Location"), subResp.Body.String())
	}

	// 7. After submission: portal unlocks with Awaiting review banner, saved details visible,
	//    AND /junior/teams stays read-only until Joe approves!
	clubHome := juniorPortalTestRequest(t, router, grant, "GET", "/junior", nil)
	assertAdminWorkspaceHandlerHTML(t, clubHome, []string{
		"Registration submitted — awaiting league review.",
		"Saved club registration details",
		"Navy and gold",
		"Oakfield Meadow",
		"Teams are read-only while your club registration is awaiting league review.",
	}, []string{"Add junior team"})

	teamPostBlocked := juniorPortalTestRequest(t, router, grant, "POST", "/junior/teams", url.Values{
		"csrf_token": {"synthetic-csrf-token"},
		"season_id":  {strconv.FormatInt(seasonID, 10)},
		"name":       {"U13 Self Service"},
	})
	if teamPostBlocked.Code != http.StatusForbidden {
		t.Fatalf("expected /junior/teams POST forbidden while awaiting review, got %d", teamPostBlocked.Code)
	}

	// 8. Returning the form re-engages the onboarding gate.
	assign, err := svc.FormAssignment(ctx, staff, state.AssignmentID)
	if err != nil || assign.Status != "submitted" {
		t.Fatalf("expected submitted status, got %+v err=%v", assign, err)
	}
	// Generic complete bypass must be refused.
	if err := svc.ReviewForm(ctx, staff, assign.ID, assign.SubmissionID, "complete", ""); !errors.Is(err, junior.ErrValidation) {
		t.Fatalf("expected ErrValidation blocking generic complete bypass, got %v", err)
	}
	if err := svc.ReviewForm(ctx, staff, assign.ID, assign.SubmissionID, "return", "Please confirm kit trim colour"); err != nil {
		t.Fatal(err)
	}
	reGated := juniorPortalTestRequest(t, router, grant, "GET", "/junior", nil)
	if reGated.Code != http.StatusSeeOther || reGated.Header().Get("Location") != formPath {
		t.Fatalf("returned registration must re-engage gate, got %d -> %s", reGated.Code, reGated.Header().Get("Location"))
	}

	// Club resubmits with updated answer.
	submitForm.Set("draft_revision", "1")
	submitForm.Set("answer_question_1", "Navy with white trim")
	resubResp := juniorPortalTestRequest(t, router, grant, "POST", formPath, submitForm)
	if resubResp.Code != http.StatusSeeOther {
		t.Fatalf("resubmit failed: %d %s", resubResp.Code, resubResp.Body.String())
	}
	assign, err = svc.FormAssignment(ctx, staff, state.AssignmentID)
	if err != nil || assign.Status != "submitted" {
		t.Fatalf("expected submitted after resubmit, got %+v err=%v", assign, err)
	}

	// 9. Joe opens registration review, previews sync, and atomically approves.
	regPath := fmt.Sprintf("/admin/juniors/forms/assignments/%d/registration", assign.ID)
	regGet := adminWorkspaceHandlerRequest(t, router, adminID, "GET", regPath, nil)
	assertAdminWorkspaceHandlerHTML(t, regGet, []string{"Review club registration and sync details", "Alex Lead", "Oakfield Meadow", "U13 A", "Preview club registration sync"}, nil)

	previewPost := url.Values{
		"csrf_token":         {"synthetic-csrf-token"},
		"action":             {"preview"},
		"submission_id":      {strconv.FormatInt(assign.SubmissionID, 10)},
		"competition_0":      {strconv.FormatInt(u13CompID, 10)},
		"ground_0_save":      {"1"},
		"ground_0_age_U13":   {"2"},
		"ground_0_confirmed": {"1"},
	}
	previewResp := adminWorkspaceHandlerRequest(t, router, adminID, "POST", regPath, previewPost)
	assertAdminWorkspaceHandlerHTML(t, previewResp, []string{"Approval preview", "Activate club participation for this season", "Create contact and assign role", "Add to saved grounds directory", "Approve registration and save to club record"}, nil)

	// Extract preview_hash from rendered hidden input.
	marker := `name="preview_hash" value="`
	idx := strings.Index(previewResp.Body.String(), marker)
	if idx < 0 {
		t.Fatal("preview_hash not rendered in preview response")
	}
	rest := previewResp.Body.String()[idx+len(marker):]
	previewHash := rest[:strings.IndexByte(rest, '"')]

	approvePost := url.Values{
		"csrf_token":         {"synthetic-csrf-token"},
		"action":             {"approve"},
		"submission_id":      {strconv.FormatInt(assign.SubmissionID, 10)},
		"preview_hash":       {previewHash},
		"competition_0":      {strconv.FormatInt(u13CompID, 10)},
		"ground_0_save":      {"1"},
		"ground_0_age_U13":   {"2"},
		"ground_0_confirmed": {"1"},
	}
	approveResp := adminWorkspaceHandlerRequest(t, router, adminID, "POST", regPath, approvePost)
	if approveResp.Code != http.StatusSeeOther {
		t.Fatalf("approve registration failed: %d %s", approveResp.Code, approveResp.Body.String())
	}

	// Replay with same hash must be an idempotent no-op.
	if err := svc.ApproveRegistration(ctx, staff, assign.ID, assign.SubmissionID, junior.RegistrationApprovalInput{
		Competitions:    []int64{u13CompID},
		GroundDecisions: []junior.RegistrationGroundDecision{{Save: true, RulesConfirmed: true, Layouts: []junior.GroundLayout{{"U13": 2}}}},
	}, previewHash); err != nil {
		t.Fatalf("idempotent approval replay failed: %v", err)
	}

	// Verify synced club records: participation active, 2 contacts, 1 saved ground, 1 team + competition entry.
	profile, err := svc.ClubProfile(ctx, staff, clubID, seasonID)
	if err != nil {
		t.Fatal(err)
	}
	if profile.Club.State != "active" {
		t.Fatalf("expected club participation active, got %s", profile.Club.State)
	}
	if len(profile.Contacts) != 2 {
		t.Fatalf("expected 2 synced contacts, got %d", len(profile.Contacts))
	}
	if len(profile.Teams) != 1 || profile.Teams[0].Name != "U13 A" {
		t.Fatalf("expected synced team U13 A, got %+v", profile.Teams)
	}
	grounds, err := svc.Grounds(ctx, staff)
	if err != nil || len(grounds) != 1 || grounds[0].Name != "Oakfield Meadow" || grounds[0].Postcode != "OL1 1AA" {
		t.Fatalf("expected synced ground Oakfield Meadow, got %+v err=%v", grounds, err)
	}

	// 10. Now that registration is completed, /junior/teams unlocks for the club lead!
	clubHomeAfter := juniorPortalTestRequest(t, router, grant, "GET", "/junior", nil)
	assertAdminWorkspaceHandlerHTML(t, clubHomeAfter, []string{"Add junior team", "Approved registration sync summary", "Navy with white trim"}, []string{"Teams are read-only while your club registration is awaiting league review."})

	teamPostOK := juniorPortalTestRequest(t, router, grant, "POST", "/junior/teams", url.Values{
		"csrf_token": {"synthetic-csrf-token"},
		"season_id":  {strconv.FormatInt(seasonID, 10)},
		"name":       {"U13 B"},
	})
	if teamPostOK.Code != http.StatusSeeOther {
		t.Fatalf("expected /junior/teams unlocked after approval, got %d %s", teamPostOK.Code, teamPostOK.Body.String())
	}

	// 11. Replacement lead handover invite on an already-registered club must NOT re-lock the club!
	if err := svc.InviteLead(ctx, staff, clubID, "replacement@example.invalid"); err != nil {
		// Need AccessMailer on svc for this call
		svc.AccessMailer = server.JuniorAccessMailer
		if err = svc.InviteLead(ctx, staff, clubID, "replacement@example.invalid"); err != nil {
			t.Fatal(err)
		}
	}
	postHandoverState, err := svc.ClubOnboardingState(ctx, staff, clubID)
	if err != nil || postHandoverState.GateActive() || postHandoverState.TeamsLocked() || postHandoverState.Status != "completed" {
		t.Fatalf("handover invite must preserve completed registration, got %+v err=%v", postHandoverState, err)
	}
}

func TestJuniorOnboardingRepublishCarryOverPostgres(t *testing.T) {
	ctx, pool := newAdminWorkspaceMigratedDB(t)
	t.Setenv("JUNIOR_PORTAL_ENABLED", "true")
	t.Setenv("PUBLIC_BASE_URL", "https://junior.example.invalid")
	t.Setenv("SUPER_ADMIN_EMAILS", "")

	adminID, clubA, _ := seedJuniorAccessAdminClub(t, ctx, pool)
	staff := junior.Principal{AdminID: adminID}
	svc := junior.NewService(pool)
	svc.AccessMailer = func(_ context.Context, _, _, _ string) error { return nil }

	clubB, err := svc.SaveClub(ctx, staff, junior.ClubInput{Name: "Second Onboarding Club", ShortName: "Second"})
	if err != nil {
		t.Fatal(err)
	}
	seasonID, err := svc.SaveSeason(ctx, staff, junior.SeasonInput{
		Name:      "2027 CarryOver Season",
		StartDate: time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC),
		EndDate:   time.Date(2027, 9, 30, 0, 0, 0, 0, time.UTC),
		State:     "open",
	})
	if err != nil {
		t.Fatal(err)
	}
	formID, err := svc.PublishForm(ctx, staff, junior.FormInput{
		SeasonID:     seasonID,
		Title:        "2027 Registration",
		DueDate:      time.Date(2027, 4, 20, 0, 0, 0, 0, time.UTC),
		IsOnboarding: true,
		Fields:       []junior.FormField{{Key: "notes", Label: "Club notes", Type: "text", Required: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Invite both clubs -> both get auto-assigned v1.
	var bodyB string
	svc.AccessMailer = func(_ context.Context, _, _, body string) error { bodyB = body; return nil }
	if err := svc.InviteLead(ctx, staff, clubA, "lead-a@example.invalid"); err != nil {
		t.Fatal(err)
	}
	if err := svc.InviteLead(ctx, staff, clubB, "lead-b@example.invalid"); err != nil {
		t.Fatal(err)
	}
	stateA1, err := svc.ClubOnboardingState(ctx, staff, clubA)
	if err != nil || !stateA1.GateActive() {
		t.Fatalf("clubA should be gated on v1: %+v %v", stateA1, err)
	}
	stateB1, err := svc.ClubOnboardingState(ctx, staff, clubB)
	if err != nil || !stateB1.GateActive() {
		t.Fatalf("clubB should be gated on v1: %+v %v", stateB1, err)
	}

	// Club B accepts and submits v1.
	grantB, err := svc.RedeemAccess(ctx, juniorAccessTokenFromBody(t, bodyB))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveFormResponse(ctx, grantB.Principal, stateB1.AssignmentID, 0, map[string]string{"notes": "Ready for 2027"}, true); err != nil {
		t.Fatal(err)
	}

	// Joe republishes v2 of the onboarding form with no manually selected clubs.
	forms, err := svc.ListForms(ctx, staff, seasonID)
	if err != nil || len(forms) != 1 {
		t.Fatalf("forms: %+v %v", forms, err)
	}
	if _, err := svc.PublishForm(ctx, staff, junior.FormInput{
		ID:               formID,
		CurrentVersionID: forms[0].VersionID,
		SeasonID:         seasonID,
		Title:            "2027 Registration v2",
		DueDate:          time.Date(2027, 4, 25, 0, 0, 0, 0, time.UTC),
		IsOnboarding:     true,
		Fields:           []junior.FormField{{Key: "notes", Label: "Club notes", Type: "text", Required: true}},
	}); err != nil {
		t.Fatalf("republish v2 failed: %v", err)
	}

	// Club A (still assigned) should automatically carry over onto a new v2 assignment and stay gated.
	stateA2, err := svc.ClubOnboardingState(ctx, staff, clubA)
	if err != nil || !stateA2.GateActive() || stateA2.AssignmentID == stateA1.AssignmentID || stateA2.FormTitle != "2027 Registration v2" {
		t.Fatalf("clubA should carry over to v2, got %+v err=%v", stateA2, err)
	}
	// Club B (already submitted) must keep its submitted v1 assignment and NOT be re-locked.
	stateB2, err := svc.ClubOnboardingState(ctx, staff, clubB)
	if err != nil || stateB2.GateActive() || !stateB2.AwaitingReview() || stateB2.AssignmentID != stateB1.AssignmentID {
		t.Fatalf("clubB must remain submitted on v1 without re-locking, got %+v err=%v", stateB2, err)
	}
}

func httptestRequestWithCSRF(method, path string, form url.Values) *http.Request {
	r := httptest.NewRequest(method, "https://junior.example.invalid"+path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(&http.Cookie{Name: middleware.CSRFCookieName, Value: "synthetic-csrf-token"})
	return r
}

func executeRequest(router http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	return w
}
