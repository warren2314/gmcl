package httpserver

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"cricket-ground-feedback/internal/junior"
	"cricket-ground-feedback/internal/middleware"
)

// juniorNewClubChoice is the club-list value for "my club isn't listed".
const juniorNewClubChoice = "new"

// ---------------------------------------------------------------------------
// Public page: a volunteer registers their club for the junior portal.
// ---------------------------------------------------------------------------

type juniorRegisterFormState struct {
	Club, NewClubName, FullName, Email, Phone, ClubRole, Notes string
	Error                                                      string
}

func (s *Server) handleJuniorRegisterGet() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.writeJuniorRegisterPage(w, r, juniorRegisterFormState{}, http.StatusOK)
	}
}

func (s *Server) handleJuniorRegisterPost() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			juniorHTTPError(w, r, junior.ErrValidation)
			return
		}
		state := juniorRegisterFormState{
			Club:        strings.TrimSpace(r.FormValue("club_id")),
			NewClubName: r.FormValue("new_club_name"),
			FullName:    r.FormValue("full_name"),
			Email:       r.FormValue("email"),
			Phone:       r.FormValue("phone"),
			ClubRole:    r.FormValue("club_role"),
			Notes:       r.FormValue("notes"),
		}
		in := junior.AccessRequestInput{FullName: state.FullName, Email: state.Email, Phone: state.Phone, ClubRole: state.ClubRole, Notes: state.Notes}
		switch state.Club {
		case "":
			state.Error = "Choose your club from the list, or choose \"My club isn't listed\"."
		case juniorNewClubChoice:
			in.NewClubName = state.NewClubName
			if strings.TrimSpace(in.NewClubName) == "" {
				state.Error = "Enter your club's name in the \"New club name\" box."
			}
		default:
			id, err := strconv.ParseInt(state.Club, 10, 32)
			if err != nil || id <= 0 {
				state.Error = "Choose your club from the list."
			}
			in.ClubID = int32(id)
		}
		if state.Error == "" && r.FormValue("consent") != "1" {
			state.Error = "Please tick the box to confirm the league may use these details to check your request."
		}
		if state.Error != "" {
			s.writeJuniorRegisterPage(w, r, state, http.StatusBadRequest)
			return
		}
		outcome, err := s.juniorAccessService().SubmitAccessRequest(r.Context(), in)
		if err != nil {
			if errors.Is(err, junior.ErrValidation) {
				state.Error = strings.TrimPrefix(err.Error(), junior.ErrValidation.Error()+": ")
				s.writeJuniorRegisterPage(w, r, state, http.StatusBadRequest)
				return
			}
			juniorHTTPError(w, r, err)
			return
		}
		slog.Info("junior access request received", "outcome", outcome)
		juniorAccessPageStart(w, "Thank you — request received")
		fmt.Fprint(w, `<p class="lead">We have your request for junior portal access.</p>
<ul>
<li><strong>If your email address is already on our records as your club's Junior Lead</strong>, your invitation email is on its way now.</li>
<li><strong>Otherwise</strong>, the league will check your request and email your invitation once it is approved.</li>
</ul>
<p>The invitation contains a one-use link. Open it, confirm, and you will go straight to your club's registration form. Check your junk folder if nothing arrives.</p>
<a class="btn btn-outline-secondary" href="/junior/login">Go to Junior Lead sign-in</a>`)
		juniorAccessPageEnd(w)
	}
}

func (s *Server) writeJuniorRegisterPage(w http.ResponseWriter, r *http.Request, state juniorRegisterFormState, status int) {
	clubs, err := s.juniorAccessService().PublicClubChoices(r.Context())
	if err != nil {
		juniorHTTPError(w, r, err)
		return
	}
	juniorPrivateResponse(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if status != http.StatusOK {
		// Headers must be written before the body; juniorAccessPageStart
		// only sets headers that are still unwritten.
		w.WriteHeader(status)
	}
	juniorAccessPageStart(w, "Register your club for the junior portal")
	fmt.Fprint(w, `<p class="lead">Use this form if you look after junior cricket at your club and need access to the GMCL junior portal, including clubs that are new to GMCL.</p>
<p>Each club has one Junior Lead login. Once your request is accepted you will receive an email link that takes you straight to your club's registration form.</p>`)
	if state.Error != "" {
		fmt.Fprintf(w, `<div class="alert alert-danger" role="alert">%s</div>`, escapeHTML(state.Error))
	}
	fmt.Fprintf(w, `<form method="POST" action="/junior/register" class="card card-body mb-3"><input type="hidden" name="csrf_token" value="%s">`, escapeHTML(middleware.CSRFToken(r)))
	fmt.Fprint(w, `<fieldset class="mb-3"><legend class="h5">Your club</legend><label class="form-label" for="register-club">Club</label><select class="form-select mb-2" id="register-club" name="club_id" required><option value="">Choose your club…</option>`)
	newSelected := ""
	if state.Club == juniorNewClubChoice {
		newSelected = " selected"
	}
	fmt.Fprintf(w, `<option value="%s"%s>My club isn't listed / new to GMCL junior cricket</option>`, juniorNewClubChoice, newSelected)
	for _, club := range clubs {
		value := strconv.FormatInt(int64(club.ID), 10)
		selected := ""
		if state.Club == value {
			selected = " selected"
		}
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, value, selected, escapeHTML(club.Name))
	}
	fmt.Fprintf(w, `</select><label class="form-label" for="register-new-club">New club name <span class="text-muted">(only if your club isn't listed)</span></label><input class="form-control" id="register-new-club" name="new_club_name" maxlength="200" value="%s"></fieldset>`, escapeHTML(state.NewClubName))
	fmt.Fprintf(w, `<fieldset class="mb-3"><legend class="h5">About you</legend>
<label class="form-label" for="register-name">Full name</label><input class="form-control mb-2" id="register-name" name="full_name" maxlength="200" autocomplete="name" required value="%s">
<label class="form-label" for="register-email">Email address</label><input class="form-control mb-1" id="register-email" name="email" type="email" maxlength="254" autocomplete="email" required value="%s"><div class="form-text mb-2">Your invitation and sign-in links will be sent here. Use the address your club gives the league for its Junior Lead, if it has one.</div>
<label class="form-label" for="register-phone">Phone <span class="text-muted">(optional)</span></label><input class="form-control mb-2" id="register-phone" name="phone" maxlength="80" autocomplete="tel" value="%s">
<label class="form-label" for="register-role">Your role at the club <span class="text-muted">(optional)</span></label><input class="form-control mb-2" id="register-role" name="club_role" maxlength="120" placeholder="For example Junior Lead, Junior Secretary or Chair" value="%s">
<label class="form-label" for="register-notes">Anything the league should know <span class="text-muted">(optional)</span></label><textarea class="form-control" id="register-notes" name="notes" maxlength="1000" rows="3" placeholder="For a new club: where you play and which age groups you run">%s</textarea></fieldset>`,
		escapeHTML(state.FullName), escapeHTML(state.Email), escapeHTML(state.Phone), escapeHTML(state.ClubRole), escapeHTML(state.Notes))
	fmt.Fprint(w, `<label class="form-check mb-3"><input class="form-check-input" type="checkbox" name="consent" value="1" required> I confirm I look after junior cricket at this club, and the league may use these details to check my request and contact me about the junior portal (see the <a href="/privacy">privacy notice</a>).</label>
<div><button class="btn btn-primary">Send request</button></div></form>
<p class="text-muted">Already have access? <a href="/junior/login">Sign in here</a>.</p>`)
	juniorAccessPageEnd(w)
}

// ---------------------------------------------------------------------------
// Club portal: optional contacts step straight after registration.
// ---------------------------------------------------------------------------

func (s *Server) handleJuniorWelcome() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := s.juniorPrincipal(r)
		svc := junior.NewService(s.DB)
		_, seasonID, err := s.juniorRecordSeason(r)
		if err != nil {
			juniorHTTPError(w, r, err)
			return
		}
		profile, err := svc.ClubProfile(r.Context(), p, p.ClubID, seasonID)
		if err != nil {
			juniorHTTPError(w, r, err)
			return
		}
		state := juniorOnboardingForRequest(r)
		formListedContacts := false
		if state.AssignmentID > 0 {
			if assignment, e := svc.FormAssignment(r.Context(), p, state.AssignmentID); e == nil {
				formListedContacts = junior.HasClubContacts(assignment.Fields)
			}
		}
		s.juniorPageStart(w, r, "Welcome — add your club contacts")
		defer juniorPageEnd(w)
		if message := strings.TrimSpace(r.URL.Query().Get("error")); message != "" {
			fmt.Fprintf(w, `<div class="alert alert-danger" role="alert">%s</div>`, escapeHTML(message))
		}
		fmt.Fprint(w, `<ol class="list-inline mb-3" aria-label="Getting started"><li class="list-inline-item"><span class="badge text-bg-success">1</span> Registration form submitted</li><li class="list-inline-item"><span class="badge text-bg-primary">2</span> <strong>Club contacts (optional)</strong></li><li class="list-inline-item"><span class="badge text-bg-secondary">3</span> Your club portal</li></ol>`)
		fmt.Fprint(w, `<p class="lead">Thank you — your registration has been sent to the league.</p><p>Now add the people the league may need to contact, such as your Safeguarding Officer and age-group coaches. Coaches do not need their own login. You can add contacts now, or skip this and do it later from <strong>Contacts and teams</strong>.</p>`)
		if formListedContacts {
			fmt.Fprint(w, `<div class="alert alert-info">Contacts you listed on the registration form are added when the league approves your registration. You only need to add anyone else here.</div>`)
		}
		fmt.Fprint(w, `<section class="card mb-4"><div class="card-header">Contacts on record</div><div class="card-body">`)
		if len(profile.Contacts) == 0 {
			fmt.Fprint(w, `<p class="text-muted mb-0">No contacts recorded yet.</p>`)
		} else {
			fmt.Fprint(w, `<ul class="mb-0">`)
			for _, contact := range profile.Contacts {
				if contact.Archived {
					continue
				}
				roles := []string{}
				for _, role := range contact.Roles {
					if role.EndsOn == nil {
						roles = append(roles, strings.TrimSpace(junior.RoleLabel(role.Role)+" "+role.AgeGroup))
					}
				}
				fmt.Fprintf(w, `<li><strong>%s</strong> %s</li>`, escapeHTML(contact.FullName), escapeHTML(strings.Join(roles, ", ")))
			}
			fmt.Fprint(w, `</ul>`)
		}
		fmt.Fprint(w, `</div></section>`)
		if profile.Season.ID > 0 && profile.Season.State == "open" {
			fmt.Fprint(w, `<section class="card mb-4"><div class="card-header">Add a contact</div><div class="card-body">`)
			writeJuniorContactFormReturning(w, escapeHTML(middleware.CSRFToken(r)), "/junior", profile, junior.Contact{}, s.londonDate(), "welcome")
			fmt.Fprint(w, `</div></section>`)
		}
		label := "Skip for now — go to my club portal"
		if len(profile.Contacts) > 0 {
			label = "I'm done — go to my club portal"
		}
		fmt.Fprintf(w, `<p><a class="btn btn-success btn-lg" href="/junior">%s</a></p>`, escapeHTML(label))
	}
}

// ---------------------------------------------------------------------------
// Staff: access request queue.
// ---------------------------------------------------------------------------

func juniorAccessRequestStatusLabel(status string) string {
	switch status {
	case "auto_approved":
		return "Invited automatically (email matched club records)"
	case "approved":
		return "Approved and invited"
	case "declined":
		return "Declined"
	default:
		return "Waiting for review"
	}
}

func (s *Server) handleJuniorAccessRequests() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := s.juniorPrincipal(r)
		svc := s.juniorAccessService()
		if r.Method == http.MethodPost {
			if err := r.ParseForm(); err != nil {
				juniorHTTPError(w, r, junior.ErrValidation)
				return
			}
			requestID, err := strconv.ParseInt(r.FormValue("request_id"), 10, 64)
			if err != nil || requestID <= 0 {
				juniorHTTPError(w, r, junior.ErrValidation)
				return
			}
			message := ""
			switch r.FormValue("action") {
			case "approve":
				var linkClubID int64
				if value := strings.TrimSpace(r.FormValue("link_club_id")); value != "" {
					linkClubID, err = strconv.ParseInt(value, 10, 32)
					if err != nil || linkClubID < 0 {
						juniorHTTPError(w, r, junior.ErrValidation)
						return
					}
				}
				var clubID int32
				clubID, err = svc.ApproveAccessRequest(r.Context(), p, requestID, int32(linkClubID))
				if err == nil {
					message = "Approved. The invitation has been emailed; when they accept it the club goes straight to its registration form. The club is linked under Recently dealt with."
				} else if clubID > 0 && errors.Is(err, junior.ErrTransportUnavailable) {
					// Approved and recorded, but the email did not go.
					err = nil
					message = "Approved, but the invitation email could not be sent. Open the club (linked under Recently dealt with) and use Send verified invitation to try again."
				}
			case "decline":
				err = svc.DeclineAccessRequest(r.Context(), p, requestID, r.FormValue("note"))
				message = "Request declined. No email was sent."
			default:
				err = junior.ErrValidation
			}
			if err != nil {
				juniorHTTPError(w, r, err)
				return
			}
			http.Redirect(w, r, "/admin/juniors/access-requests?success="+url.QueryEscape(message), http.StatusSeeOther)
			return
		}
		pending, err := svc.ListAccessRequests(r.Context(), p, true)
		if err != nil {
			juniorHTTPError(w, r, err)
			return
		}
		recent, err := svc.ListAccessRequests(r.Context(), p, false)
		if err != nil {
			juniorHTTPError(w, r, err)
			return
		}
		var clubs []junior.ClubChoice
		for _, item := range pending {
			if item.IsNewClub() {
				if clubs, err = svc.PublicClubChoices(r.Context()); err != nil {
					juniorHTTPError(w, r, err)
					return
				}
				break
			}
		}
		csrf := escapeHTML(middleware.CSRFToken(r))
		s.juniorPageStart(w, r, "Junior Lead access requests")
		defer juniorPageEnd(w)
		registerURL := escapeHTML(junior.RegisterURL())
		fmt.Fprintf(w, `<p>Clubs register themselves, so you do not have to type in each Junior Lead. Send clubs this link: <a href="%s"><strong>%s</strong></a></p>`, registerURL, registerURL)
		fmt.Fprint(w, `
<ul class="small text-muted"><li>If someone's email already matches their club's <strong>current Junior Lead contact</strong> and the club has no portal login yet, they are invited automatically and appear under <em>Recently dealt with</em>.</li>
<li>Everyone else waits here. <strong>Approve</strong> creates the club if it is new, emails the invitation and assigns the season registration form.</li></ul>`)
		fmt.Fprintf(w, `<h2 class="h4 mt-4">Waiting for review <span class="badge text-bg-primary">%d</span></h2>`, len(pending))
		if len(pending) == 0 {
			fmt.Fprint(w, `<p class="text-muted">No requests are waiting.</p>`)
		}
		for _, item := range pending {
			fmt.Fprintf(w, `<article class="card mb-3" id="request-%d"><div class="card-body">`, item.ID)
			if item.IsNewClub() {
				fmt.Fprintf(w, `<h3 class="h5"><span class="badge text-bg-warning">New club</span> %s</h3>`, escapeHTML(item.NewClubName))
			} else {
				fmt.Fprintf(w, `<h3 class="h5"><a href="/admin/juniors/clubs/%d">%s</a></h3>`, item.ClubID, escapeHTML(item.ClubName))
			}
			fmt.Fprintf(w, `<p class="mb-1"><strong>%s</strong> · <a href="mailto:%s">%s</a>`, escapeHTML(item.FullName), escapeHTML(item.Email), escapeHTML(item.Email))
			if item.Phone != "" {
				fmt.Fprintf(w, ` · %s`, escapeHTML(item.Phone))
			}
			if item.ClubRole != "" {
				fmt.Fprintf(w, ` · %s`, escapeHTML(item.ClubRole))
			}
			fmt.Fprintf(w, `</p><p class="small text-muted mb-2">Received %s</p>`, item.CreatedAt.In(juniorDisplayLocation(s)).Format("Mon 2 Jan 2006, 15:04"))
			if item.Notes != "" {
				fmt.Fprintf(w, `<blockquote class="border-start ps-3 small" style="white-space:pre-wrap">%s</blockquote>`, escapeHTML(item.Notes))
			}
			if item.LeadContactMatch {
				fmt.Fprint(w, `<div class="alert alert-success py-2 small">This email matches the club's recorded Junior Lead contact.</div>`)
			}
			if item.ClubHasInvite {
				fmt.Fprint(w, `<div class="alert alert-warning py-2 small"><strong>An invitation for this club is already waiting to be accepted.</strong> Approving this request replaces it.</div>`)
			}
			if item.ClubHasLead {
				fmt.Fprint(w, `<div class="alert alert-warning py-2 small"><strong>This club already has a Junior Lead login.</strong> Approving starts a handover: the current lead keeps access until this person accepts, then loses it.</div>`)
			}
			fmt.Fprintf(w, `<div class="d-flex flex-wrap gap-3 align-items-end"><form method="POST" action="/admin/juniors/access-requests" class="d-flex flex-wrap gap-2 align-items-end"><input type="hidden" name="csrf_token" value="%s"><input type="hidden" name="request_id" value="%d"><input type="hidden" name="action" value="approve">`, csrf, item.ID)
			if item.IsNewClub() {
				fmt.Fprintf(w, `<label class="small">Club record<select class="form-select form-select-sm" name="link_club_id"><option value="">Create new club "%s"</option>`, escapeHTML(item.NewClubName))
				for _, club := range clubs {
					fmt.Fprintf(w, `<option value="%d">Use existing: %s</option>`, club.ID, escapeHTML(club.Name))
				}
				fmt.Fprint(w, `</select></label>`)
			}
			fmt.Fprintf(w, `<button class="btn btn-success">Approve and send invitation</button></form><form method="POST" action="/admin/juniors/access-requests" class="d-flex flex-wrap gap-2 align-items-end"><input type="hidden" name="csrf_token" value="%s"><input type="hidden" name="request_id" value="%d"><input type="hidden" name="action" value="decline"><label class="small">Private note (optional)<input class="form-control form-control-sm" name="note" maxlength="1000"></label><button class="btn btn-outline-danger btn-sm">Decline</button></form></div>`, csrf, item.ID)
			fmt.Fprint(w, `</div></article>`)
		}
		fmt.Fprint(w, `<h2 class="h4 mt-5">Recently dealt with</h2>`)
		if len(recent) == 0 {
			fmt.Fprint(w, `<p class="text-muted">Nothing yet.</p>`)
			return
		}
		fmt.Fprint(w, `<div class="table-responsive"><table class="table table-sm align-middle"><thead><tr><th>Club</th><th>Person</th><th>Outcome</th><th>When</th><th>By</th></tr></thead><tbody>`)
		for _, item := range recent {
			club := item.ResolvedClubName
			if club == "" {
				club = item.ClubName
			}
			if club == "" {
				club = item.NewClubName + " (new)"
			}
			clubCell := escapeHTML(club)
			if item.ResolvedClubID > 0 {
				clubCell = fmt.Sprintf(`<a href="/admin/juniors/clubs/%d">%s</a>`, item.ResolvedClubID, escapeHTML(club))
			}
			when, by := "", item.DecidedBy
			if item.DecidedAt != nil {
				when = item.DecidedAt.In(juniorDisplayLocation(s)).Format("2 Jan 2006, 15:04")
			}
			if item.Status == "auto_approved" {
				by = "Automatic"
			}
			outcome := escapeHTML(juniorAccessRequestStatusLabel(item.Status))
			if item.DecisionNote != "" && item.Status == "declined" {
				outcome += `<div class="small text-muted">` + escapeHTML(item.DecisionNote) + `</div>`
			}
			fmt.Fprintf(w, `<tr><td>%s</td><td>%s<div class="small text-muted">%s</div></td><td>%s</td><td>%s</td><td>%s</td></tr>`, clubCell, escapeHTML(item.FullName), escapeHTML(item.Email), outcome, escapeHTML(when), escapeHTML(by))
		}
		fmt.Fprint(w, `</tbody></table></div>`)
	}
}

func juniorDisplayLocation(s *Server) *time.Location {
	if s.LondonLoc != nil {
		return s.LondonLoc
	}
	return time.UTC
}
