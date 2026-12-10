package httpserver

import (
	"cricket-ground-feedback/internal/sanctions"
	"fmt"
	"strings"
	"testing"
)

func TestOutcomeNoticeEditorAndLockedView(t *testing.T) {
	for _, audience := range []string{"offending_club", "reporting_club", "official"} {
		draft := sanctions.OutcomeDraft{Audience: audience, DecisionID: 12, ID: 34, Subject: `A "subject"`, Body: `</textarea><script>alert(1)</script>`}
		editor := adminOutcomeDraftFormHTML(7, "csrf", draft, "", true)
		if strings.Contains(editor, ` readonly`) || !strings.Contains(editor, `Save notice wording`) || !strings.Contains(editor, `name="decision_id" value="12"`) || !strings.Contains(editor, `name="draft_id" value="34"`) {
			t.Fatalf("incomplete editor for %s", audience)
		}
		if strings.Contains(editor, draft.Body) || !strings.Contains(editor, `&lt;/textarea&gt;`) {
			t.Fatal("notice wording was not escaped")
		}
		locked := adminOutcomeDraftFormHTML(7, "csrf", draft, "", false)
		if !strings.Contains(locked, ` readonly`) || strings.Contains(locked, `Save notice wording`) {
			t.Fatal("locked view is editable")
		}
	}
}

func TestResponseRequestDraftRequiresCurrentAllegationLinkAndSevenDayWindow(t *testing.T) {
	allegation := "Player A appeared for First XI while subject to an active registration restriction."
	rule := "Alleged rule under investigation: Rule 3.5 - Player eligibility"
	body := "Dear Club Secretary,\n\nPlease respond to this allegation:\n\n" + allegation + "\n\n" + rule + "\n\nUse the secure link:\n" + responseLinkPlaceholder + "\n\nThe secure response window lasts seven days.\n\nRegards"
	if err := validateResponseDraftContent("response_request", body, allegation, rule); err != nil {
		t.Fatalf("editable valid request was rejected: %v", err)
	}
	for name, invalid := range map[string]string{
		"missing link":         strings.ReplaceAll(body, responseLinkPlaceholder, "https://example.invalid"),
		"missing window":       strings.ReplaceAll(body, "seven days", "the stated period"),
		"changed allegation":   strings.ReplaceAll(body, "active registration restriction", "expired registration restriction"),
		"duplicate allegation": strings.Replace(body, allegation, allegation+"\n\n"+allegation, 1),
		"missing alleged rule": strings.ReplaceAll(body, rule+"\n\n", ""),
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateResponseDraftContent("response_request", invalid, allegation, rule); err == nil {
				t.Fatal("invalid response request was accepted")
			}
		})
	}
}

func TestResponseRequestAllowsSeveralOffenceDatesAroundRecordedAllegation(t *testing.T) {
	allegation := "A List A player appeared for Micklehurst Second XI on 2 August 2026."
	rule := "Alleged rule under investigation: Rule 3.5 - Player eligibility"
	body := "Dear Club Secretary,\n\nWhat we are asking about:\n\n" + allegation +
		" The same player also appeared for the Second XI on 9 August 2026 and 16 August 2026.\n\n" +
		rule + "\n\nPlease respond using this secure link:\n" + responseLinkPlaceholder +
		"\n\nPlease reply within seven days. No decision has been made."

	if err := validateResponseDraftContent("response_request", body, allegation, rule); err != nil {
		t.Fatalf("request covering three offence dates was rejected: %v", err)
	}
}

func TestResponseRequestAllowsDetailsInsertedWithinRecordedAllegation(t *testing.T) {
	allegation := "Parth Gaikwad appeared for Example Second XI on 2 August 2026."
	rule := "Alleged rule under investigation: Rule 3.5 - Player eligibility"
	body := "Dear Club Secretary,\n\nWhat we are asking about:\n\n" +
		"Parth Gaikwad, who also appeared on 9 August 2026, appeared for Example Second XI on 2 August 2026." +
		"\n\n" + rule + "\n\nPlease respond using this secure link:\n" + responseLinkPlaceholder +
		"\n\nPlease reply within seven days. No decision has been made."

	if err := validateResponseDraftContent("response_request", body, allegation, rule); err != nil {
		t.Fatalf("request with details inserted into the allegation was rejected: %v", err)
	}
}

func TestResponseRequestAllowsIrrelevantRuleExplanationToBeRemoved(t *testing.T) {
	allegation := "Parth Gaikwad appeared for Example First XI on 2 August 2026."
	rule := "Alleged rule under investigation: Rule 3.1.2.1.2.5.1.1 - Deliberately incorrect or misleading/false statements will result in penalties being applied. The player in question was registered as a Cat 1 player and there is information to believe that the player did not qualify as a Cat 1 player.\nPublished source: https://www.gtrmcrcricket.co.uk/pages/rules-3-1"
	editedRule := "Alleged rule under investigation: Rule 3.1.2.1.2.5.1.1 - Deliberately incorrect or misleading/false statements will result in penalties being applied.\nPublished source: https://www.gtrmcrcricket.co.uk/pages/rules-3-1"
	body := allegation + "\n\n" + editedRule + "\n\n" + responseLinkPlaceholder + "\n\nPlease reply within seven days."

	if err := validateResponseDraftContent("response_request", body, allegation, rule); err != nil {
		t.Fatalf("request with unrelated rule explanation removed was rejected: %v", err)
	}
}

func TestResponseRequestStillRejectsChangedRuleReferenceOrSource(t *testing.T) {
	allegation := "Parth Gaikwad appeared for Example First XI on 2 August 2026."
	rule := "Alleged rule under investigation: Rule 3.1.2.1.2.5.1.1 - False statements\nPublished source: https://www.gtrmcrcricket.co.uk/pages/rules-3-1"
	base := allegation + "\n\n" + rule + "\n\n" + responseLinkPlaceholder + "\n\nPlease reply within seven days."

	for name, changed := range map[string]string{
		"rule reference":        strings.Replace(base, "3.1.2.1.2.5.1.1", "3.1.2.1.2.5.1.2", 1),
		"longer rule reference": strings.Replace(base, "3.1.2.1.2.5.1.1", "3.1.2.1.2.5.1.1.1", 1),
		"published source":      strings.Replace(base, "rules-3-1", "rules-3-2", 1),
		"longer source URL":     strings.Replace(base, "rules-3-1", "rules-3-10", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateResponseDraftContent("response_request", changed, allegation, rule); err == nil {
				t.Fatal("request with changed rule identity was accepted")
			}
		})
	}
}

func TestResponseRequestStillRejectsDeletedOrReplacedAllegationFacts(t *testing.T) {
	allegation := "Parth Gaikwad appeared for Example Second XI on 2 August 2026."
	rule := "Alleged rule under investigation: Rule 3.5 - Player eligibility"
	base := "Dear Club Secretary,\n\n%s\n\n" + rule + "\n\n" + responseLinkPlaceholder + "\n\nPlease reply within seven days."

	for name, changed := range map[string]string{
		"deleted fact":  "Parth Gaikwad appeared for Example Second XI.",
		"replaced fact": "Parth Gaikwad appeared for Example Second XI on 9 August 2026.",
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateResponseDraftContent("response_request", fmt.Sprintf(base, changed), allegation, rule); err == nil {
				t.Fatal("request with changed allegation facts was accepted")
			}
		})
	}
}

func TestCorrectedAllegationForcesNewResponseRequestDraft(t *testing.T) {
	oldAllegation := "Player A was ineligible."
	correctedAllegation := "Player A was ineligible under Rule 5."
	body := "Allegation:\n\n" + oldAllegation + "\n\n" + responseLinkPlaceholder + "\n\nPlease respond within seven days."
	if err := validateResponseDraftContent("response_request", body, oldAllegation, ""); err != nil {
		t.Fatalf("original request was not valid: %v", err)
	}
	if err := validateResponseDraftContent("response_request", body, correctedAllegation, ""); err == nil {
		t.Fatal("a request containing stale allegation wording remained queueable")
	}
}

func TestResponseReminderRequiresTwoDayContextAndNoAutomaticAdverseDecision(t *testing.T) {
	body := "Dear Club Secretary,\n\nYour response is due in two days. No adverse decision is made automatically if the deadline passes.\n\n" + responseLinkPlaceholder
	if err := validateResponseDraftContent("response_reminder", body, "unused", ""); err != nil {
		t.Fatalf("valid reminder was rejected: %v", err)
	}
	for name, invalid := range map[string]string{
		"missing link":      strings.ReplaceAll(body, responseLinkPlaceholder, "secure portal"),
		"missing two days":  strings.ReplaceAll(body, "due in two days", "due shortly"),
		"missing safeguard": strings.ReplaceAll(body, "No adverse decision is made automatically if the deadline passes.", "The investigation will continue."),
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateResponseDraftContent("response_reminder", invalid, "unused", ""); err == nil {
				t.Fatal("invalid response reminder was accepted")
			}
		})
	}
}

func TestDefaultAdminResponseDraftViewsExposeTemplates(t *testing.T) {
	views := defaultAdminResponseDraftViews(
		"GMCL-2026-0169",
		"Example CC First XI",
		"An eligibility concern was reported.",
		"Alleged rule under investigation: Rule 3.5 - Player eligibility",
	)
	request := views["response_request"]
	if want := "Player Eligibility Query for Example CC First XI (GMCL-2026-0169)"; request.subject != want {
		t.Fatalf("response request subject = %q, want %q", request.subject, want)
	}
	for _, required := range []string{
		"A GMCL official is reviewing a possible player eligibility issue involving Example CC First XI.",
		"What we are asking:\n\nAn eligibility concern was reported.",
		"Rule 3.5",
		"No decision has been made. Before we reach a decision, please tell us:",
		"what happened and why the player appeared",
		"You can also upload supporting evidence. Please do so by responding using this secure link:\n" + responseLinkPlaceholder,
		"seven days",
		"Case reference: GMCL-2026-0169",
	} {
		if !strings.Contains(request.body, required) {
			t.Errorf("response request body does not contain %q", required)
		}
	}
	reminder := views["response_reminder"]
	if want := "Reminder: Player Eligibility Response Due (GMCL-2026-0169)"; reminder.subject != want {
		t.Fatalf("response reminder subject = %q, want %q", reminder.subject, want)
	}
	for _, required := range []string{
		"This is just a reminder regarding GMCL's player eligibility query for Example CC First XI.",
		"Your response for case GMCL-2026-0169 is due in two days.",
		responseLinkPlaceholder,
		"No adverse decision is made automatically",
	} {
		if !strings.Contains(reminder.body, required) {
			t.Errorf("response reminder body does not contain %q", required)
		}
	}
}

func TestDefaultAdminReportedCaseResponseDraftViewsUseNeutralWording(t *testing.T) {
	views := defaultAdminReportedCaseResponseDraftViews(
		"GMCL-2026-0191",
		"Example CC",
		"A conduct concern was reported.",
		"Alleged rule under investigation: Rule 8.2 - Conduct",
	)
	request := views["response_request"]
	for _, required := range []string{"GMCL-2026-0191", "Example CC", "conduct concern", "Rule 8.2", responseLinkPlaceholder, "seven days", "No decision has been made", "club's response to the reported facts"} {
		if !strings.Contains(request.subject+"\n"+request.body, required) {
			t.Fatalf("reported-case response request template does not contain %q", required)
		}
	}
	if strings.Contains(strings.ToLower(request.subject+"\n"+request.body), "player eligibility") {
		t.Fatal("reported-case response request uses eligibility-specific wording")
	}
}
func TestAdminClubResponseStepsExplainWhenEmailIsSent(t *testing.T) {
	html := adminClubResponseStepsHTML()
	for _, required := range []string{
		`id="contact-club"`,
		"Next action: contact the club for its explanation",
		"No email is sent merely by opening this case",
		"Review and save the initial email",
		"Review and save the reminder",
		"Send initial email to club",
		"The reminder is sent only later",
		"This is the only button in this section that contacts the club",
	} {
		if !strings.Contains(html, required) {
			t.Fatalf("club response steps do not contain %q", required)
		}
	}
}

func TestAdminDecisionEffectsHTMLCollapsesOptionalEffects(t *testing.T) {
	html := adminDecisionEffectsHTML([]adminDecisionSubject{{id: 42, label: "Player - Example Name"}})
	if !strings.Contains(html, "Primary effect") {
		t.Fatal("primary effect is not shown")
	}
	if got := strings.Count(html, "<details"); got != 4 {
		t.Fatalf("optional effect count = %d, want 4", got)
	}
	if got := strings.Count(html, `name="effect_type"`); got != 5 {
		t.Fatalf("effect input count = %d, want 5", got)
	}
	if strings.Contains(html, "col-md-2") {
		t.Fatal("effect form still contains cramped two-column-width controls")
	}
}

func TestPendingOutcomeEmailTemplatesShowEveryDecisionSection(t *testing.T) {
	for _, audience := range []string{"offending_club", "reporting_club", "official"} {
		subject, body := pendingOutcomeEmailTemplate("GMCL-2026-0169", audience)
		if !strings.Contains(subject, "GMCL-2026-0169") || !strings.Contains(body, "GMCL-2026-0169") {
			t.Fatalf("%s template does not contain the case reference", audience)
		}
		if !strings.Contains(body, "Findings:") || !strings.Contains(body, "Rule determination:") {
			t.Fatalf("%s template omits core outcome sections", audience)
		}
		if !strings.Contains(body, "[Added after the decision is proposed]") {
			t.Fatalf("%s template does not explain its pending content", audience)
		}
	}
}

func TestResponseRequestRejectsInvestigationPlaceholder(t *testing.T) {
	allegation := "Report awaiting investigation"
	body := allegation + "\n\n" + responseLinkPlaceholder
	err := validateResponseDraftContent("response_request", body, allegation, "")
	if err == nil || !strings.Contains(err.Error(), "placeholder") {
		t.Fatalf("placeholder response validation error = %v", err)
	}
}
