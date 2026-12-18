package httpserver

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"cricket-ground-feedback/internal/junior"
)

func juniorRenderRegistrationPlan(w http.ResponseWriter, plan junior.RegistrationPlan) {
	fmt.Fprintf(w, `<p><strong>Season participation:</strong> %s</p>`, escapeHTML(plan.ParticipationEffect))
	if len(plan.Contacts) > 0 {
		fmt.Fprint(w, `<h3 class="h5 mt-3">Club contacts</h3><div class="table-responsive"><table class="table table-sm"><thead><tr><th>Name</th><th>Email</th><th>Phone</th><th>Role</th><th>Action</th></tr></thead><tbody>`)
		for _, c := range plan.Contacts {
			role := junior.RoleLabel(c.Role)
			if c.AgeGroup != "" {
				role += " (" + c.AgeGroup + ")"
			}
			fmt.Fprintf(w, `<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>`, escapeHTML(c.FullName), escapeHTML(c.Email), escapeHTML(c.Phone), escapeHTML(role), escapeHTML(c.Effect))
		}
		fmt.Fprint(w, `</tbody></table></div>`)
	}
	if len(plan.Grounds) > 0 {
		fmt.Fprint(w, `<h3 class="h5 mt-3">Home grounds</h3><div class="table-responsive"><table class="table table-sm"><thead><tr><th>Ground</th><th>Address &amp; postcode</th><th>Notes</th><th>Action</th></tr></thead><tbody>`)
		for _, g := range plan.Grounds {
			fmt.Fprintf(w, `<tr><td>%s</td><td>%s, %s</td><td style="white-space:pre-wrap">%s</td><td>%s</td></tr>`, escapeHTML(g.Name), escapeHTML(g.Address), escapeHTML(g.Postcode), escapeHTML(g.LayoutNotes), escapeHTML(g.Effect))
		}
		fmt.Fprint(w, `</tbody></table></div>`)
	}
	if len(plan.Teams) > 0 {
		fmt.Fprint(w, `<h3 class="h5 mt-3">Teams and league allocation</h3>`)
		juniorRenderTeamPlan(w, plan.Teams)
	}
}

func juniorRenderRegistrationCard(w http.ResponseWriter, r *http.Request, p junior.Principal, clubID int32, seasonID int64, data junior.ClubWorkspace) {
	if data.Registration == nil || data.Registration.Assignment == nil {
		return
	}
	a := *data.Registration.Assignment
	staff := p.AdminID > 0 && !p.ReadOnly
	status := junior.FormAssignmentStatus(a, time.Now())
	href := fmt.Sprintf("/junior/forms/%d", a.ID)
	if staff {
		href = fmt.Sprintf("/admin/juniors/forms/assignments/%d", a.ID)
	} else if p.ReadOnly {
		href = fmt.Sprintf("/admin/juniors/clubs/%d/preview?view=forms&assignment_id=%d", clubID, a.ID)
	}
	fmt.Fprintf(w, `<section class="card mb-4 border-primary" id="club-registration"><div class="card-header d-flex flex-wrap justify-content-between align-items-center gap-2"><strong>Season registration · %s</strong><span class="badge text-bg-primary">%s</span></div><div class="card-body">`, escapeHTML(a.Title), escapeHTML(status))
	if a.Status == "assigned" || a.Status == "returned" {
		if staff {
			fmt.Fprintf(w, `<p class="mb-2">This club has not completed its season registration form yet. Its club portal is gated to this form until submitted.</p><a class="btn btn-outline-primary btn-sm" href="%s">Open registration assignment</a>`, escapeHTML(href))
		} else {
			fmt.Fprintf(w, `<p class="mb-2">Complete and submit your club registration form to unlock the rest of your portal.</p><a class="btn btn-primary btn-sm" href="%s">Continue registration form</a>`, escapeHTML(href))
		}
	} else {
		submittedText := ""
		if a.SubmittedAt != nil {
			submittedText = " · submitted " + a.SubmittedAt.In(juniorLondon()).Format("2 Jan 2006 15:04 MST")
		}
		fmt.Fprintf(w, `<p class="small text-muted">Receipt %d%s</p>`, a.SubmissionID, escapeHTML(submittedText))
		if staff && a.Status == "submitted" {
			fmt.Fprintf(w, `<p><a class="btn btn-primary btn-sm" href="/admin/juniors/forms/assignments/%d/registration">Review registration and sync club details</a> <a class="btn btn-outline-secondary btn-sm" href="%s">Open full submission</a></p>`, a.ID, escapeHTML(href))
		} else {
			fmt.Fprintf(w, `<p><a class="btn btn-outline-secondary btn-sm" href="%s">View full registration form &amp; history</a></p>`, escapeHTML(href))
		}
		if data.Registration.Approval != nil {
			approvedLabel := ""
			if data.Registration.ApprovedAt != nil {
				approvedLabel = " (" + data.Registration.ApprovedAt.In(juniorLondon()).Format("2 Jan 2006 15:04 MST") + ")"
			}
			fmt.Fprintf(w, `<details class="mb-3"><summary><strong>Approved registration sync summary%s</strong></summary><div class="pt-2">`, escapeHTML(approvedLabel))
			juniorRenderRegistrationPlan(w, *data.Registration.Approval)
			fmt.Fprint(w, `</div></details>`)
		}
		fmt.Fprint(w, `<details open><summary><strong>Saved club registration details</strong></summary><div class="pt-2">`)
		juniorRenderFormValues(w, a.Fields, a.SubmittedValues)
		fmt.Fprint(w, `</div></details>`)
	}
	fmt.Fprint(w, `</div></section>`)
}

func (s *Server) handleJuniorRegistrationApproval() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := s.juniorPrincipal(r)
		if p.AdminID < 1 || p.ReadOnly {
			juniorHTTPError(w, r, junior.ErrForbidden)
			return
		}
		svc := junior.NewService(s.DB)
		id := juniorFormPathID(r, "assignmentID")
		a, err := svc.FormAssignment(r.Context(), p, id)
		if err != nil {
			juniorHTTPError(w, r, err)
			return
		}
		if !junior.RequiresRegistrationApproval(a) && !junior.HasTeamEntries(a.Fields) {
			http.Redirect(w, r, juniorFormLink(p, id), http.StatusSeeOther)
			return
		}
		hasTeams := junior.HasTeamEntries(a.Fields)
		var teamEntries []junior.TeamEntry
		if hasTeams {
			teamEntries, err = junior.AssignmentTeamEntries(a)
			if err != nil {
				juniorHTTPError(w, r, err)
				return
			}
		}
		contactEntries, _, err := junior.AssignmentRegistrationContacts(a)
		if err != nil {
			juniorHTTPError(w, r, err)
			return
		}
		groundEntries, _, err := junior.AssignmentRegistrationGrounds(a)
		if err != nil {
			juniorHTTPError(w, r, err)
			return
		}

		choices := make([]int64, len(teamEntries))
		groundDecisions := make([]junior.RegistrationGroundDecision, len(groundEntries))
		var plan junior.RegistrationPlan

		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
			if err = r.ParseForm(); err != nil {
				juniorHTTPError(w, r, junior.ErrValidation)
				return
			}
			for i := range teamEntries {
				choices[i], err = strconv.ParseInt(r.FormValue(fmt.Sprintf("competition_%d", i)), 10, 64)
				if err != nil || choices[i] < 1 {
					juniorHTTPError(w, r, fmt.Errorf("%w: choose a league for every team", junior.ErrValidation))
					return
				}
			}
			for i := range groundEntries {
				save := r.FormValue(fmt.Sprintf("ground_%d_save", i)) == "1"
				confirmed := r.FormValue(fmt.Sprintf("ground_%d_confirmed", i)) == "1"
				layout := junior.GroundLayout{}
				for _, age := range junior.GroundAges {
					raw := r.FormValue(fmt.Sprintf("ground_%d_age_%s", i, age))
					if raw == "" {
						continue
					}
					n, e := strconv.Atoi(raw)
					if e != nil || n < 0 || n > 10 {
						juniorHTTPError(w, r, fmt.Errorf("%w: enter valid ground layout game counts (0 to 10)", junior.ErrValidation))
						return
					}
					if n > 0 {
						layout[age] = n
					}
				}
				var layouts []junior.GroundLayout
				if len(layout) > 0 {
					layouts = []junior.GroundLayout{layout}
				}
				groundDecisions[i] = junior.RegistrationGroundDecision{
					Save:           save,
					RulesConfirmed: confirmed,
					Layouts:        layouts,
				}
			}
			sub := juniorFixtureFormID(r, "submission_id")
			input := junior.RegistrationApprovalInput{Competitions: choices, GroundDecisions: groundDecisions}
			switch r.FormValue("action") {
			case "approve":
				err = svc.ApproveRegistration(r.Context(), p, id, sub, input, r.FormValue("preview_hash"))
				if err != nil {
					juniorHTTPError(w, r, err)
					return
				}
				http.Redirect(w, r, juniorFormLink(p, id)+"?success=Club+registration+approved+and+saved+to+the+club+record.", http.StatusSeeOther)
				return
			case "preview":
				plan, err = svc.PreviewRegistration(r.Context(), p, id, sub, input)
			default:
				err = junior.ErrValidation
			}
			if err != nil {
				juniorHTTPError(w, r, err)
				return
			}
		}
		if a.Status != "submitted" {
			http.Redirect(w, r, juniorFormLink(p, id), http.StatusSeeOther)
			return
		}
		competitions, err := svc.ListCompetitions(r.Context(), p, a.SeasonID)
		if err != nil {
			juniorHTTPError(w, r, err)
			return
		}
		s.juniorPageStart(w, r, "Review club registration and sync details")
		defer juniorPageEnd(w)
		fmt.Fprintf(w, `<p>%s · %s · submission receipt %d</p><p><a href="%s">Back to response / return for changes</a></p><p>Review the submitted registration details below. Preview the exact club record changes (season participation, contacts, grounds and leagues), then approve atomically.</p>`, escapeHTML(a.Club), escapeHTML(a.Title), a.SubmissionID, escapeHTML(juniorFormLink(p, id)))

		if plan.Hash != "" {
			fmt.Fprint(w, `<section class="card border-success mb-4"><div class="card-header"><strong>Approval preview</strong></div><div class="card-body">`)
			juniorRenderRegistrationPlan(w, plan)
			fmt.Fprint(w, `<form method="POST" class="mt-3">`)
			juniorFixtureCSRF(w, r)
			fmt.Fprintf(w, `<input type="hidden" name="submission_id" value="%d"><input type="hidden" name="preview_hash" value="%s">`, a.SubmissionID, plan.Hash)
			for i, c := range choices {
				fmt.Fprintf(w, `<input type="hidden" name="competition_%d" value="%d">`, i, c)
			}
			for i, d := range groundDecisions {
				if d.Save {
					fmt.Fprintf(w, `<input type="hidden" name="ground_%d_save" value="1">`, i)
				}
				if d.RulesConfirmed {
					fmt.Fprintf(w, `<input type="hidden" name="ground_%d_confirmed" value="1">`, i)
				}
				if len(d.Layouts) > 0 {
					for _, age := range junior.GroundAges {
						if n := d.Layouts[0][age]; n > 0 {
							fmt.Fprintf(w, `<input type="hidden" name="ground_%d_age_%s" value="%d">`, i, age, n)
						}
					}
				}
			}
			fmt.Fprint(w, `<p>Confirming saves all reviewed details to the club record, completes the registration form and unlocks team management for the club.</p><button class="btn btn-success" name="action" value="approve">Approve registration and save to club record</button></form></div></section>`)
		}

		fmt.Fprint(w, `<form method="POST">`)
		juniorFixtureCSRF(w, r)
		fmt.Fprintf(w, `<input type="hidden" name="submission_id" value="%d">`, a.SubmissionID)

		if len(contactEntries) > 0 {
			fmt.Fprint(w, `<section class="card mb-3"><div class="card-header">Club contacts to sync</div><div class="card-body"><ul class="mb-0">`)
			for _, c := range contactEntries {
				role := junior.RoleLabel(c.Role)
				if c.AgeGroup != "" {
					role += " (" + c.AgeGroup + ")"
				}
				fmt.Fprintf(w, `<li><strong>%s</strong> · %s · %s · %s</li>`, escapeHTML(c.FullName), escapeHTML(role), escapeHTML(c.Email), escapeHTML(c.Phone))
			}
			fmt.Fprint(w, `</ul><p class="small text-muted mt-2 mb-0">Contacts are matched by email or name to avoid duplicates. Contact roles never create portal logins.</p></div></section>`)
		}

		if len(groundEntries) > 0 {
			fmt.Fprint(w, `<section class="card mb-3"><div class="card-header">Home grounds submitted</div><div class="card-body"><p class="small text-muted">Choose whether to add each new ground to the saved grounds directory now (requires confirming at least one simultaneous pitch layout) or keep it on the registration receipt only.</p><p class="small text-muted">Enter how many games of each age can be played <strong>at the same time</strong> in one layout, using the club's note as a guide. Only one layout fits here. If the club gave more than one ("2 U11 or 1 U15"), enter the first one now, then add the others as extra rows on the Grounds page after approval.</p>`)
			for i, g := range groundEntries {
				dec := groundDecisions[i]
				saveChecked := ""
				if dec.Save {
					saveChecked = " checked"
				}
				confChecked := ""
				if dec.RulesConfirmed {
					confChecked = " checked"
				}
				fmt.Fprintf(w, `<div class="border rounded p-3 mb-3"><p class="mb-1"><strong>%s</strong> — %s, %s</p>`, escapeHTML(g.Name), escapeHTML(g.Address), escapeHTML(g.Postcode))
				if g.LayoutNotes != "" {
					fmt.Fprintf(w, `<p class="small text-muted mb-2">Club notes: <span style="white-space:pre-wrap">%s</span></p>`, escapeHTML(g.LayoutNotes))
				}
				fmt.Fprintf(w, `<label class="form-check mb-2"><input class="form-check-input" type="checkbox" name="ground_%d_save" value="1"%s> Add to saved grounds directory on approval</label><div class="row g-2 mb-2">`, i, saveChecked)
				for _, age := range junior.GroundAges {
					val := ""
					if len(dec.Layouts) > 0 && dec.Layouts[0][age] > 0 {
						val = strconv.Itoa(dec.Layouts[0][age])
					}
					fmt.Fprintf(w, `<label class="col-4 col-md-2">%s games<input class="form-control form-control-sm" type="number" min="0" max="10" name="ground_%d_age_%s" value="%s"></label>`, age, i, age, val)
				}
				fmt.Fprintf(w, `</div><label class="form-check"><input class="form-check-input" type="checkbox" name="ground_%d_confirmed" value="1"%s> I confirm these ground details and simultaneous pitch layout</label></div>`, i, confChecked)
			}
			fmt.Fprint(w, `</div></section>`)
		}

		if len(teamEntries) > 0 {
			fmt.Fprint(w, `<section class="card mb-3"><div class="card-header">Teams and league choices</div><div class="card-body">`)
			for i, entry := range teamEntries {
				fmt.Fprintf(w, `<p class="mb-1"><strong>Requested grade:</strong> %s · <strong>Zone:</strong> %s<br><span style="white-space:pre-wrap">%s</span></p>`, escapeHTML(entry.RequestedGrade), escapeHTML(entry.Zone), escapeHTML(entry.GradingNotes))
				fmt.Fprintf(w, `<label class="d-block mb-3">%s · %s<select class="form-select" name="competition_%d" required><option value="">Choose league / division</option>`, escapeHTML(entry.Name), escapeHTML(entry.AgeGroup), i)
				for _, c := range competitions {
					if c.AgeGroup != entry.AgeGroup || c.SeasonState != "open" {
						continue
					}
					sel := ""
					if choices[i] == c.ID {
						sel = " selected"
					}
					fmt.Fprintf(w, `<option value="%d"%s>%s · %s · %s</option>`, c.ID, sel, escapeHTML(c.Name), escapeHTML(c.AgeGroup), escapeHTML(c.Division))
				}
				fmt.Fprint(w, `</select></label>`)
			}
			fmt.Fprint(w, `<p class="small text-muted mb-0">If no appropriate league is listed, create it under Competitions and fixtures in this season, then return here.</p></div></section>`)
		}

		fmt.Fprint(w, `<button class="btn btn-primary" name="action" value="preview">Preview club registration sync</button></form>`)
		fmt.Fprint(w, `<section class="card mt-4"><div class="card-header">All submitted answers</div><div class="card-body">`)
		juniorRenderFormValues(w, a.Fields, a.SubmittedValues)
		fmt.Fprint(w, `</div></section>`)
	}
}
