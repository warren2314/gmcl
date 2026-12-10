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

// juniorRegisterPost submits the public register form from its own address so
// the per-IP rate limit does not interfere with a long test.
func juniorRegisterPost(t *testing.T, router http.Handler, n int, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	form.Set("csrf_token", "synthetic-csrf-token")
	r := httptest.NewRequest("POST", "https://junior.example.invalid/junior/register", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(&http.Cookie{Name: middleware.CSRFCookieName, Value: "synthetic-csrf-token"})
	r.RemoteAddr = fmt.Sprintf("192.0.2.%d:1234", 10+n)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	return w
}

func TestJuniorSelfServiceRegistrationPostgres(t *testing.T) {
	ctx, pool := newAdminWorkspaceMigratedDB(t)
	t.Setenv("ADMIN_SESSION_SECRET", "synthetic-access-request-secret")
	t.Setenv("SUPER_ADMIN_EMAILS", "")
	t.Setenv("JUNIOR_PORTAL_ENABLED", "true")
	t.Setenv("PUBLIC_BASE_URL", "https://junior.example.invalid")

	adminID, clubA, clubB := seedJuniorAccessAdminClub(t, ctx, pool)
	staff := junior.Principal{AdminID: adminID}
	svc := junior.NewService(pool)
	today := time.Now()
	seasonID, err := svc.SaveSeason(ctx, staff, junior.SeasonInput{
		Name:      "Open Junior Season",
		StartDate: today.AddDate(0, -1, 0),
		EndDate:   today.AddDate(0, 8, 0),
		State:     "open",
	})
	if err != nil {
		t.Fatal(err)
	}

	sent := map[string]string{}
	server := &Server{
		DB:        pool,
		LondonLoc: juniorLondon(),
		JuniorAccessMailer: func(_ context.Context, to, _, body string) error {
			sent[to] = body
			return nil
		},
	}
	svc.AccessMailer = server.JuniorAccessMailer
	router := chi.NewRouter()
	router.Mount("/admin", server.adminRouter())
	router.Mount("/junior", server.juniorPortalRouter())

	// Publish a registration form with a club_contacts field so we can check
	// the welcome step's note about contacts listed on the form.
	pubResp := adminWorkspaceHandlerRequest(t, router, adminID, "POST", "/admin/juniors/forms/new", url.Values{
		"csrf_token":       {"synthetic-csrf-token"},
		"action":           {"publish"},
		"season_id":        {strconv.FormatInt(seasonID, 10)},
		"title":            {"Club Registration"},
		"due_date":         {today.AddDate(0, 1, 0).Format("2006-01-02")},
		"is_onboarding":    {"1"},
		"field_label_1":    {"Club kit colours"},
		"field_type_1":     {"text"},
		"field_required_1": {"1"},
		"field_label_2":    {"Club contacts"},
		"field_type_2":     {"club_contacts"},
	})
	if pubResp.Code != http.StatusSeeOther {
		t.Fatalf("publish onboarding form: %d %s", pubResp.Code, pubResp.Body.String())
	}

	// The sign-in page links to the public register page, which lists clubs.
	login := executeRequest(router, httptestRequestWithCSRF("GET", "/junior/login", nil))
	assertAdminWorkspaceHandlerHTML(t, login, []string{`href="/junior/register"`, "Register your club"}, nil)
	register := executeRequest(router, httptestRequestWithCSRF("GET", "/junior/register", nil))
	assertAdminWorkspaceHandlerHTML(t, register, []string{"Register your club for the junior portal", "Synthetic Junior Club A", "Synthetic Junior Club B", "My club isn't listed"}, nil)

	// Form validation keeps what was typed and explains the problem.
	bad := juniorRegisterPost(t, router, 1, url.Values{"club_id": {juniorNewClubChoice}, "full_name": {"Kim Volunteer"}, "email": {"kim@example.invalid"}, "consent": {"1"}})
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "New club name") || !strings.Contains(bad.Body.String(), "kim@example.invalid") {
		t.Fatalf("expected friendly validation page, got %d %s", bad.Code, bad.Body.String())
	}
	noConsent := juniorRegisterPost(t, router, 2, url.Values{"club_id": {strconv.Itoa(int(clubB))}, "full_name": {"Kim Volunteer"}, "email": {"kim@example.invalid"}})
	if noConsent.Code != http.StatusBadRequest {
		t.Fatalf("expected consent to be required, got %d", noConsent.Code)
	}

	// --- 1. Email already on record as the club's Junior Lead: invited straight away.
	if _, err := svc.SaveContact(ctx, staff, junior.ContactInput{ClubID: clubA, SeasonID: seasonID, FullName: "Robin Recorded", Email: "robin.lead@example.invalid", Role: "junior_lead", StartsOn: today.AddDate(0, 0, -1)}); err != nil {
		t.Fatal(err)
	}
	auto := juniorRegisterPost(t, router, 3, url.Values{"club_id": {strconv.Itoa(int(clubA))}, "full_name": {"Robin Recorded"}, "email": {"Robin.Lead@example.invalid"}, "consent": {"1"}})
	assertAdminWorkspaceHandlerHTML(t, auto, []string{"request received", "already on our records"}, nil)
	body, ok := sent["robin.lead@example.invalid"]
	if !ok {
		t.Fatal("matching Junior Lead contact should be invited automatically")
	}
	if count, err := svc.CountPendingAccessRequests(ctx, staff); err != nil || count != 0 {
		t.Fatalf("automatic invite should not wait for staff, pending=%d err=%v", count, err)
	}
	state, err := svc.ClubOnboardingState(ctx, staff, clubA)
	if err != nil || !state.GateActive() {
		t.Fatalf("automatic invite should assign the registration form, got %+v err=%v", state, err)
	}
	formPath := fmt.Sprintf("/junior/forms/%d", state.AssignmentID)
	accept := executeRequest(router, httptestRequestWithCSRF("POST", "/junior/access", url.Values{"csrf_token": {"synthetic-csrf-token"}, "token": {juniorAccessTokenFromBody(t, body)}}))
	if accept.Code != http.StatusSeeOther || accept.Header().Get("Location") != formPath {
		t.Fatalf("accepting should open the registration form %s, got %d -> %s", formPath, accept.Code, accept.Header().Get("Location"))
	}
	var grant junior.SessionGrant
	for _, c := range accept.Result().Cookies() {
		if c.Name == juniorSessionCookie {
			grant.Token = c.Value
		}
	}
	if grant.Token == "" {
		t.Fatal("missing junior session cookie")
	}
	// The contacts step is behind the registration gate like everything else.
	if gated := juniorPortalTestRequest(t, router, grant, "GET", "/junior/welcome", nil); gated.Code != http.StatusSeeOther || gated.Header().Get("Location") != formPath {
		t.Fatalf("welcome step must stay gated until submission, got %d -> %s", gated.Code, gated.Header().Get("Location"))
	}

	// --- 2. Submitting the registration form goes to the optional contacts step.
	submit := juniorPortalTestRequest(t, router, grant, "POST", formPath, url.Values{
		"csrf_token":                 {"synthetic-csrf-token"},
		"action":                     {"submit"},
		"draft_revision":             {"0"},
		"answer_question_1":          {"Green and white"},
		"contact_question_2_0_name":  {"Sam Safe"},
		"contact_question_2_0_email": {"sam.safe@example.invalid"},
		"contact_question_2_0_role":  {"safeguarding_officer"},
	})
	if submit.Code != http.StatusSeeOther || submit.Header().Get("Location") != "/junior/welcome" {
		t.Fatalf("registration submit should open the contacts step, got %d -> %s %s", submit.Code, submit.Header().Get("Location"), submit.Body.String())
	}
	welcome := juniorPortalTestRequest(t, router, grant, "GET", "/junior/welcome", nil)
	assertAdminWorkspaceHandlerHTML(t, welcome, []string{"Welcome — add your club contacts", "Registration form submitted", "Contacts you listed on the registration form are added when the league approves", `name="return_to" value="welcome"`, "Robin Recorded", "I'm done — go to my club portal", `href="/junior"`}, nil)

	addContact := juniorPortalTestRequest(t, router, grant, "POST", "/junior/contacts", url.Values{
		"csrf_token": {"synthetic-csrf-token"},
		"season_id":  {strconv.FormatInt(seasonID, 10)},
		"return_to":  {"welcome"},
		"full_name":  {"Casey Coach"},
		"email":      {"casey.coach@example.invalid"},
		"role":       {"coach"},
		"age_group":  {"U11"},
		"starts_on":  {today.Format("2006-01-02")},
	})
	if addContact.Code != http.StatusSeeOther || !strings.HasPrefix(addContact.Header().Get("Location"), "/junior/welcome?success=") {
		t.Fatalf("adding a contact should return to the contacts step, got %d -> %s %s", addContact.Code, addContact.Header().Get("Location"), addContact.Body.String())
	}
	welcome = juniorPortalTestRequest(t, router, grant, "GET", addContact.Header().Get("Location"), nil)
	assertAdminWorkspaceHandlerHTML(t, welcome, []string{"Casey Coach added.", "Casey Coach", "Coach / age-group contact U11"}, nil)
	badContact := juniorPortalTestRequest(t, router, grant, "POST", "/junior/contacts", url.Values{
		"csrf_token": {"synthetic-csrf-token"},
		"season_id":  {strconv.FormatInt(seasonID, 10)},
		"return_to":  {"welcome"},
		"full_name":  {"No Way To Reach"},
	})
	if badContact.Code != http.StatusSeeOther || !strings.HasPrefix(badContact.Header().Get("Location"), "/junior/welcome?error=") {
		t.Fatalf("a contact error should be shown on the contacts step, got %d -> %s", badContact.Code, badContact.Header().Get("Location"))
	}
	// Skipping is just a link into the unlocked portal.
	if home := juniorPortalTestRequest(t, router, grant, "GET", "/junior", nil); home.Code != http.StatusOK {
		t.Fatalf("portal should open after registration, got %d", home.Code)
	}

	// --- 3. Unknown email at an existing club: waits for staff, nothing sent.
	queued := juniorRegisterPost(t, router, 4, url.Values{"club_id": {strconv.Itoa(int(clubB))}, "full_name": {"Pat Parent"}, "email": {"pat@example.invalid"}, "phone": {"07700 900200"}, "club_role": {"Junior Secretary"}, "consent": {"1"}})
	assertAdminWorkspaceHandlerHTML(t, queued, []string{"request received"}, nil)
	if _, ok := sent["pat@example.invalid"]; ok {
		t.Fatal("an unrecorded email must not be invited without staff approval")
	}
	// Sending the same request again updates it rather than duplicating it.
	juniorRegisterPost(t, router, 5, url.Values{"club_id": {strconv.Itoa(int(clubB))}, "full_name": {"Pat Parent"}, "email": {"pat@example.invalid"}, "notes": {"Second try"}, "consent": {"1"}})

	// --- 4. A brand-new club; typing an existing club's name re-uses that club.
	juniorRegisterPost(t, router, 6, url.Values{"club_id": {juniorNewClubChoice}, "new_club_name": {"Brand New Juniors CC"}, "full_name": {"Nia New"}, "email": {"nia@example.invalid"}, "notes": {"We play at the rec"}, "consent": {"1"}})
	juniorRegisterPost(t, router, 7, url.Values{"club_id": {juniorNewClubChoice}, "new_club_name": {"synthetic junior club b"}, "full_name": {"Lee Mistaken"}, "email": {"lee@example.invalid"}, "consent": {"1"}})
	juniorRegisterPost(t, router, 8, url.Values{"club_id": {juniorNewClubChoice}, "new_club_name": {"Spam Club"}, "full_name": {"Del Decline"}, "email": {"del@example.invalid"}, "consent": {"1"}})

	pending, err := svc.ListAccessRequests(ctx, staff, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 4 {
		t.Fatalf("expected 4 pending requests (Pat once, Nia, Lee, Del), got %d: %+v", len(pending), pending)
	}
	byEmail := map[string]junior.AccessRequest{}
	for _, item := range pending {
		byEmail[item.Email] = item
	}
	if byEmail["pat@example.invalid"].Notes != "Second try" {
		t.Fatalf("resubmitting should update the pending request, got %+v", byEmail["pat@example.invalid"])
	}
	if lee := byEmail["lee@example.invalid"]; lee.ClubID != clubB || lee.IsNewClub() {
		t.Fatalf("a 'new' club that already exists should be linked to it, got %+v", lee)
	}
	if nia := byEmail["nia@example.invalid"]; !nia.IsNewClub() || nia.NewClubName != "Brand New Juniors CC" {
		t.Fatalf("expected a new-club request, got %+v", nia)
	}

	// Staff see the queue on Junior Home and on its own page.
	home := adminWorkspaceHandlerRequest(t, router, adminID, "GET", "/admin/juniors", nil)
	assertAdminWorkspaceHandlerHTML(t, home, []string{"Access requests", "/admin/juniors/access-requests"}, nil)
	queue := adminWorkspaceHandlerRequest(t, router, adminID, "GET", "/admin/juniors/access-requests", nil)
	assertAdminWorkspaceHandlerHTML(t, queue, []string{"Waiting for review", "Pat Parent", "Junior Secretary", "New club", "Brand New Juniors CC", "We play at the rec", "Create new club", "Approve and send invitation", "Recently dealt with", "Invited automatically"}, nil)

	// A Junior Lead cannot reach the staff queue.
	if leadTry := juniorPortalTestRequest(t, router, grant, "GET", "/admin/juniors/access-requests", nil); leadTry.Code == http.StatusOK {
		t.Fatal("club session must not open the staff access request queue")
	}
	if _, err := svc.ListAccessRequests(ctx, junior.Principal{AccountID: 1, ClubID: clubA, SessionID: 1}, true); !errors.Is(err, junior.ErrForbidden) {
		t.Fatalf("service must refuse non-staff, got %v", err)
	}

	// --- 5. Approving Pat's request invites them for club B.
	approve := adminWorkspaceHandlerRequest(t, router, adminID, "POST", "/admin/juniors/access-requests", url.Values{"csrf_token": {"synthetic-csrf-token"}, "action": {"approve"}, "request_id": {strconv.FormatInt(byEmail["pat@example.invalid"].ID, 10)}})
	if approve.Code != http.StatusSeeOther {
		t.Fatalf("approve failed: %d %s", approve.Code, approve.Body.String())
	}
	if _, ok := sent["pat@example.invalid"]; !ok {
		t.Fatal("approval should email the invitation")
	}
	if stateB, err := svc.ClubOnboardingState(ctx, staff, clubB); err != nil || !stateB.GateActive() {
		t.Fatalf("approval should assign club B's registration form, got %+v err=%v", stateB, err)
	}
	// Approving twice is refused.
	if _, err := svc.ApproveAccessRequest(ctx, staff, byEmail["pat@example.invalid"].ID, 0); !errors.Is(err, junior.ErrConflict) {
		t.Fatalf("second approval should conflict, got %v", err)
	}

	// --- 6. Approving the new club creates the club record and invites the requester.
	newClubID, err := svc.ApproveAccessRequest(ctx, staff, byEmail["nia@example.invalid"].ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var newClubName string
	if err := pool.QueryRow(ctx, `SELECT name FROM clubs WHERE id=$1`, newClubID).Scan(&newClubName); err != nil || newClubName != "Brand New Juniors CC" {
		t.Fatalf("expected new club record, got %q err=%v", newClubName, err)
	}
	niaBody, ok := sent["nia@example.invalid"]
	if !ok || !strings.Contains(niaBody, "Brand New Juniors CC") {
		t.Fatalf("new club invitation should name the club, got %q", niaBody)
	}
	niaAccept := executeRequest(router, httptestRequestWithCSRF("POST", "/junior/access", url.Values{"csrf_token": {"synthetic-csrf-token"}, "token": {juniorAccessTokenFromBody(t, niaBody)}}))
	newState, err := svc.ClubOnboardingState(ctx, staff, newClubID)
	if err != nil || niaAccept.Code != http.StatusSeeOther || niaAccept.Header().Get("Location") != fmt.Sprintf("/junior/forms/%d", newState.AssignmentID) {
		t.Fatalf("new club lead should land on the registration form, got %d -> %s (state %+v, err %v)", niaAccept.Code, niaAccept.Header().Get("Location"), newState, err)
	}

	// --- 7. Declining sends nothing and leaves no club behind.
	decline := adminWorkspaceHandlerRequest(t, router, adminID, "POST", "/admin/juniors/access-requests", url.Values{"csrf_token": {"synthetic-csrf-token"}, "action": {"decline"}, "request_id": {strconv.FormatInt(byEmail["del@example.invalid"].ID, 10)}, "note": {"Not a real club"}})
	if decline.Code != http.StatusSeeOther {
		t.Fatalf("decline failed: %d %s", decline.Code, decline.Body.String())
	}
	if _, ok := sent["del@example.invalid"]; ok {
		t.Fatal("declining must not send an invitation")
	}
	var spamClubs int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM clubs WHERE name='Spam Club'`).Scan(&spamClubs); err != nil || spamClubs != 0 {
		t.Fatalf("declined club must not be created, got %d err=%v", spamClubs, err)
	}

	// Recently dealt with shows each outcome; Lee is still waiting.
	queue = adminWorkspaceHandlerRequest(t, router, adminID, "GET", "/admin/juniors/access-requests", nil)
	assertAdminWorkspaceHandlerHTML(t, queue, []string{"Approved and invited", "Declined", "Not a real club", "Lee Mistaken", "An invitation for this club is already waiting to be accepted."}, nil)
	if count, err := svc.CountPendingAccessRequests(ctx, staff); err != nil || count != 1 {
		t.Fatalf("expected Lee's request still pending, got %d err=%v", count, err)
	}
}

// When junior email is not set up, requests from recorded Junior Leads still
// wait safely in the staff queue instead of failing.
func TestJuniorSelfServiceRegistrationQueuesWithoutEmailPostgres(t *testing.T) {
	ctx, pool := newAdminWorkspaceMigratedDB(t)
	t.Setenv("SUPER_ADMIN_EMAILS", "")
	t.Setenv("JUNIOR_PORTAL_ENABLED", "true")
	t.Setenv("PUBLIC_BASE_URL", "https://junior.example.invalid")
	t.Setenv("JUNIOR_OUTBOUND_EMAIL_ENABLED", "false")
	adminID, clubA, _ := seedJuniorAccessAdminClub(t, ctx, pool)
	staff := junior.Principal{AdminID: adminID}
	svc := junior.NewService(pool) // no AccessMailer: email is unavailable
	today := time.Now()
	seasonID, err := svc.SaveSeason(ctx, staff, junior.SeasonInput{Name: "Open Season", StartDate: today.AddDate(0, -1, 0), EndDate: today.AddDate(0, 8, 0), State: "open"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveContact(ctx, staff, junior.ContactInput{ClubID: clubA, SeasonID: seasonID, FullName: "Robin Recorded", Email: "robin@example.invalid", Role: "junior_lead", StartsOn: today}); err != nil {
		t.Fatal(err)
	}
	outcome, err := svc.SubmitAccessRequest(ctx, junior.AccessRequestInput{ClubID: clubA, FullName: "Robin Recorded", Email: "robin@example.invalid"})
	if err != nil || outcome != junior.AccessRequestQueued {
		t.Fatalf("expected the request to be queued, got %q err=%v", outcome, err)
	}
	pending, err := svc.ListAccessRequests(ctx, staff, true)
	if err != nil || len(pending) != 1 || !pending[0].LeadContactMatch {
		t.Fatalf("expected one queued request flagged as matching the recorded lead, got %+v err=%v", pending, err)
	}
	if _, err := svc.ApproveAccessRequest(ctx, staff, pending[0].ID, 0); !errors.Is(err, junior.ErrTransportUnavailable) {
		t.Fatalf("approval must refuse to start while email is unavailable, got %v", err)
	}
	if again, _ := svc.ListAccessRequests(ctx, staff, true); len(again) != 1 {
		t.Fatal("a refused approval must leave the request waiting")
	}
}
