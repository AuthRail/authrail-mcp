package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPolicyAnswerKeepsFalseAndRejectsCompetingFormats(t *testing.T) {
	value := false
	text := "competing"
	input := policyAuthoringTurnInput{SessionID: "00000000-0000-4000-8000-000000000001", IdempotencyKey: "00000000-0000-4000-8000-000000000002", Revision: 2, Answers: []policyAuthoringAnswer{{QuestionID: "human-review", Boolean: &value}}}
	_, body, err := preparePolicyAnswer(input)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(body)
	if !strings.Contains(string(encoded), `"value":false`) {
		t.Fatal("false guided answer was lost")
	}
	input.Answers[0].Text = &text
	if _, _, err := preparePolicyAnswer(input); err == nil {
		t.Fatal("competing guided formats accepted")
	}
}
