package junior

import (
	"errors"
	"strings"
	"testing"
)

func TestOnboardingStateTransitions(t *testing.T) {
	cases := []struct {
		name           string
		state          OnboardingState
		gateActive     bool
		awaitingReview bool
		teamsLocked    bool
	}{
		{"none", OnboardingState{}, false, false, false},
		{"assigned", OnboardingState{HasForm: true, AssignmentID: 1, Status: "assigned"}, true, false, true},
		{"returned", OnboardingState{HasForm: true, AssignmentID: 1, Status: "returned"}, true, false, true},
		{"submitted", OnboardingState{HasForm: true, AssignmentID: 1, Status: "submitted"}, false, true, true},
		{"completed", OnboardingState{HasForm: true, AssignmentID: 1, Status: "completed"}, false, false, false},
	}
	for _, tc := range cases {
		if tc.state.GateActive() != tc.gateActive || tc.state.AwaitingReview() != tc.awaitingReview || tc.state.TeamsLocked() != tc.teamsLocked {
			t.Fatalf("%s: got gate=%v review=%v teamsLocked=%v", tc.name, tc.state.GateActive(), tc.state.AwaitingReview(), tc.state.TeamsLocked())
		}
	}
}

func TestParseRegistrationContactsAndGrounds(t *testing.T) {
	contacts, err := ParseRegistrationContacts(`[{"full_name":"Sam Lead","email":"Sam@Example.Invalid","phone":"07700 900111","role":"junior_lead"},{"full_name":"Pat Coach","phone":"07700 900222","role":"coach","age_group":"u13"}]`, true)
	if err != nil {
		t.Fatalf("valid contacts rejected: %v", err)
	}
	if len(contacts) != 2 || contacts[0].Email != "sam@example.invalid" || contacts[1].AgeGroup != "U13" {
		t.Fatalf("unexpected normalised contacts: %+v", contacts)
	}
	if _, err := ParseRegistrationContacts(`[{"full_name":"No Email Lead","phone":"07700 900111","role":"junior_lead"}]`, true); !errors.Is(err, ErrValidation) {
		t.Fatalf("expected validation error for lead without email, got %v", err)
	}
	if _, err := ParseRegistrationContacts(`[{"full_name":"Coach No Age","email":"c@example.invalid","role":"coach"}]`, true); !errors.Is(err, ErrValidation) {
		t.Fatalf("expected validation error for coach without age group, got %v", err)
	}
	if _, err := ParseRegistrationContacts(`[]`, true); !errors.Is(err, ErrValidation) {
		t.Fatalf("expected validation error for empty required contacts, got %v", err)
	}

	grounds, err := ParseRegistrationGrounds(`[{"name":"Meadow Park","address":"12  High   Street","postcode":"m1 1aa","layout_notes":"2 U11 or 1 U15"}]`, true)
	if err != nil {
		t.Fatalf("valid grounds rejected: %v", err)
	}
	if len(grounds) != 1 || grounds[0].Address != "12 High Street" || grounds[0].Postcode != "M1 1AA" {
		t.Fatalf("unexpected normalised grounds: %+v", grounds)
	}
	if _, err := ParseRegistrationGrounds(`[{"name":"Bad Postcode","address":"1 Lane","postcode":"NOTAPC"}]`, true); !errors.Is(err, ErrValidation) {
		t.Fatalf("expected validation error for invalid postcode, got %v", err)
	}

	err = ValidateFormFields([]FormField{
		{Key: "c1", Label: "Contacts 1", Type: "club_contacts"},
		{Key: "c2", Label: "Contacts 2", Type: "club_contacts"},
	})
	if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "Club contacts") {
		t.Fatalf("expected duplicate club_contacts validation error, got %v", err)
	}
	err = ValidateFormFields([]FormField{
		{Key: "g1", Label: "Grounds 1", Type: "club_grounds"},
		{Key: "g2", Label: "Grounds 2", Type: "club_grounds"},
	})
	if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "Home grounds") {
		t.Fatalf("expected duplicate club_grounds validation error, got %v", err)
	}
}
