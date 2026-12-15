package httpserver

import (
	"context"
	"cricket-ground-feedback/internal/db"
	"cricket-ground-feedback/internal/junior"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// clearImportedLeagueGrounds removes the grounds added by the league grounds
// import migration, for tests that build their own fictional venue list.
func clearImportedLeagueGrounds(t *testing.T, ctx context.Context, pool *db.Pool) {
	t.Helper()
	if _, err := pool.Exec(ctx, `DELETE FROM grounds WHERE source LIKE 'GMCL grounds list%'`); err != nil {
		t.Fatal(err)
	}
}

func TestLeagueGroundsImportAndClubLinksPostgres(t *testing.T) {
	ctx, pool := newAdminWorkspaceMigratedDB(t)
	t.Setenv("JUNIOR_PORTAL_ENABLED", "true")
	t.Setenv("ADMIN_SESSION_SECRET", "synthetic-grounds-directory-secret")
	adminID, clubA, _ := seedJuniorAccessAdminClub(t, ctx, pool)
	p := junior.Principal{AdminID: adminID}
	svc := junior.NewService(pool)

	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM grounds WHERE code IS NOT NULL`).Scan(&count); err != nil || count != 92 {
		t.Fatalf("imported coded grounds = %d, %v", count, err)
	}
	var key string
	for name, want := range map[string]string{"Blackley CC, Lancs": "blackley", "Micklehurst Cricket & Social Club": "micklehurst", "Astley & Tyldesley CC": "astleyandtyldesley", "Hadfield St Andrew's CC": "hadfieldstandrews", "Friends Sporting Club": "friends", "Cricket Club": ""} {
		if err := pool.QueryRow(ctx, `SELECT ground_club_match_key($1)`, name).Scan(&key); err != nil || key != want {
			t.Fatalf("match key %q = %q, want %q (%v)", name, key, want, err)
		}
	}

	// The test database had no league clubs when the migration ran, so every
	// row waits for review. Adding clubs and checking again links exact
	// matches and leaves clubs with two possible records for a person.
	review, err := svc.GroundImportReview(ctx, p)
	if err != nil || len(review) < 90 {
		t.Fatalf("review rows %d %v", len(review), err)
	}
	var adlington, flixtonA, flixtonB int32
	for name, id := range map[string]*int32{"Adlington CC": &adlington, "Flixton CC": &flixtonA, "flixton": &flixtonB} {
		if err = pool.QueryRow(ctx, `INSERT INTO clubs(name) VALUES($1) RETURNING id`, name).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	linked, err := svc.RecheckGroundImport(ctx, p)
	if err != nil || linked != 1 {
		t.Fatalf("recheck linked %d %v", linked, err)
	}
	grounds, err := svc.ClubGrounds(ctx, p, adlington)
	if err != nil || len(grounds) != 1 || grounds[0].Code != "ADL" || grounds[0].Postcode != "PR7 4HD" || grounds[0].W3WEntrance != "https://what3words.com/square.quickly.finishers" {
		t.Fatalf("Adlington grounds %+v %v", grounds, err)
	}
	review, _ = svc.GroundImportReview(ctx, p)
	var flixtonRow junior.GroundImportRow
	for _, row := range review {
		if row.ClubLabel == "Flixton CandSC" {
			flixtonRow = row
		}
	}
	if flixtonRow.Status != "ambiguous" || len(flixtonRow.Candidates) != 2 {
		t.Fatalf("Flixton row %+v", flixtonRow)
	}

	// A club portal user can read its own grounds but not manage links.
	if _, err = svc.ClubGrounds(ctx, junior.Principal{ClubID: clubA, ReadOnly: true}, adlington); err == nil {
		t.Fatal("another club's grounds were readable")
	}
	if err = svc.LinkClubGround(ctx, junior.Principal{ClubID: adlington, ReadOnly: true}, adlington, grounds[0].ID); err == nil {
		t.Fatal("club user changed ground links")
	}

	server := &Server{DB: pool, LondonLoc: juniorLondon()}
	router := chi.NewRouter()
	router.Mount("/admin", server.adminRouter())
	post := func(form url.Values) int {
		t.Helper()
		form.Set("csrf_token", "synthetic-csrf-token")
		response := adminWorkspaceHandlerRequest(t, router, adminID, "POST", "/admin/juniors/grounds", form)
		if response.Code >= 400 {
			t.Fatalf("POST %v: %d %s", form, response.Code, response.Body.String())
		}
		return response.Code
	}
	post(url.Values{"action": {"resolve_import"}, "import_id": {fmt.Sprint(flixtonRow.ID)}, "club_id": {fmt.Sprint(flixtonA)}})
	flixton, err := svc.ClubGrounds(ctx, p, flixtonA)
	if err != nil || len(flixton) != 1 || flixton[0].Code != "FLX" {
		t.Fatalf("Flixton link %+v %v", flixton, err)
	}
	// Shared ground: link a second club to the same venue, then remove it.
	post(url.Values{"action": {"link_club"}, "ground_id": {fmt.Sprint(flixton[0].ID)}, "club_id": {fmt.Sprint(clubA)}})
	page := adminWorkspaceHandlerRequest(t, router, adminID, "GET", fmt.Sprintf("/admin/juniors/clubs/%d", clubA), nil)
	body := page.Body.String()
	if page.Code != 200 || !strings.Contains(body, `id="club-grounds"`) || !strings.Contains(body, "Flixton Cricket and Sports Club") || !strings.Contains(body, "Shared by") {
		t.Fatalf("club page grounds %d: %s", page.Code, body)
	}
	captureAdminWorkspaceHandlerHTML(t, "club-grounds", body)
	post(url.Values{"action": {"unlink_club"}, "ground_id": {fmt.Sprint(flixton[0].ID)}, "club_id": {fmt.Sprint(clubA)}})
	if left, _ := svc.ClubGrounds(ctx, p, clubA); len(left) != 0 {
		t.Fatalf("unlink kept %+v", left)
	}

	page = adminWorkspaceHandlerRequest(t, router, adminID, "GET", "/admin/juniors/grounds?q=adlington", nil)
	body = page.Body.String()
	if page.Code != 200 || !strings.Contains(body, "Adlington Cricket Club") || !strings.Contains(body, "Not confirmed (one game at a time)") || !strings.Contains(body, `id="ground-import-review"`) || !strings.Contains(body, "https://what3words.com/square.quickly.finishers") {
		t.Fatalf("grounds page %d: %s", page.Code, body)
	}
	captureAdminWorkspaceHandlerHTML(t, "grounds-directory", body)

	// Editing an imported ground keeps its directory details and needs no layouts.
	g := grounds[0]
	g.RulesConfirmed = true
	g.Phone = "01257 000000"
	g.W3WAccess = "what3words.com/one.two.three"
	if _, err = svc.SaveGround(ctx, p, g); err != nil {
		t.Fatal(err)
	}
	grounds, _ = svc.ClubGrounds(ctx, p, adlington)
	if grounds[0].Phone != "01257 000000" || grounds[0].W3WAccess != "https://what3words.com/one.two.three" || grounds[0].Code != "ADL" {
		t.Fatalf("edited ground %+v", grounds[0])
	}
	g = grounds[0]
	g.RulesConfirmed = true
	g.MapsURL = "javascript:alert(1)"
	if _, err = svc.SaveGround(ctx, p, g); err == nil {
		t.Fatal("unsafe map link accepted")
	}
}

func TestGroundWithoutLayoutsIsOneGameAtATime(t *testing.T) {
	base := junior.Fixture{CompetitionID: 1, GroundID: 7, GroundName: "Imported Ground", MatchDate: "2027-05-01", StartTime: "10:00", DurationMinutes: 60, AgeGroup: "U11"}
	one := base
	one.ID = 1
	issues := junior.CheckGroundLayouts([]junior.Fixture{one}, nil)
	if len(issues) != 1 || issues[0].Code != "layouts_unconfirmed" || issues[0].Blocking {
		t.Fatalf("single fixture issues %+v", issues)
	}
	two := base
	two.ID = 2
	issues = junior.CheckGroundLayouts([]junior.Fixture{one, two}, nil)
	clash := false
	for _, issue := range issues {
		if issue.Code == "ground_clash" && issue.Blocking && strings.Contains(issue.Message, "one game at a time") {
			clash = true
		}
	}
	if !clash {
		t.Fatalf("overlapping fixtures at an unconfirmed ground did not clash: %+v", issues)
	}
}
