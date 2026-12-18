package httpserver

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"cricket-ground-feedback/internal/junior"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func juniorFormPathID(r *http.Request, key string) int64 {
	id, _ := strconv.ParseInt(chi.URLParam(r, key), 10, 64)
	return id
}
func juniorFormLink(p junior.Principal, id int64) string {
	if p.ReadOnly {
		return fmt.Sprintf("/admin/juniors/clubs/%d/preview?view=forms&assignment_id=%d", p.ClubID, id)
	}
	if p.AdminID > 0 {
		return fmt.Sprintf("/admin/juniors/forms/assignments/%d", id)
	}
	return fmt.Sprintf("/junior/forms/%d", id)
}
func juniorFormListLink(p junior.Principal) string {
	if p.ReadOnly {
		return fmt.Sprintf("/admin/juniors/clubs/%d/preview?view=forms", p.ClubID)
	}
	if p.AdminID > 0 {
		return "/admin/juniors/forms"
	}
	return "/junior/forms"
}

// The builder exposes questions rather than a JSON configuration document.
// Blank slots are ignored; a populated slot retains its key in later versions.
func juniorParseFormBuilder(r *http.Request, id int64) (junior.FormInput, error) {
	input := junior.FormInput{ID: id, CurrentVersionID: juniorFixtureFormID(r, "current_version_id"), SeasonID: juniorFixtureFormID(r, "season_id"), Title: strings.TrimSpace(r.FormValue("title")), Description: strings.ReplaceAll(r.FormValue("description"), "\r\n", "\n"), RequiresReview: r.FormValue("requires_review") == "1", IsOnboarding: r.FormValue("is_onboarding") == "1"}
	due, err := time.Parse("2006-01-02", r.FormValue("due_date"))
	if err != nil {
		return input, fmt.Errorf("%w: enter a valid deadline", junior.ErrValidation)
	}
	input.DueDate = due
	usedKeys := map[string]bool{}
	for name := range r.PostForm {
		if strings.HasPrefix(name, "field_label_") {
			n, err := strconv.Atoi(strings.TrimPrefix(name, "field_label_"))
			if err != nil || n < 1 || n > junior.MaxFormFields {
				return input, fmt.Errorf("%w: at most %d questions and section headings are supported", junior.ErrValidation, junior.MaxFormFields)
			}
			if key := r.PostForm.Get("field_key_" + strconv.Itoa(n)); key != "" && strings.TrimSpace(r.PostForm.Get(name)) != "" {
				usedKeys[key] = true
			}
		}
	}
	nextKey := 1
	for i := 1; i <= junior.MaxFormFields; i++ {
		suffix := strconv.Itoa(i)
		label := strings.TrimSpace(r.FormValue("field_label_" + suffix))
		choices := r.FormValue("field_options_" + suffix)
		description := strings.TrimSpace(strings.ReplaceAll(r.FormValue("field_description_"+suffix), "\r\n", "\n"))
		required := r.FormValue("field_required_"+suffix) == "1"
		if label == "" {
			if required || description != "" || strings.TrimSpace(choices) != "" {
				return input, fmt.Errorf("%w: add a label for item %d", junior.ErrValidation, i)
			}
			continue
		}
		key := r.FormValue("field_key_" + suffix)
		if key == "" {
			for {
				key = "question_" + strconv.Itoa(nextKey)
				nextKey++
				if !usedKeys[key] {
					break
				}
			}
		}
		field := junior.FormField{Key: key, Label: label, Description: description, Type: r.FormValue("field_type_" + suffix), Required: required}
		if field.Type == "team_entries" {
			field.Required = true
		}
		if field.Type == "select" {
			for _, option := range strings.Split(strings.ReplaceAll(choices, "\r\n", "\n"), "\n") {
				if option = strings.TrimSpace(option); option != "" {
					field.Options = append(field.Options, option)
				}
			}
		} else if strings.TrimSpace(choices) != "" {
			return input, fmt.Errorf("%w: choices only apply to a choice question", junior.ErrValidation)
		}
		input.Fields = append(input.Fields, field)
	}
	if err = junior.ValidateFormFields(input.Fields); err != nil {
		return input, err
	}
	seen := map[int32]bool{}
	for _, raw := range r.PostForm["club_id"] {
		n, e := strconv.ParseInt(raw, 10, 32)
		if e != nil || n < 1 {
			return input, fmt.Errorf("%w: select valid target clubs", junior.ErrValidation)
		}
		club := int32(n)
		if !seen[club] {
			input.ClubIDs = append(input.ClubIDs, club)
			seen[club] = true
		}
	}
	return input, nil
}

func juniorParseFormBuilderDraft(r *http.Request, formID int64) (junior.FormBuilderDraft, error) {
	if formID == 0 {
		formID = juniorFixtureFormID(r, "form_id")
	}
	draft := junior.FormBuilderDraft{
		ID:             juniorFixtureFormID(r, "draft_id"),
		SeasonID:       juniorFixtureFormID(r, "season_id"),
		FormID:         formID,
		BaseVersionID:  juniorFixtureFormID(r, "current_version_id"),
		Title:          strings.TrimSpace(r.FormValue("title")),
		Description:    strings.ReplaceAll(r.FormValue("description"), "\r\n", "\n"),
		DueDate:        strings.TrimSpace(r.FormValue("due_date")),
		RequiresReview: r.FormValue("requires_review") == "1",
		IsOnboarding:   r.FormValue("is_onboarding") == "1",
	}
	for i := 1; i <= junior.MaxFormFields; i++ {
		suffix := strconv.Itoa(i)
		label := strings.TrimSpace(r.FormValue("field_label_" + suffix))
		choices := r.FormValue("field_options_" + suffix)
		description := strings.TrimSpace(strings.ReplaceAll(r.FormValue("field_description_"+suffix), "\r\n", "\n"))
		required := r.FormValue("field_required_"+suffix) == "1"
		fieldType := r.FormValue("field_type_" + suffix)
		key := r.FormValue("field_key_" + suffix)
		if label == "" && description == "" && strings.TrimSpace(choices) == "" && !required && (fieldType == "" || fieldType == "text") {
			continue
		}
		if fieldType == "" {
			fieldType = "text"
		}
		field := junior.FormField{Key: key, Label: label, Description: description, Type: fieldType, Required: required}
		if field.Type == "team_entries" {
			field.Required = true
		}
		if field.Type == "select" {
			for _, option := range strings.Split(strings.ReplaceAll(choices, "\r\n", "\n"), "\n") {
				if option = strings.TrimSpace(option); option != "" {
					field.Options = append(field.Options, option)
				}
			}
		}
		draft.Fields = append(draft.Fields, field)
	}
	seen := map[int32]bool{}
	for _, raw := range r.PostForm["club_id"] {
		n, e := strconv.ParseInt(raw, 10, 32)
		if e != nil || n < 1 {
			continue
		}
		club := int32(n)
		if !seen[club] {
			draft.ClubIDs = append(draft.ClubIDs, club)
			seen[club] = true
		}
	}
	return draft, nil
}

func (s *Server) handleJuniorFormDraftAutosave() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := s.juniorPrincipal(r)
		if p.AdminID < 1 || p.ReadOnly {
			juniorHTTPError(w, r, junior.ErrForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
		if err := r.ParseForm(); err != nil {
			juniorHTTPError(w, r, junior.ErrValidation)
			return
		}
		draft, err := juniorParseFormBuilderDraft(r, 0)
		if err != nil {
			juniorHTTPError(w, r, err)
			return
		}
		savedID, err := junior.NewService(s.DB).SaveFormBuilderDraft(r.Context(), p, draft)
		if err != nil {
			juniorHTTPError(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"draft_id": savedID,
			"saved_at": time.Now().In(juniorLondon()).Format("15:04"),
		})
	}
}

func (s *Server) handleJuniorFormDraftDelete() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := s.juniorPrincipal(r)
		if p.AdminID < 1 || p.ReadOnly {
			juniorHTTPError(w, r, junior.ErrForbidden)
			return
		}
		draftID := juniorFormPathID(r, "draftID")
		if draftID < 1 {
			juniorHTTPError(w, r, junior.ErrNotFound)
			return
		}
		if err := junior.NewService(s.DB).DeleteFormBuilderDraft(r.Context(), p, draftID); err != nil {
			juniorHTTPError(w, r, err)
			return
		}
		target := "/admin/juniors/forms?success=Draft+deleted."
		if seasonID := juniorFixtureFormID(r, "season_id"); seasonID > 0 {
			target = fmt.Sprintf("/admin/juniors/forms?season_id=%d&success=Draft+deleted.", seasonID)
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
	}
}

func (s *Server) handleJuniorForms() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := s.juniorPrincipal(r)
		svc := junior.NewService(s.DB)
		if p.AdminID < 1 || p.ReadOnly {
			juniorHTTPError(w, r, junior.ErrForbidden)
			return
		}
		id := juniorFormPathID(r, "formID")
		isNew := strings.HasSuffix(strings.TrimRight(r.URL.Path, "/"), "/new")
		if chi.URLParam(r, "formID") != "" && !isNew && id < 1 {
			juniorHTTPError(w, r, junior.ErrNotFound)
			return
		}
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
			if err := r.ParseForm(); err != nil {
				juniorHTTPError(w, r, junior.ErrValidation)
				return
			}
			switch r.FormValue("action") {
			case "remind":
				if id < 1 {
					juniorHTTPError(w, r, junior.ErrNotFound)
					return
				}
				count, err := svc.QueueFormReminders(r.Context(), p, id)
				if err != nil {
					juniorHTTPError(w, r, err)
					return
				}
				http.Redirect(w, r, fmt.Sprintf("/admin/juniors/forms/%d?success=%s", id, url.QueryEscape(fmt.Sprintf("Reminders prepared for %d outstanding club assignments with recipients. Delivery status is shown in Messages.", count))), http.StatusSeeOther)
				return
			case "save_draft":
				draft, err := juniorParseFormBuilderDraft(r, id)
				if err != nil {
					juniorHTTPError(w, r, err)
					return
				}
				savedID, err := svc.SaveFormBuilderDraft(r.Context(), p, draft)
				if err != nil {
					juniorHTTPError(w, r, err)
					return
				}
				q := url.Values{"draft_id": {strconv.FormatInt(savedID, 10)}, "success": {"Draft saved to the server. All junior staff can view and continue editing it."}}
				if id > 0 {
					q.Set("edit", "1")
					http.Redirect(w, r, fmt.Sprintf("/admin/juniors/forms/%d?%s", id, q.Encode()), http.StatusSeeOther)
					return
				}
				q.Set("season_id", strconv.FormatInt(draft.SeasonID, 10))
				http.Redirect(w, r, "/admin/juniors/forms/new?"+q.Encode(), http.StatusSeeOther)
				return
			case "delete_draft":
				draftID := juniorFixtureFormID(r, "draft_id")
				if draftID > 0 {
					if err := svc.DeleteFormBuilderDraft(r.Context(), p, draftID); err != nil && err != junior.ErrNotFound {
						juniorHTTPError(w, r, err)
						return
					}
				}
				target := "/admin/juniors/forms?success=Draft+discarded."
				if seasonID := juniorFixtureFormID(r, "season_id"); seasonID > 0 {
					target = fmt.Sprintf("/admin/juniors/forms?season_id=%d&success=Draft+discarded.", seasonID)
				}
				http.Redirect(w, r, target, http.StatusSeeOther)
				return
			case "publish":
				input, err := juniorParseFormBuilder(r, id)
				if err != nil {
					juniorHTTPError(w, r, err)
					return
				}
				saved, err := svc.PublishForm(r.Context(), p, input)
				if err != nil {
					juniorHTTPError(w, r, err)
					return
				}
				if draftID := juniorFixtureFormID(r, "draft_id"); draftID > 0 {
					_ = svc.DeleteFormBuilderDraft(r.Context(), p, draftID)
				}
				query := url.Values{"success": {"Official form published. Earlier submitted responses remain in history."}}
				if token, err := uuid.Parse(r.PostForm.Get("builder_draft_token")); err == nil {
					query.Set("builder_draft", juniorBuilderDraftKey(p.AdminID, input))
					query.Set("builder_draft_token", token.String())
				}
				http.Redirect(w, r, fmt.Sprintf("/admin/juniors/forms/%d?%s", saved, query.Encode()), http.StatusSeeOther)
				return
			default:
				juniorHTTPError(w, r, junior.ErrValidation)
				return
			}
		}
		seasons, seasonID, err := s.juniorRecordSeason(r)
		if err != nil {
			juniorHTTPError(w, r, err)
			return
		}
		forms, err := svc.ListForms(r.Context(), p, 0)
		if err != nil {
			juniorHTTPError(w, r, err)
			return
		}
		if len(seasons) == 0 && id == 0 {
			s.juniorPageStart(w, r, "Official junior forms")
			defer juniorPageEnd(w)
			fmt.Fprint(w, `<p>No junior season is configured yet. Configure its dates and participating clubs before publishing an official form.</p><a class="btn btn-primary" href="/admin/juniors/clubs">Configure the first junior season</a>`)
			return
		}
		if id == 0 && !isNew {
			if status := r.URL.Query().Get("status"); status != "" {
				items, err := svc.FormAssignments(r.Context(), p, 0)
				if err != nil {
					juniorHTTPError(w, r, err)
					return
				}
				items = juniorScopeFormAssignments(items, seasonID)
				items = juniorFilterFormAssignments(items, status, r.URL.Query().Get("q"))
				if r.URL.Query().Get("export") == "csv" {
					juniorFixtureCSV(w, "junior-form-responses.csv", juniorFormCSVRows(items))
					return
				}
				s.juniorPageStart(w, r, "Official junior form assignments")
				defer juniorPageEnd(w)
				juniorFormSeasonSelector(w, r, seasons, seasonID)
				juniorRenderFormFilter(w, r, false)
				export := *r.URL
				query := export.Query()
				query.Set("export", "csv")
				export.RawQuery = query.Encode()
				fmt.Fprintf(w, `<p>%d matching club assignments. <a href="%s">Export matching responses</a></p><p><a href="/admin/juniors/forms?season_id=%d">All official forms in this season</a></p>`, len(items), escapeHTML(export.String()), seasonID)
				juniorRenderFormAssignmentTable(w, p, items)
				return
			}
			drafts, err := svc.ListFormBuilderDrafts(r.Context(), p, seasonID)
			if err != nil {
				juniorHTTPError(w, r, err)
				return
			}
			s.juniorPageStart(w, r, "Official junior forms")
			defer juniorPageEnd(w)
			juniorFormSeasonSelector(w, r, seasons, seasonID)
			fmt.Fprintf(w, `<p>Publish a versioned form to selected clubs, track submissions and review responses. Designate one form per season as the registration/onboarding form so newly invited clubs must complete it first.</p><a class="btn btn-primary mb-3" href="/admin/juniors/forms/new?season_id=%d">Create official form</a>`, seasonID)
			if len(drafts) > 0 {
				fmt.Fprint(w, `<section class="card mb-4"><div class="card-header"><strong>Saved form drafts</strong> <span class="text-muted small">(unpublished — visible to all junior staff)</span></div><div class="table-responsive"><table class="table mb-0"><thead><tr><th>Draft</th><th>Questions</th><th>Last saved</th><th>Actions</th></tr></thead><tbody>`)
				for _, d := range drafts {
					title := d.Title
					if title == "" {
						title = "(Untitled draft)"
					}
					editHref := fmt.Sprintf("/admin/juniors/forms/new?season_id=%d&draft_id=%d", d.SeasonID, d.ID)
					kindNote := "New form draft"
					if d.FormID > 0 {
						editHref = fmt.Sprintf("/admin/juniors/forms/%d?edit=1&draft_id=%d", d.FormID, d.ID)
						kindNote = fmt.Sprintf("Draft next version of form #%d", d.FormID)
					}
					badge := ""
					if d.IsOnboarding {
						badge = ` <span class="badge text-bg-primary">Registration / Onboarding</span>`
					}
					fmt.Fprintf(w, `<tr><td><a href="%s"><strong>%s</strong></a>%s<div class="small text-muted">%s · %s</div></td><td>%d</td><td>%s<div class="small text-muted">%s</div></td><td><div class="d-flex gap-2 flex-wrap"><a class="btn btn-sm btn-outline-primary" href="%s">Continue editing</a><form method="POST" action="/admin/juniors/forms/drafts/%d/delete">`, escapeHTML(editHref), escapeHTML(title), badge, escapeHTML(d.Season), escapeHTML(kindNote), len(d.Fields), escapeHTML(d.UpdatedByName), d.UpdatedAt.In(juniorLondon()).Format("2 Jan 2006 15:04 MST"), escapeHTML(editHref), d.ID)
					juniorFixtureCSRF(w, r)
					fmt.Fprintf(w, `<input type="hidden" name="season_id" value="%d"><button class="btn btn-sm btn-outline-danger">Delete</button></form></div></td></tr>`, seasonID)
				}
				fmt.Fprint(w, `</tbody></table></div></section>`)
			}
			fmt.Fprint(w, `<div class="table-responsive"><table class="table"><thead><tr><th>Form</th><th>Deadline</th><th>Outstanding</th><th>Overdue</th><th>For review</th><th>Completed</th></tr></thead><tbody>`)
			count := 0
			for _, f := range forms {
				if seasonID > 0 && f.SeasonID != seasonID {
					continue
				}
				count++
				badge := ""
				if f.IsOnboarding {
					badge = ` <span class="badge text-bg-primary">Registration / Onboarding</span>`
				}
				fmt.Fprintf(w, `<tr><td><a href="/admin/juniors/forms/%d">%s</a>%s<div class="small text-muted">%s · version %d</div></td><td>%s</td><td>%d</td><td>%d</td><td>%d</td><td>%d</td></tr>`, f.ID, escapeHTML(f.Title), badge, escapeHTML(f.Season), f.Revision, f.DueDate.Format("2006-01-02"), f.Outstanding, f.Overdue, f.RequiresReview, f.Completed)
			}
			if count == 0 {
				fmt.Fprint(w, `<tr><td colspan="6">No official forms in this junior season.</td></tr>`)
			}
			fmt.Fprint(w, `</tbody></table></div>`)
			return
		}
		input := junior.FormInput{SeasonID: seasonID, RequiresReview: true}
		assignments := []junior.FormAssignment{}
		if id > 0 {
			var summary *junior.FormSummary
			for i := range forms {
				if forms[i].ID == id {
					summary = &forms[i]
					break
				}
			}
			if summary == nil {
				juniorHTTPError(w, r, junior.ErrNotFound)
				return
			}
			assignments, err = svc.FormAssignments(r.Context(), p, id)
			if err != nil {
				juniorHTTPError(w, r, err)
				return
			}
			input.ID, input.CurrentVersionID, input.SeasonID, input.Title, input.DueDate, input.IsOnboarding = id, summary.VersionID, summary.SeasonID, summary.Title, summary.DueDate, summary.IsOnboarding
			for _, a := range assignments {
				if a.VersionID == summary.VersionID {
					input.Fields = a.Fields
					input.Description = a.Description
					input.RequiresReview = a.RequiresReview
					input.ClubIDs = append(input.ClubIDs, a.ClubID)
				}
			}
			if len(input.Fields) == 0 {
				var rawFields []byte
				if err := s.DB.QueryRow(r.Context(), `SELECT description,requires_review,fields FROM junior_form_versions WHERE id=$1`, summary.VersionID).Scan(&input.Description, &input.RequiresReview, &rawFields); err == nil {
					_ = json.Unmarshal(rawFields, &input.Fields)
				}
			}
		}
		if isNew || r.URL.Query().Get("edit") == "1" {
			var loadedDraft *junior.FormBuilderDraft
			if draftID := juniorQueryID(r, "draft_id"); draftID > 0 {
				d, e := svc.GetFormBuilderDraft(r.Context(), p, draftID)
				if e != nil {
					juniorHTTPError(w, r, e)
					return
				}
				if d.FormID != id {
					juniorHTTPError(w, r, junior.ErrNotFound)
					return
				}
				loadedDraft = &d
				input.SeasonID = d.SeasonID
				input.Title = d.Title
				input.Description = d.Description
				input.RequiresReview = d.RequiresReview
				input.IsOnboarding = d.IsOnboarding
				input.Fields = d.Fields
				input.ClubIDs = d.ClubIDs
				if d.DueDate != "" {
					if parsed, perr := time.Parse("2006-01-02", d.DueDate); perr == nil {
						input.DueDate = parsed
					}
				} else {
					input.DueDate = time.Time{}
				}
			}
			clubs, err := svc.ListClubs(r.Context(), p, input.SeasonID)
			if err != nil {
				juniorHTTPError(w, r, err)
				return
			}
			s.juniorPageStart(w, r, "Publish official form")
			defer juniorPageEnd(w)
			if isNew && loadedDraft == nil {
				juniorFormSeasonSelector(w, r, seasons, input.SeasonID)
			}
			s.renderJuniorFormBuilder(w, r, input, loadedDraft, clubs, seasons)
			return
		}
		filtered := juniorFilterFormAssignments(assignments, r.URL.Query().Get("status"), r.URL.Query().Get("q"))
		if r.URL.Query().Get("export") == "csv" {
			juniorFixtureCSV(w, "junior-form-responses.csv", juniorFormCSVRows(filtered))
			return
		}
		s.juniorPageStart(w, r, input.Title)
		defer juniorPageEnd(w)
		publishQuery := r.URL.Query()
		draftKey := publishQuery.Get("builder_draft")
		token, tokenErr := uuid.Parse(publishQuery.Get("builder_draft_token"))
		if tokenErr == nil && strings.HasPrefix(draftKey, fmt.Sprintf("gmcl:junior-builder:%d:%d:", p.AdminID, input.SeasonID)) {
			fmt.Fprintf(w, `<span hidden id="junior-published-draft" data-key="%s" data-token="%s"></span>%s`, escapeHTML(draftKey), token.String(), juniorClearPublishedDraftScript)
		}
		if input.IsOnboarding {
			fmt.Fprint(w, `<div class="alert alert-info"><strong>Season registration / onboarding form.</strong> First-time club invitations in this season automatically assign this form, and newly invited clubs must submit it before accessing the rest of the portal.</div>`)
		}
		fmt.Fprintf(w, `<p>Current version deadline: %s. Submitted responses retain their original version and deadline.</p><div class="d-flex flex-wrap gap-2 mb-3"><a class="btn btn-outline-primary" href="/admin/juniors/forms/%d?edit=1">Publish a new version</a><form method="POST">`, input.DueDate.Format("2006-01-02"), id)
		juniorFixtureCSRF(w, r)
		fmt.Fprint(w, `<input type="hidden" name="action" value="remind"><button class="btn btn-outline-secondary">Remind outstanding clubs</button></form></div>`)
		juniorRenderFormFilter(w, r, false)
		export := *r.URL
		query := export.Query()
		query.Set("export", "csv")
		export.RawQuery = query.Encode()
		fmt.Fprintf(w, `<p>%d matching club assignments. <a href="%s">Export matching responses</a></p>`, len(filtered), escapeHTML(export.String()))
		juniorRenderFormAssignmentTable(w, p, filtered)
	}
}

func juniorBuilderDraftKey(adminID int32, input junior.FormInput) string {
	return fmt.Sprintf("gmcl:junior-builder:%d:%d:%d:%d", adminID, input.SeasonID, input.ID, input.CurrentVersionID)
}

const juniorClearPublishedDraftScript = `<script>
(() => {
	const receipt = document.getElementById('junior-published-draft').dataset;
	try {
		const draft = JSON.parse(localStorage.getItem(receipt.key));
		if (draft?.token === receipt.token) localStorage.removeItem(receipt.key);
	} catch {
		// Publishing still succeeds if the browser cannot access draft storage.
	}
})();
</script>`

func (s *Server) renderJuniorFormBuilder(w http.ResponseWriter, r *http.Request, input junior.FormInput, serverDraft *junior.FormBuilderDraft, clubs []junior.ClubSummary, seasons []junior.Season) {
	open := false
	for _, season := range seasons {
		if season.ID == input.SeasonID {
			fmt.Fprintf(w, `<p>Junior season: <strong>%s</strong></p>`, escapeHTML(season.Name))
			open = season.State == "open"
		}
	}
	if !open {
		fmt.Fprint(w, `<div class="alert alert-warning">Choose an open junior season before publishing a form.</div>`)
		return
	}
	var draftID int64
	draftStatus := ""
	discardHidden := " hidden"
	if serverDraft != nil {
		draftID = serverDraft.ID
		draftStatus = fmt.Sprintf("Last saved by %s at %s.", serverDraft.UpdatedByName, serverDraft.UpdatedAt.In(juniorLondon()).Format("2 Jan 2006 15:04 MST"))
		discardHidden = ""
	}
	fmt.Fprintf(w, `<p>Add questions and use section headings to group them, for example U9s and U11s. More information appears under each label. Blank items are left out.</p><form method="POST" id="junior-form-builder" data-draft-key="%s" data-autosave-url="/admin/juniors/forms/drafts/autosave">
<div class="alert alert-info">
<p class="mb-2">Your draft saves to the server as you work, so all junior staff can view and continue editing it from any browser (even before clubs are active).</p>
<div class="d-flex flex-wrap gap-2 align-items-center">
<button class="btn btn-sm btn-outline-primary" type="submit" name="action" value="save_draft" formnovalidate id="junior-save-builder-draft">Save draft</button>
<button class="btn btn-sm btn-outline-secondary" type="submit" name="action" value="delete_draft" formnovalidate id="junior-discard-builder-draft"%s>Discard draft</button>
<span role="status" id="junior-builder-draft-status">%s</span>
</div></div><input type="hidden" name="builder_draft_token"><input type="hidden" name="draft_id" value="%d"><input type="hidden" name="form_id" value="%d">`, juniorBuilderDraftKey(s.juniorPrincipal(r).AdminID, input), discardHidden, escapeHTML(draftStatus), draftID, input.ID)
	juniorFixtureCSRF(w, r)
	fmt.Fprintf(w, `<input type="hidden" name="season_id" value="%d"><input type="hidden" name="current_version_id" value="%d"><div class="row g-3 mb-3"><label class="col-md-8">Form title<input class="form-control" name="title" maxlength="200" value="%s" required></label><label class="col-md-4">Deadline<input class="form-control" type="date" name="due_date" value="%s" required></label><label class="col-12">Instructions<textarea class="form-control" name="description" maxlength="4000" rows="3">%s</textarea></label></div>`, input.SeasonID, input.CurrentVersionID, escapeHTML(input.Title), func() string {
		if input.DueDate.IsZero() {
			return ""
		}
		return input.DueDate.Format("2006-01-02")
	}(), escapeHTML(input.Description))
	checked := ""
	if input.RequiresReview {
		checked = " checked"
	}
	onboardingChecked := ""
	if input.IsOnboarding {
		onboardingChecked = " checked"
	}
	fmt.Fprintf(w, `<label class="form-check mb-2"><input class="form-check-input" type="checkbox" name="requires_review" value="1"%s>Require league review after submission</label>`, checked)
	fmt.Fprintf(w, `<label class="form-check mb-3"><input class="form-check-input" type="checkbox" name="is_onboarding" value="1"%s>Use as season registration / onboarding form (automatically assigned on first club invite; clubs must submit before accessing the portal)</label>`, onboardingChecked)
	fmt.Fprintf(w, `<div id="junior-form-items" data-limit="%d">`, junior.MaxFormFields)
	for i, field := range input.Fields {
		juniorRenderBuilderItem(w, i+1, field)
	}
	if len(input.Fields) == 0 {
		juniorRenderBuilderItem(w, 1, junior.FormField{Type: "text"})
	}
	fmt.Fprint(w, `</div><template id="junior-form-item-template">`)
	juniorRenderBuilderItem(w, 0, junior.FormField{Type: "text"})
	fmt.Fprintf(w, `</template><div class="d-flex flex-wrap gap-2 mb-2">
<button class="btn btn-outline-primary" type="button" id="junior-add-question">Add question</button>
<button class="btn btn-outline-primary" type="button" id="junior-add-section">Add section</button>
</div><p class="small text-muted">You can add up to %d questions and section headings in total.</p>`, junior.MaxFormFields)
	selected := map[int32]bool{}
	for _, id := range input.ClubIDs {
		selected[id] = true
	}
	count := 0
	fmt.Fprint(w, `<fieldset class="border rounded p-3 my-3"><legend class="h5">Target clubs</legend><p class="small text-muted">Standard forms assign to selected active clubs. Season registration/onboarding forms may be published with no clubs selected yet — clubs receive them automatically when invited.</p><div class="row g-2">`)
	for _, club := range clubs {
		if club.Inactive {
			continue
		}
		if club.State != "active" && !input.IsOnboarding {
			continue
		}
		count++
		checked = ""
		if selected[club.ID] {
			checked = " checked"
		}
		fmt.Fprintf(w, `<div class="col-sm-6 col-lg-4"><label class="form-check"><input class="form-check-input" type="checkbox" name="club_id" value="%d"%s>%s</label></div>`, club.ID, checked, escapeHTML(club.Name))
	}
	fmt.Fprint(w, `</div></fieldset>`)
	if input.ID > 0 {
		fmt.Fprint(w, `<div class="alert alert-info">Publishing creates a new version. Outstanding drafts from the earlier version are superseded; submitted and completed responses remain available in history.</div>`)
	}
	if count == 0 {
		fmt.Fprint(w, `<div class="alert alert-warning">No active clubs in this season yet. Tick <strong>Use as season registration / onboarding form</strong> above to publish now ready for club invitations, or activate clubs first for a standard form.</div>`)
	}
	fmt.Fprint(w, `<button class="btn btn-primary" type="submit" name="action" value="publish">Publish official form</button>`)
	fmt.Fprint(w, `</form>`, juniorFormBuilderScript)
}

func juniorRenderBuilderItem(w http.ResponseWriter, i int, f junior.FormField) {
	section := f.Type == "section"
	title := f.Label
	if title == "" {
		title = "New question"
	}
	label := "Question label"
	if section {
		label = "Section heading"
	}
	fmt.Fprintf(w, `<details class="card mb-2" open><summary class="card-header"><span data-item-title>%s</span></summary><div class="card-body row g-3">
<input type="hidden" name="field_key_%d" value="%s"><label class="col-md-8"><span data-item-label>%s</span><input class="form-control" name="field_label_%d" maxlength="160" value="%s"></label>
<label class="col-md-4">Answer type or section<select class="form-select" name="field_type_%d">`, escapeHTML(title), i, escapeHTML(f.Key), label, i, escapeHTML(f.Label), i)
	for _, kind := range []struct{ key, label string }{{"text", "Short text"}, {"long_text", "Long text"}, {"email", "Email address"}, {"number", "Number"}, {"date", "Date"}, {"yes_no", "Yes / no"}, {"select", "Choice"}, {"team_entries", "Team entries (required; league approval)"}, {"club_contacts", "Club contacts (syncs to club on approval)"}, {"club_grounds", "Home grounds (syncs to grounds on approval)"}, {"section", "Section heading"}} {
		selected := ""
		if kind.key == f.Type {
			selected = " selected"
		}
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, kind.key, selected, kind.label)
	}
	checked := ""
	if f.Required {
		checked = " checked"
	}
	fmt.Fprintf(w, `</select></label><label class="col-12">More information (optional)<textarea class="form-control" name="field_description_%d" maxlength="4000" rows="3">%s</textarea></label>
<label class="col-md-8" data-item-choices>Choices (one per line, press Enter after each)<textarea class="form-control" name="field_options_%d" rows="%d">%s</textarea><span class="form-text d-block" data-choice-count aria-live="polite"></span></label>
<div class="col-md-4" data-item-required><label class="form-check mt-4"><input class="form-check-input" type="checkbox" name="field_required_%d" value="1"%s>Answer required</label></div>
<div class="col-12 d-flex gap-2 flex-wrap">
<button type="button" class="btn btn-sm btn-outline-secondary" data-item-action="up">Move up</button>
<button type="button" class="btn btn-sm btn-outline-secondary" data-item-action="down">Move down</button>
<button type="button" class="btn btn-sm btn-outline-danger" data-item-action="remove">Remove</button>
</div></div></details>`, i, escapeHTML(f.Description), i, juniorChoiceRows(len(f.Options)), escapeHTML(strings.Join(f.Options, "\n")), i, checked)
}

// juniorChoiceRows sizes the choices box so every saved choice is visible
// without scrolling (one spare line for the next choice), within sensible limits.
func juniorChoiceRows(choices int) int {
	rows := choices + 1
	if rows < 4 {
		rows = 4
	}
	if rows > 31 {
		rows = 31
	}
	return rows
}

const juniorFormBuilderScript = `<script>
(() => {
	const list = document.getElementById('junior-form-items');
	const template = document.getElementById('junior-form-item-template');
	const addQuestion = document.getElementById('junior-add-question');
	const addSection = document.getElementById('junior-add-section');
	const form = document.getElementById('junior-form-builder');
	const key = form.dataset.draftKey;
	const autosaveURL = form.dataset.autosaveUrl;
	const status = document.getElementById('junior-builder-draft-status');
	const discard = document.getElementById('junior-discard-builder-draft');
	const draftIDInput = form.elements.draft_id;
	const details = Array.from(form.querySelectorAll('[name="title"], [name="description"], [name="due_date"], [name="requires_review"], [name="is_onboarding"], [name="club_id"]'));
	const detailKey = field => field.name === 'club_id' ? 'club:' + field.value : field.name;
	function setValue(field, saved) {
		if (field.type === 'checkbox') field.checked = saved === true;
		else if (typeof saved === 'string') field.value = saved;
	}
	let saveTimer = null;
	let saving = false;
	let pendingSave = false;

	async function saveDraftToServer(fromLegacyBrowser) {
		if (saving) {
			pendingSave = true;
			return;
		}
		saving = true;
		pendingSave = false;
		status.textContent = 'Saving draft to server...';
		try {
			const body = new URLSearchParams(new FormData(form));
			const res = await fetch(autosaveURL, {method: 'POST', body, credentials: 'same-origin'});
			if (!res.ok) throw new Error(await res.text());
			const data = await res.json();
			if (data.draft_id) {
				draftIDInput.value = String(data.draft_id);
				const u = new URL(location.href);
				u.searchParams.set('draft_id', String(data.draft_id));
				history.replaceState(null, '', u.toString());
			}
			discard.hidden = false;
			if (fromLegacyBrowser) {
				try { localStorage.removeItem(key); } catch {}
				status.textContent = 'Previous browser draft restored and saved to the server (' + (data.saved_at || 'now') + ').';
			} else {
				status.textContent = 'Draft saved to server at ' + (data.saved_at || 'now') + ' (visible to all junior staff).';
			}
		} catch {
			status.textContent = 'Autosave could not reach the server. Click Save draft to retry.';
		} finally {
			saving = false;
			if (pendingSave) saveDraftToServer(false);
		}
	}

	function scheduleSave() {
		clearTimeout(saveTimer);
		saveTimer = setTimeout(() => saveDraftToServer(false), 800);
	}

	function migrateLegacyBrowserDraft() {
		if (draftIDInput.value && draftIDInput.value !== '0') return;
		try {
			const raw = localStorage.getItem(key);
			if (!raw) return;
			const draft = JSON.parse(raw);
			if (!Array.isArray(draft.fields) || draft.fields.length > Number(list.dataset.limit) || !draft.details) return;
			const items = draft.fields.map(values => {
				const item = template.content.firstElementChild.cloneNode(true);
				item.querySelectorAll('[name]').forEach((field, index) => setValue(field, values[index]));
				return item;
			});
			list.replaceChildren(...items);
			for (const field of details) setValue(field, draft.details[detailKey(field)]);
			refresh();
			saveDraftToServer(true);
		} catch {
			// Ignore unreadable browser storage.
		}
	}

	discard.addEventListener('click', event => {
		if (!confirm('Discard this saved draft?')) {
			event.preventDefault();
		}
	});

	// Show how many choices the club will see, grow the box so none are
	// hidden, and warn when a line looks like several choices run together.
	function describeChoices(box, note) {
		const lines = box.value.split('\n').map(line => line.trim()).filter(Boolean);
		box.rows = Math.min(Math.max(lines.length + 1, 4), 31);
		if (!note) return;
		let text = lines.length === 1 ? '1 choice' : lines.length + ' choices';
		text += lines.length ? ': ' + lines.join(' | ') + '.' : '.';
		if (lines.some(line => /[,;]/.test(line))) {
			text += ' A line contains a comma or semicolon; if it holds more than one choice, put each on its own line.';
		}
		note.textContent = text;
	}

	function refresh() {
		const items = Array.from(list.children);
		for (const [index, item] of items.entries()) {
			for (const field of item.querySelectorAll('[name]')) {
				field.name = field.name.replace(/\d+$/, index + 1);
			}
			const type = item.querySelector('select').value;
			const label = item.querySelector('input[name^="field_label_"]');
			const question = type !== 'section';
			item.querySelector('[data-item-label]').textContent = question ? 'Question label' : 'Section heading';
			item.querySelector('[data-item-title]').textContent = label.value.trim() || (question ? 'New question' : 'New section');
			const choices = item.querySelector('[data-item-choices]');
			const required = item.querySelector('[data-item-required]');
			const choiceBox = choices.querySelector('textarea');
			choices.hidden = choiceBox.disabled = type !== 'select';
			describeChoices(choiceBox, choices.querySelector('[data-choice-count]'));
			required.hidden = required.querySelector('input').disabled = !question || type === 'team_entries';
			item.querySelector('[data-item-action="up"]').disabled = index === 0;
			item.querySelector('[data-item-action="down"]').disabled = index === items.length - 1;
		}
		addQuestion.disabled = addSection.disabled = items.length >= Number(list.dataset.limit);
	}

	function add(type) {
		const item = template.content.firstElementChild.cloneNode(true);
		item.querySelector('select').value = type;
		list.append(item);
		refresh();
		scheduleSave();
		item.querySelector('input[name^="field_label_"]').focus();
	}
	addQuestion.addEventListener('click', () => add('text'));
	addSection.addEventListener('click', () => add('section'));
	function trackEdit() {
		refresh();
		scheduleSave();
	}
	form.addEventListener('input', trackEdit);
	form.addEventListener('change', trackEdit);
	list.addEventListener('click', event => {
		const action = event.target.dataset.itemAction;
		if (!action) return;
		const item = event.target.closest('details');
		if (action === 'remove') {
			const next = item.nextElementSibling || item.previousElementSibling;
			item.remove();
			refresh();
			scheduleSave();
			(next ? next.querySelector('summary') : addQuestion).focus();
			return;
		}
		if (action === 'up') list.insertBefore(item, item.previousElementSibling);
		if (action === 'down') list.insertBefore(item.nextElementSibling, item);
		refresh();
		scheduleSave();
		(item.contains(document.activeElement) ? document.activeElement : item.querySelector('summary')).focus();
	});
	refresh();
	migrateLegacyBrowserDraft();
})();
</script>`

func juniorFilterFormAssignments(items []junior.FormAssignment, status, query string) []junior.FormAssignment {
	out := []junior.FormAssignment{}
	query = strings.ToLower(strings.TrimSpace(query))
	for _, a := range items {
		matches := status == "" || a.Status == status
		switch status {
		case "outstanding":
			matches = a.Status == "assigned" || a.Status == "returned"
		case "overdue":
			matches = (a.Status == "assigned" || a.Status == "returned") && junior.FormAssignmentStatus(a, time.Now()) == "Overdue"
		case "review":
			matches = a.Status == "submitted"
		}
		if !matches {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(a.Club+" "+a.Title), query) {
			continue
		}
		out = append(out, a)
	}
	return out
}
func juniorScopeFormAssignments(items []junior.FormAssignment, seasonID int64) []junior.FormAssignment {
	if seasonID == 0 {
		return items
	}
	out := []junior.FormAssignment{}
	for _, a := range items {
		if a.SeasonID == seasonID {
			out = append(out, a)
		}
	}
	return out
}
func juniorFormStatus(status string) string {
	switch status {
	case "outstanding":
		return "Outstanding"
	case "overdue":
		return "Overdue"
	case "review":
		return "Requires league review"
	case "assigned":
		return "To complete"
	case "returned":
		return "Returned for changes"
	case "submitted":
		return "Awaiting league review"
	case "completed":
		return "Completed"
	case "superseded":
		return "Earlier version — superseded"
	}
	return status
}
func juniorFormSeasonSelector(w http.ResponseWriter, r *http.Request, seasons []junior.Season, selected int64) {
	fmt.Fprint(w, `<form method="GET" class="d-flex gap-2 align-items-end flex-wrap mb-3">`)
	for _, key := range []string{"status", "q"} {
		if value := r.URL.Query().Get(key); value != "" {
			fmt.Fprintf(w, `<input type="hidden" name="%s" value="%s">`, key, escapeHTML(value))
		}
	}
	fmt.Fprint(w, `<label>Junior season<select class="form-select" name="season_id">`)
	for _, season := range seasons {
		sel := ""
		if season.ID == selected {
			sel = " selected"
		}
		fmt.Fprintf(w, `<option value="%d"%s>%s · %s</option>`, season.ID, sel, escapeHTML(season.Name), escapeHTML(season.State))
	}
	fmt.Fprint(w, `</select></label><button class="btn btn-outline-primary">Open season</button></form>`)
}
func juniorRenderFormFilter(w http.ResponseWriter, r *http.Request, preview bool) {
	fmt.Fprint(w, `<form method="GET" class="d-flex flex-wrap gap-2 align-items-end mb-3">`)
	if preview {
		fmt.Fprint(w, `<input type="hidden" name="view" value="forms">`)
	}
	if id := juniorQueryID(r, "season_id"); id > 0 {
		fmt.Fprintf(w, `<input type="hidden" name="season_id" value="%d">`, id)
	}
	fmt.Fprintf(w, `<label>Club or form<input class="form-control" name="q" value="%s"></label><label>Status<select class="form-select" name="status"><option value="">All assignments and history</option>`, escapeHTML(r.URL.Query().Get("q")))
	for _, status := range []string{"outstanding", "overdue", "review", "assigned", "returned", "submitted", "completed", "superseded"} {
		sel := ""
		if r.URL.Query().Get("status") == status {
			sel = " selected"
		}
		fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, status, sel, escapeHTML(juniorFormStatus(status)))
	}
	fmt.Fprint(w, `</select></label><button class="btn btn-outline-primary">Apply filters</button></form>`)
}
func juniorRenderFormAssignmentTable(w http.ResponseWriter, p junior.Principal, items []junior.FormAssignment) {
	fmt.Fprint(w, `<div class="table-responsive"><table class="table"><thead><tr><th>Form / club</th><th>Version</th><th>Deadline</th><th>Status</th><th>Submission receipt</th></tr></thead><tbody>`)
	for _, a := range items {
		receipt := "Not submitted"
		if a.SubmissionID > 0 {
			receipt = fmt.Sprintf("Receipt %d", a.SubmissionID)
		}
		fmt.Fprintf(w, `<tr><td><a href="%s">%s</a><div class="small">%s</div></td><td>%d</td><td>%s</td><td>%s</td><td>%s</td></tr>`, escapeHTML(juniorFormLink(p, a.ID)), escapeHTML(a.Title), escapeHTML(a.Club), a.Revision, a.DueDate.Format("2006-01-02"), escapeHTML(junior.FormAssignmentStatus(a, time.Now())), escapeHTML(receipt))
	}
	if len(items) == 0 {
		fmt.Fprint(w, `<tr><td colspan="5">No matching form assignments.</td></tr>`)
	}
	fmt.Fprint(w, `</tbody></table></div>`)
}
func juniorFormCSVRows(items []junior.FormAssignment) [][]string {
	rows := [][]string{{"assignment_id", "form", "club", "version", "status", "deadline", "submission_id", "question_key", "question", "submitted_answer", "draft_answer"}}
	for _, a := range items {
		for _, f := range a.Fields {
			if f.Type == "section" {
				continue
			}
			rows = append(rows, []string{strconv.FormatInt(a.ID, 10), a.Title, a.Club, strconv.Itoa(a.Revision), a.Status, a.DueDate.Format("2006-01-02"), strconv.FormatInt(a.SubmissionID, 10), f.Key, f.Label, a.SubmittedValues[f.Key], a.Values[f.Key]})
		}
	}
	return rows
}

func (s *Server) handleJuniorClubForms() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := s.juniorPrincipal(r)
		id := juniorFormPathID(r, "assignmentID")
		if id == 0 {
			id = juniorQueryID(r, "assignment_id")
		}
		if id > 0 {
			s.handleJuniorFormAssignment()(w, r)
			return
		}
		if r.Method != http.MethodGet {
			juniorHTTPError(w, r, junior.ErrValidation)
			return
		}
		items, err := junior.NewService(s.DB).FormAssignments(r.Context(), p, 0)
		if err != nil {
			juniorHTTPError(w, r, err)
			return
		}
		items = juniorScopeFormAssignments(items, juniorQueryID(r, "season_id"))
		items = juniorFilterFormAssignments(items, r.URL.Query().Get("status"), r.URL.Query().Get("q"))
		if r.URL.Query().Get("export") == "csv" {
			juniorFixtureCSV(w, "junior-club-form-responses.csv", juniorFormCSVRows(items))
			return
		}
		s.juniorPageStart(w, r, "Your official junior forms")
		defer juniorPageEnd(w)
		fmt.Fprint(w, `<p>Save a draft while gathering answers, then submit to receive a permanent receipt. Earlier versions and submitted responses stay available here.</p>`)
		juniorRenderFormFilter(w, r, p.ReadOnly)
		juniorRenderFormAssignmentTable(w, p, items)
	}
}

func (s *Server) handleJuniorFormAssignment() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := s.juniorPrincipal(r)
		svc := junior.NewService(s.DB)
		id := juniorFormPathID(r, "assignmentID")
		if id == 0 {
			id = juniorQueryID(r, "assignment_id")
		}
		assignment, err := svc.FormAssignment(r.Context(), p, id)
		if err != nil {
			juniorHTTPError(w, r, err)
			return
		}
		if r.Method == http.MethodPost {
			if p.ReadOnly {
				juniorHTTPError(w, r, junior.ErrForbidden)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
			if err = r.ParseForm(); err != nil {
				juniorHTTPError(w, r, junior.ErrValidation)
				return
			}
			var submissionID int64
			if p.AdminID > 0 {
				err = svc.ReviewForm(r.Context(), p, id, juniorFixtureFormID(r, "submission_id"), r.FormValue("action"), r.FormValue("reason"))
			} else {
				action := r.FormValue("action")
				if action != "save" && action != "submit" {
					juniorHTTPError(w, r, junior.ErrValidation)
					return
				}
				revision, e := strconv.Atoi(r.FormValue("draft_revision"))
				if e != nil || revision < 0 {
					juniorHTTPError(w, r, junior.ErrValidation)
					return
				}
				values := map[string]string{}
				for _, field := range assignment.Fields {
					if field.Type == "section" {
						continue
					}
					values[field.Key] = strings.TrimSpace(r.FormValue("answer_" + field.Key))
					switch field.Type {
					case "team_entries":
						entries := []junior.TeamEntry{}
						for i := 0; i < 10; i++ {
							name, age := strings.TrimSpace(r.FormValue(fmt.Sprintf("team_%s_%d_name", field.Key, i))), r.FormValue(fmt.Sprintf("team_%s_%d_age", field.Key, i))
							grade := r.FormValue(fmt.Sprintf("team_%s_%d_grade", field.Key, i))
							notes := r.FormValue(fmt.Sprintf("team_%s_%d_notes", field.Key, i))
							zone := r.FormValue(fmt.Sprintf("team_%s_%d_zone", field.Key, i))
							if name != "" || age != "" || grade != "" || notes != "" || zone != "" {
								entries = append(entries, junior.TeamEntry{Name: name, AgeGroup: age, RequestedGrade: grade, GradingNotes: notes, Zone: zone})
							}
						}
						raw, e := json.Marshal(entries)
						if e != nil {
							juniorHTTPError(w, r, e)
							return
						}
						values[field.Key] = string(raw)
					case "club_contacts":
						entries := []junior.RegistrationContactEntry{}
						for i := 0; i < junior.MaxRegistrationContacts; i++ {
							name := strings.TrimSpace(r.FormValue(fmt.Sprintf("contact_%s_%d_name", field.Key, i)))
							email := strings.TrimSpace(r.FormValue(fmt.Sprintf("contact_%s_%d_email", field.Key, i)))
							phone := strings.TrimSpace(r.FormValue(fmt.Sprintf("contact_%s_%d_phone", field.Key, i)))
							role := strings.TrimSpace(r.FormValue(fmt.Sprintf("contact_%s_%d_role", field.Key, i)))
							age := strings.TrimSpace(r.FormValue(fmt.Sprintf("contact_%s_%d_age", field.Key, i)))
							if name != "" || email != "" || phone != "" || role != "" || age != "" {
								entries = append(entries, junior.RegistrationContactEntry{FullName: name, Email: email, Phone: phone, Role: role, AgeGroup: age})
							}
						}
						raw, e := json.Marshal(entries)
						if e != nil {
							juniorHTTPError(w, r, e)
							return
						}
						values[field.Key] = string(raw)
					case "club_grounds":
						entries := []junior.RegistrationGroundEntry{}
						for i := 0; i < junior.MaxRegistrationGrounds; i++ {
							name := strings.TrimSpace(r.FormValue(fmt.Sprintf("ground_%s_%d_name", field.Key, i)))
							address := strings.TrimSpace(r.FormValue(fmt.Sprintf("ground_%s_%d_address", field.Key, i)))
							postcode := strings.TrimSpace(r.FormValue(fmt.Sprintf("ground_%s_%d_postcode", field.Key, i)))
							notes := strings.TrimSpace(r.FormValue(fmt.Sprintf("ground_%s_%d_notes", field.Key, i)))
							if name != "" || address != "" || postcode != "" || notes != "" {
								entries = append(entries, junior.RegistrationGroundEntry{Name: name, Address: address, Postcode: postcode, LayoutNotes: notes})
							}
						}
						raw, e := json.Marshal(entries)
						if e != nil {
							juniorHTTPError(w, r, e)
							return
						}
						values[field.Key] = string(raw)
					}
				}
				submissionID, err = svc.SaveFormResponse(r.Context(), p, id, revision, values, action == "submit")
			}
			if err != nil {
				juniorHTTPError(w, r, err)
				return
			}
			success := "Saved. Any submitted response has a permanent receipt below."
			if p.AdminID == 0 && submissionID > 0 && r.FormValue("action") == "submit" {
				// The response is already saved; a confirmation email is a
				// courtesy, so a mail problem never blocks the club.
				if mailErr := s.juniorAccessService().SendSubmissionReceipt(r.Context(), p, id, submissionID); mailErr != nil {
					log.Printf("junior form %d submission %d: confirmation email not sent: %v", id, submissionID, mailErr)
					success = "Submitted. Your receipt is below. (We could not send a confirmation email this time.)"
				} else {
					success = "Submitted. Your receipt is below, and a confirmation email has been sent to you."
				}
			}
			// After a first-time registration, take the Junior Lead to the
			// optional contacts step before they enter the club portal.
			if p.AdminID == 0 && assignment.IsOnboarding && r.FormValue("action") == "submit" {
				http.Redirect(w, r, "/junior/welcome", http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, juniorFormLink(p, id)+"?success="+url.QueryEscape(success), http.StatusSeeOther)
			return
		}
		receipts, err := svc.FormSubmissionHistory(r.Context(), p, id)
		if err != nil {
			juniorHTTPError(w, r, err)
			return
		}
		s.juniorPageStart(w, r, assignment.Title)
		defer juniorPageEnd(w)
		back := juniorFormListLink(p)
		separator := "?"
		if strings.Contains(back, "?") {
			separator = "&"
		}
		if assignment.SeasonID > 0 {
			back += fmt.Sprintf("%sseason_id=%d", separator, assignment.SeasonID)
		}
		if p.AdminID > 0 && !p.ReadOnly {
			back = fmt.Sprintf("/admin/juniors/forms/%d", assignment.FormID)
		}
		if p.AdminID > 0 || p.ReadOnly || !juniorOnboardingForRequest(r).GateActive() {
			fmt.Fprintf(w, `<a href="%s">Back to forms</a>`, escapeHTML(back))
		}
		fmt.Fprintf(w, `<p class="mt-3">%s · version %d · deadline %s · <strong>%s</strong></p><p style="white-space:pre-wrap">%s</p>`, escapeHTML(assignment.Club), assignment.Revision, assignment.DueDate.Format("2006-01-02"), escapeHTML(junior.FormAssignmentStatus(assignment, time.Now())), escapeHTML(assignment.Description))
		if assignment.ReviewReason != "" {
			fmt.Fprintf(w, `<div class="alert alert-info"><strong>Latest league review:</strong> <span style="white-space:pre-wrap">%s</span></div>`, escapeHTML(assignment.ReviewReason))
		}
		editable := p.AdminID == 0 && !p.ReadOnly && (assignment.Status == "assigned" || assignment.Status == "returned")
		if editable {
			fmt.Fprint(w, `<section class="card mb-4"><div class="card-body"><h2 class="h4">Your draft</h2><p>Saving keeps your draft private to this club and authorised league staff. Submit when the answers are ready.</p><form method="POST">`)
			juniorFixtureCSRF(w, r)
			fmt.Fprintf(w, `<input type="hidden" name="draft_revision" value="%d">`, assignment.DraftRevision)
			for _, field := range assignment.Fields {
				juniorRenderFormAnswer(w, field, assignment.Values[field.Key])
			}
			fmt.Fprint(w, `<div class="d-flex gap-2 flex-wrap"><button class="btn btn-outline-primary" name="action" value="save" formnovalidate>Save draft</button><button class="btn btn-primary" name="action" value="submit">Submit official response</button></div></form></div></section>`)
		} else if assignment.Status == "assigned" || assignment.Status == "returned" {
			fmt.Fprint(w, `<section class="card mb-4"><div class="card-body"><h2 class="h4">Current draft — read-only</h2>`)
			juniorRenderFormValues(w, assignment.Fields, assignment.Values)
			fmt.Fprint(w, `</div></section>`)
		}
		if p.AdminID > 0 && !p.ReadOnly && assignment.SubmissionID > 0 && assignment.Status == "submitted" {
			if junior.RequiresRegistrationApproval(assignment) {
				fmt.Fprintf(w, `<p><a class="btn btn-primary" href="/admin/juniors/forms/assignments/%d/registration">Review registration and sync club details</a></p><form method="POST">`, assignment.ID)
				juniorFixtureCSRF(w, r)
				fmt.Fprintf(w, `<input type="hidden" name="submission_id" value="%d"><label class="d-block">Reason for returning<textarea class="form-control" name="reason" required maxlength="2000"></textarea></label><button class="btn btn-outline-primary mt-2" name="action" value="return">Return to club for changes</button></form>`, assignment.SubmissionID)
			} else if junior.HasTeamEntries(assignment.Fields) {
				fmt.Fprintf(w, `<p><a class="btn btn-primary" href="/admin/juniors/forms/assignments/%d/team-entry">Review team entries and choose leagues</a></p><form method="POST">`, assignment.ID)
				juniorFixtureCSRF(w, r)
				fmt.Fprintf(w, `<input type="hidden" name="submission_id" value="%d"><label class="d-block">Reason for returning<textarea class="form-control" name="reason" required maxlength="2000"></textarea></label><button class="btn btn-outline-primary mt-2" name="action" value="return">Return to club for changes</button></form>`, assignment.SubmissionID)
			} else {
				fmt.Fprint(w, `<section class="card mb-4"><div class="card-body"><h2 class="h4">Review submitted response</h2><form method="POST">`)
				juniorFixtureCSRF(w, r)
				fmt.Fprintf(w, `<input type="hidden" name="submission_id" value="%d"><label class="form-label" for="review-reason">Review note (required when returning)</label><textarea class="form-control mb-3" name="reason" id="review-reason" maxlength="2000" rows="3"></textarea><div class="d-flex flex-wrap gap-2"><button class="btn btn-success" name="action" value="complete">Mark completed</button><button class="btn btn-outline-primary" name="action" value="return">Return to club for changes</button></div></form></div></section>`, assignment.SubmissionID)
			}
		}
		if junior.RequiresRegistrationApproval(assignment) {
			plan, _, e := svc.RegistrationReceipt(r.Context(), p, id)
			if e != nil {
				juniorHTTPError(w, r, e)
				return
			}
			if plan != nil {
				fmt.Fprint(w, `<section class="mb-4"><h2 class="h4">Approved registration sync receipt</h2>`)
				juniorRenderRegistrationPlan(w, *plan)
				fmt.Fprint(w, `</section>`)
			}
		} else if junior.HasTeamEntries(assignment.Fields) {
			items, e := svc.TeamEntryReceipt(r.Context(), p, id)
			if e != nil {
				juniorHTTPError(w, r, e)
				return
			}
			if len(items) > 0 {
				fmt.Fprint(w, `<section><h2 class="h4">Approved team allocation receipt</h2>`)
				juniorRenderTeamPlan(w, items)
				fmt.Fprint(w, `</section>`)
			}
		}
		fmt.Fprint(w, `<section><h2 class="h4">Submitted response history</h2>`)
		if len(receipts) == 0 {
			fmt.Fprint(w, `<p>No submitted response yet.</p>`)
		}
		for _, receipt := range receipts {
			fmt.Fprintf(w, `<details class="card mb-3" open><summary class="card-header">Receipt %d · submission %d · %s</summary><div class="card-body">`, receipt.ID, receipt.Revision, receipt.SubmittedAt.In(juniorLondon()).Format("2 Jan 2006 15:04 MST"))
			juniorRenderFormValues(w, assignment.Fields, receipt.Values)
			fmt.Fprint(w, `</div></details>`)
		}
		fmt.Fprint(w, `</section>`)
	}
}
func juniorLondon() *time.Location {
	loc, err := time.LoadLocation("Europe/London")
	if err != nil {
		return time.UTC
	}
	return loc
}
func juniorRenderFormValues(w http.ResponseWriter, fields []junior.FormField, values map[string]string) {
	fmt.Fprint(w, `<dl>`)
	for _, f := range fields {
		if f.Type == "section" {
			fmt.Fprint(w, `</dl>`)
			juniorRenderFormSection(w, f)
			fmt.Fprint(w, `<dl>`)
			continue
		}
		value := values[f.Key]
		switch f.Type {
		case "team_entries":
			entries, e := junior.ParseTeamEntries(value, false)
			if e == nil {
				parts := []string{}
				for _, entry := range entries {
					parts = append(parts, entry.Name+" ("+entry.AgeGroup+") · Requested grade: "+entry.RequestedGrade+" · Zone: "+entry.Zone+" · Grading notes: "+entry.GradingNotes)
				}
				value = strings.Join(parts, "; ")
			}
		case "club_contacts":
			entries, e := junior.ParseRegistrationContacts(value, false)
			if e == nil {
				parts := []string{}
				for _, entry := range entries {
					role := junior.RoleLabel(entry.Role)
					if entry.AgeGroup != "" {
						role += " (" + entry.AgeGroup + ")"
					}
					parts = append(parts, entry.FullName+" · "+role+" · "+entry.Email+" · "+entry.Phone)
				}
				value = strings.Join(parts, "\n")
			}
		case "club_grounds":
			entries, e := junior.ParseRegistrationGrounds(value, false)
			if e == nil {
				parts := []string{}
				for _, entry := range entries {
					line := entry.Name + " — " + entry.Address + ", " + entry.Postcode
					if entry.LayoutNotes != "" {
						line += " (" + entry.LayoutNotes + ")"
					}
					parts = append(parts, line)
				}
				value = strings.Join(parts, "\n")
			}
		}
		if value == "" {
			value = "Not answered"
		}
		fmt.Fprintf(w, `<dt>%s</dt><dd style="overflow-wrap:anywhere">`, escapeHTML(f.Label))
		if f.Description != "" {
			fmt.Fprintf(w, `<p class="form-text mb-1" style="white-space:pre-wrap">%s</p>`, escapeHTML(f.Description))
		}
		fmt.Fprintf(w, `<div style="white-space:pre-wrap">%s</div></dd>`, escapeHTML(value))
	}
	fmt.Fprint(w, `</dl>`)
}
func juniorRenderFormSection(w http.ResponseWriter, f junior.FormField) {
	fmt.Fprintf(w, `<h3 class="h5 mt-4 pt-3 border-top">%s</h3>`, escapeHTML(f.Label))
	if f.Description != "" {
		fmt.Fprintf(w, `<p class="text-muted" style="white-space:pre-wrap;overflow-wrap:anywhere">%s</p>`, escapeHTML(f.Description))
	}
}

func juniorRenderFormAnswer(w http.ResponseWriter, f junior.FormField, value string) {
	if f.Type == "section" {
		juniorRenderFormSection(w, f)
		return
	}
	id := "answer_" + f.Key
	required := ""
	star := ""
	if f.Required {
		required = " required"
		star = " (required)"
	}
	fmt.Fprint(w, `<div class="mb-3">`)
	if f.Type == "team_entries" || f.Type == "club_contacts" || f.Type == "club_grounds" {
		fmt.Fprintf(w, `<fieldset><legend class="fs-6">%s%s</legend>`, escapeHTML(f.Label), star)
	} else {
		fmt.Fprintf(w, `<label class="form-label" for="%s">%s%s</label>`, escapeHTML(id), escapeHTML(f.Label), star)
	}
	if f.Description != "" {
		fmt.Fprintf(w, `<p id="%s_help" class="form-text mt-0" style="white-space:pre-wrap;overflow-wrap:anywhere">%s</p>`, escapeHTML(id), escapeHTML(f.Description))
		required += ` aria-describedby="` + escapeHTML(id) + `_help"`
	}
	switch f.Type {
	case "team_entries":
		entries, _ := junior.ParseTeamEntries(value, false)
		fmt.Fprint(w, `<p>Enter up to ten teams. Include the age in each name, for example U13 A. Leave unused rows blank. The league reviews these entries before creating teams or allocating leagues.</p>`)
		for i := 0; i < 10; i++ {
			var entry junior.TeamEntry
			if i < len(entries) {
				entry = entries[i]
			}
			fmt.Fprintf(w, `<div class="row g-2 mb-2"><label class="col">Team %d name<input class="form-control" name="team_%s_%d_name" maxlength="120" value="%s"></label><label class="col">Team %d age group<select class="form-select" name="team_%s_%d_age"><option value="">Unused row</option>`, i+1, f.Key, i, escapeHTML(entry.Name), i+1, f.Key, i)
			for _, age := range []string{"U9", "U11", "U13", "U15", "U18"} {
				sel := ""
				if age == entry.AgeGroup {
					sel = " selected"
				}
				fmt.Fprintf(w, `<option%s>%s</option>`, sel, age)
			}
			fmt.Fprintf(w, `</select></label><label class="col">Requested grade<input class="form-control" name="team_%s_%d_grade" maxlength="100" value="%s"></label><label class="col">Geographical zone<input class="form-control" name="team_%s_%d_zone" maxlength="100" value="%s"></label><label class="col-12">Grading information (previous division, experience and playing strength)<textarea class="form-control" name="team_%s_%d_notes" maxlength="2000">%s</textarea></label></div>`, f.Key, i, escapeHTML(entry.RequestedGrade), f.Key, i, escapeHTML(entry.Zone), f.Key, i, escapeHTML(entry.GradingNotes))
		}
		fmt.Fprint(w, `</fieldset>`)
	case "club_contacts":
		entries, _ := junior.ParseRegistrationContacts(value, false)
		fmt.Fprint(w, `<p>Enter your club's Junior Lead, Safeguarding Officer and age-group coaches. Leave unused rows blank. These contacts sync to your club record once approved by the league.</p>`)
		rowsToShow := 6
		if len(entries)+2 > rowsToShow {
			rowsToShow = len(entries) + 2
		}
		if rowsToShow > junior.MaxRegistrationContacts {
			rowsToShow = junior.MaxRegistrationContacts
		}
		for i := 0; i < rowsToShow; i++ {
			var entry junior.RegistrationContactEntry
			if i < len(entries) {
				entry = entries[i]
			}
			fmt.Fprintf(w, `<div class="row g-2 mb-2 border rounded p-2"><label class="col-md-3">Contact %d name<input class="form-control" name="contact_%s_%d_name" maxlength="200" value="%s"></label><label class="col-md-3">Email<input class="form-control" type="email" name="contact_%s_%d_email" maxlength="254" value="%s"></label><label class="col-md-2">Phone<input class="form-control" name="contact_%s_%d_phone" maxlength="80" value="%s"></label><label class="col-md-2">Role<select class="form-select" name="contact_%s_%d_role"><option value="">Unused row</option>`, i+1, f.Key, i, escapeHTML(entry.FullName), f.Key, i, escapeHTML(entry.Email), f.Key, i, escapeHTML(entry.Phone), f.Key, i)
			for _, role := range []struct{ key, label string }{{"junior_lead", "Junior Lead"}, {"safeguarding_officer", "Safeguarding Officer"}, {"coach", "Coach"}} {
				sel := ""
				if role.key == entry.Role {
					sel = " selected"
				}
				fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, role.key, sel, role.label)
			}
			fmt.Fprintf(w, `</select></label><label class="col-md-2">Coach age group<select class="form-select" name="contact_%s_%d_age"><option value="">Club-wide</option>`, f.Key, i)
			for _, age := range []string{"U9", "U11", "U13", "U15", "U18"} {
				sel := ""
				if age == entry.AgeGroup {
					sel = " selected"
				}
				fmt.Fprintf(w, `<option%s>%s</option>`, sel, age)
			}
			fmt.Fprint(w, `</select></label></div>`)
		}
		fmt.Fprint(w, `</fieldset>`)
	case "club_grounds":
		entries, _ := junior.ParseRegistrationGrounds(value, false)
		fmt.Fprint(w, `<p>Enter up to five home grounds used for junior cricket. Include the full address and UK postcode. Leave unused rows blank.</p><p class="small text-muted">For each ground, tell us how many junior games can be played <strong>at the same time</strong>, by age group. If the space can be set out in different ways, list each one separately with "or", for example "2 U11 games at once, or 1 U15 game, or 4 U9 games". Say so if two different age groups can play side by side, for example "1 U11 and 1 U13 together". Games at different times of day do not need to be counted. The league uses this to avoid booking more games than the ground can hold.</p>`)
		for i := 0; i < junior.MaxRegistrationGrounds; i++ {
			var entry junior.RegistrationGroundEntry
			if i < len(entries) {
				entry = entries[i]
			}
			fmt.Fprintf(w, `<div class="row g-2 mb-2 border rounded p-2"><label class="col-md-4">Ground %d name<input class="form-control" name="ground_%s_%d_name" maxlength="200" value="%s"></label><label class="col-md-5">Address / site description<input class="form-control" name="ground_%s_%d_address" maxlength="500" value="%s"></label><label class="col-md-3">Postcode<input class="form-control" name="ground_%s_%d_postcode" maxlength="10" value="%s"></label><label class="col-12">Games at the same time (optional)<input class="form-control" name="ground_%s_%d_notes" maxlength="500" value="%s" placeholder="e.g. 2 U11 games at once, or 1 U15 game, or 4 U9 games"></label></div>`, i+1, f.Key, i, escapeHTML(entry.Name), f.Key, i, escapeHTML(entry.Address), f.Key, i, escapeHTML(entry.Postcode), f.Key, i, escapeHTML(entry.LayoutNotes))
		}
		fmt.Fprint(w, `</fieldset>`)
	case "long_text":
		fmt.Fprintf(w, `<textarea id="%s" class="form-control" name="%s" maxlength="4000" rows="4"%s>%s</textarea>`, escapeHTML(id), escapeHTML(id), required, escapeHTML(value))
	case "select", "yes_no":
		fmt.Fprintf(w, `<select id="%s" class="form-select" name="%s"%s><option value="">Choose an answer</option>`, escapeHTML(id), escapeHTML(id), required)
		choices := f.Options
		if f.Type == "yes_no" {
			choices = []string{"yes", "no"}
		}
		for _, choice := range choices {
			sel := ""
			if choice == value {
				sel = " selected"
			}
			fmt.Fprintf(w, `<option value="%s"%s>%s</option>`, escapeHTML(choice), sel, escapeHTML(choice))
		}
		fmt.Fprint(w, `</select>`)
	default:
		kind := f.Type
		if kind != "email" && kind != "number" && kind != "date" {
			kind = "text"
		}
		step := ""
		if kind == "number" {
			step = ` step="any"`
		}
		fmt.Fprintf(w, `<input id="%s" class="form-control" type="%s" name="%s" value="%s" maxlength="4000"%s%s>`, escapeHTML(id), kind, escapeHTML(id), escapeHTML(value), step, required)
	}
	fmt.Fprint(w, `</div>`)
}
