package httpserver

import (
	"cricket-ground-feedback/internal/junior"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// juniorFormBool reads a yes/no/unknown select.
func juniorFormBool(value string) *bool {
	switch value {
	case "yes":
		v := true
		return &v
	case "no":
		v := false
		return &v
	}
	return nil
}

func juniorBoolChoice(v *bool) string {
	if v == nil {
		return ""
	}
	if *v {
		return "yes"
	}
	return "no"
}

// juniorRenderGroundLabels shows the code, the ground's own name and whether
// it is in league use, under the ground name.
func juniorRenderGroundLabels(w http.ResponseWriter, g junior.Ground) {
	if g.Code != "" {
		fmt.Fprintf(w, ` <span class="badge text-bg-light border">%s</span>`, escapeHTML(g.Code))
	}
	if g.LocalName != "" {
		fmt.Fprintf(w, `<br><span class="small text-muted">%s</span>`, escapeHTML(g.LocalName))
	}
	area := strings.Trim(strings.Join([]string{g.Area, g.Borough}, " · "), " ·")
	if area != "" {
		fmt.Fprintf(w, `<br><span class="small text-muted">%s</span>`, escapeHTML(area))
	}
	if g.InLeagueUse != nil && !*g.InLeagueUse {
		fmt.Fprint(w, `<br><span class="badge text-bg-secondary">Not currently used in GMCL competitions</span>`)
	}
	if g.Archived {
		fmt.Fprint(w, `<br><span class="badge text-bg-warning">Archived</span>`)
	}
}

// juniorRenderGroundDirections prints map, what3words and parking details.
func juniorRenderGroundDirections(w http.ResponseWriter, g junior.Ground) {
	maps := g.MapsURL
	if maps == "" {
		maps = "https://www.google.com/maps/search/?api=1&query=" + url.QueryEscape(g.Name+", "+g.Address+", "+g.Postcode)
	}
	fmt.Fprintf(w, `<a href="%s" target="_blank" rel="noopener">Map</a>`, escapeHTML(maps))
	if g.W3WEntrance != "" {
		fmt.Fprintf(w, ` · <a href="%s" target="_blank" rel="noopener">what3words: ground entrance</a>`, escapeHTML(g.W3WEntrance))
	}
	if g.W3WAccess != "" {
		fmt.Fprintf(w, ` · <a href="%s" target="_blank" rel="noopener">what3words: access road</a>`, escapeHTML(g.W3WAccess))
	}
	switch {
	case g.ParkingOnSite != nil && *g.ParkingOnSite:
		fmt.Fprint(w, `<br>Parking at the ground`)
	case g.ParkingOnSite != nil:
		fmt.Fprint(w, `<br>No parking at the ground`)
	}
	if g.ParkingOffSite != "" {
		fmt.Fprintf(w, ` · <a href="%s" target="_blank" rel="noopener">nearby parking (what3words)</a>`, escapeHTML(g.ParkingOffSite))
	}
}

// juniorRenderGroundDetailFields adds the directory fields to the ground editor.
func juniorRenderGroundDetailFields(w http.ResponseWriter, g junior.Ground) {
	choice := func(name, label string, v *bool, yes, no string) {
		fmt.Fprintf(w, `<label class="col-md-4">%s<select class="form-select" name="%s">`, label, name)
		for _, o := range [][2]string{{"", "Not known"}, {"yes", yes}, {"no", no}} {
			sel := ""
			if o[0] == juniorBoolChoice(v) {
				sel = " selected"
			}
			fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, o[0], sel, o[1])
		}
		fmt.Fprint(w, `</select></label>`)
	}
	fmt.Fprintf(w, `<h3 class="h5 mt-3">Directions and contact (optional)</h3><div class="row g-3"><label class="col-md-2">Ground code<input class="form-control" name="code" value="%s" maxlength="8" placeholder="ADL"></label><label class="col-md-4">Ground's own name<input class="form-control" name="local_name" value="%s" maxlength="200" placeholder="e.g. The Clubhouse"></label><label class="col-md-3">Area<input class="form-control" name="area" value="%s" maxlength="100"></label><label class="col-md-3">Borough<input class="form-control" name="borough" value="%s" maxlength="100"></label><label class="col-md-4">Phone<input class="form-control" name="phone" value="%s" maxlength="40"></label><label class="col-md-8">Google Maps link<input class="form-control" name="maps_url" value="%s" maxlength="1000" placeholder="https://..."></label><label class="col-md-6">what3words: ground entrance<input class="form-control" name="w3w_entrance" value="%s" maxlength="1000" placeholder="https://what3words.com/..."></label><label class="col-md-6">what3words: access road<input class="form-control" name="w3w_access" value="%s" maxlength="1000"></label>`,
		escapeHTML(g.Code), escapeHTML(g.LocalName), escapeHTML(g.Area), escapeHTML(g.Borough), escapeHTML(g.Phone), escapeHTML(g.MapsURL), escapeHTML(g.W3WEntrance), escapeHTML(g.W3WAccess))
	choice("parking_on_site", "Parking at the ground", g.ParkingOnSite, "Yes", "No")
	fmt.Fprintf(w, `<label class="col-md-4">Nearby parking (what3words link)<input class="form-control" name="parking_off_site" value="%s" maxlength="1000"></label>`, escapeHTML(g.ParkingOffSite))
	choice("in_league_use", "Used in GMCL competitions", g.InLeagueUse, "Yes", "No")
	fmt.Fprint(w, `</div>`)
}

func juniorClubSelect(w http.ResponseWriter, name, placeholder string, clubs []junior.ClubChoice, preferred []junior.GroundClub) {
	fmt.Fprintf(w, `<select class="form-select form-select-sm" name="%s" required><option value="">%s</option>`, escapeHTML(name), escapeHTML(placeholder))
	if len(preferred) > 0 {
		fmt.Fprint(w, `<optgroup label="Possible matches">`)
		for _, c := range preferred {
			fmt.Fprintf(w, `<option value="%d">%s</option>`, c.ID, escapeHTML(c.Name))
		}
		fmt.Fprint(w, `</optgroup><optgroup label="All clubs">`)
	}
	for _, c := range clubs {
		fmt.Fprintf(w, `<option value="%d">%s</option>`, c.ID, escapeHTML(c.Name))
	}
	if len(preferred) > 0 {
		fmt.Fprint(w, `</optgroup>`)
	}
	fmt.Fprint(w, `</select>`)
}

// juniorRenderGroundClubLinks lets staff add or remove clubs on one ground.
func juniorRenderGroundClubLinks(w http.ResponseWriter, r *http.Request, g junior.Ground, clubs []junior.ClubChoice) {
	fmt.Fprintf(w, `<hr><h3 class="h5" id="ground-clubs">Clubs that play at %s</h3><ul class="list-group mb-3">`, escapeHTML(g.Name))
	for _, c := range g.Clubs {
		fmt.Fprintf(w, `<li class="list-group-item d-flex justify-content-between align-items-center"><a href="/admin/juniors/clubs/%d">%s</a><form method="POST" class="m-0">`, c.ID, escapeHTML(c.Name))
		juniorFixtureCSRF(w, r)
		fmt.Fprintf(w, `<input type="hidden" name="action" value="unlink_club"><input type="hidden" name="ground_id" value="%d"><input type="hidden" name="club_id" value="%d"><button class="btn btn-sm btn-outline-danger">Remove club</button></form></li>`, g.ID, c.ID)
	}
	if len(g.Clubs) == 0 {
		fmt.Fprint(w, `<li class="list-group-item text-muted">No club linked yet.</li>`)
	}
	fmt.Fprint(w, `</ul><form method="POST" class="d-flex flex-wrap gap-2 align-items-end">`)
	juniorFixtureCSRF(w, r)
	fmt.Fprintf(w, `<input type="hidden" name="action" value="link_club"><input type="hidden" name="ground_id" value="%d"><label>Add a club`, g.ID)
	juniorClubSelect(w, "club_id", "Choose club", clubs, nil)
	fmt.Fprint(w, `</label><button class="btn btn-sm btn-outline-primary">Link club to this ground</button></form><p class="small text-muted mt-2">Removing a club only removes the link. The ground and its booking history are kept.</p>`)
}

// juniorRenderGroundImportReview lists spreadsheet club rows that could not be
// linked to exactly one club automatically.
func juniorRenderGroundImportReview(w http.ResponseWriter, r *http.Request, rows []junior.GroundImportRow, clubs []junior.ClubChoice) {
	if len(rows) == 0 {
		return
	}
	fmt.Fprintf(w, `<section class="card mb-4 border-warning" id="ground-import-review"><div class="card-body"><h2 class="h4">Grounds list: %d club row(s) to check</h2><p>These clubs are in the league grounds list but did not match exactly one club in this system. Choose the right club to link its ground, or choose <em>Not one of our clubs</em> to clear the row. Nothing is linked until you choose.</p>`, len(rows))
	fmt.Fprint(w, `<form method="POST" class="mb-3">`)
	juniorFixtureCSRF(w, r)
	fmt.Fprint(w, `<input type="hidden" name="action" value="recheck_import"><button class="btn btn-sm btn-outline-secondary">Check club names again</button> <span class="small text-muted">Use this after adding a club; exact name matches are linked automatically.</span></form><div class="table-responsive"><table class="table table-sm"><thead><tr><th>Name in grounds list</th><th>Ground</th><th>Why it needs checking</th><th>Decision</th></tr></thead><tbody>`)
	for _, row := range rows {
		why := "No club with this name in the system"
		if row.Status == "ambiguous" {
			names := []string{}
			for _, c := range row.Candidates {
				names = append(names, c.Name)
			}
			why = "More than one club matches: " + strings.Join(names, ", ")
		}
		if row.Note != "" {
			why += ". " + row.Note
		}
		fmt.Fprintf(w, `<tr><td>%s</td><td><a href="/admin/juniors/grounds?edit=%d#ground-editor">%s</a><br><span class="small">%s</span></td><td class="small">%s</td><td><form method="POST" class="d-flex flex-wrap gap-1">`, escapeHTML(row.ClubLabel), row.GroundID, escapeHTML(row.GroundName), escapeHTML(row.Postcode), escapeHTML(why))
		juniorFixtureCSRF(w, r)
		fmt.Fprintf(w, `<input type="hidden" name="action" value="resolve_import"><input type="hidden" name="import_id" value="%d">`, row.ID)
		juniorClubSelect(w, "club_id", "Choose club", clubs, row.Candidates)
		fmt.Fprint(w, `<button class="btn btn-sm btn-primary">Link</button></form><form method="POST" class="mt-1">`)
		juniorFixtureCSRF(w, r)
		fmt.Fprintf(w, `<input type="hidden" name="action" value="resolve_import"><input type="hidden" name="import_id" value="%d"><input type="hidden" name="club_id" value="0"><button class="btn btn-sm btn-link p-0">Not one of our clubs</button></form></td></tr>`, row.ID)
	}
	fmt.Fprint(w, `</tbody></table></div></div></section>`)
}

// juniorRenderClubGrounds is the Grounds card on a club page.
func juniorRenderClubGrounds(w http.ResponseWriter, grounds []junior.Ground, staff bool) {
	fmt.Fprint(w, `<section class="card mb-4" id="club-grounds"><div class="card-body"><h2 class="h4">Grounds</h2>`)
	if len(grounds) == 0 {
		fmt.Fprint(w, `<p class="text-muted">No ground is linked to this club yet.`)
		if staff {
			fmt.Fprint(w, ` Link one from <a href="/admin/juniors/grounds">Grounds and clashes</a>.`)
		} else {
			fmt.Fprint(w, ` Contact the league if your ground details are missing.`)
		}
		fmt.Fprint(w, `</p></div></section>`)
		return
	}
	fmt.Fprint(w, `<ul class="list-group list-group-flush">`)
	for _, g := range grounds {
		fmt.Fprint(w, `<li class="list-group-item">`)
		if staff {
			fmt.Fprintf(w, `<strong><a href="/admin/juniors/grounds?edit=%d#ground-editor">%s</a></strong>`, g.ID, escapeHTML(g.Name))
		} else {
			fmt.Fprintf(w, `<strong>%s</strong>`, escapeHTML(g.Name))
		}
		juniorRenderGroundLabels(w, g)
		fmt.Fprintf(w, `<br>%s, <strong>%s</strong>`, escapeHTML(g.Address), escapeHTML(g.Postcode))
		if g.Phone != "" {
			fmt.Fprintf(w, ` · Tel %s`, escapeHTML(g.Phone))
		}
		others := []string{}
		for _, c := range g.Clubs {
			others = append(others, c.Name)
		}
		if len(others) > 1 {
			fmt.Fprintf(w, `<br><span class="small text-muted">Shared by %s</span>`, escapeHTML(strings.Join(others, ", ")))
		}
		fmt.Fprint(w, `<div class="small mt-1">`)
		juniorRenderGroundDirections(w, g)
		fmt.Fprint(w, `</div></li>`)
	}
	fmt.Fprint(w, `</ul><p class="small text-muted mt-2">Ground details come from the league grounds list. Please tell the league if anything is out of date.</p></div></section>`)
}
