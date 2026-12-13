package goal

// investigationAnswerSize caps one answer in the goal journal.
const investigationAnswerSize = 1500

// Investigation is one question the planner asked an investigator while
// planning, and the report it got back. The planner's later steps see the
// answers instead of asking again.
type Investigation struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
	// Model is the model that answered.
	Model string `json:"model,omitempty"`
}

// Line renders the investigation for the goal journal.
func (i Investigation) Line() string {
	return Compact("Q: "+i.Question+" → "+i.Answer, investigationAnswerSize)
}

func (s *State) noteInvestigations(investigations []Investigation) {
	for _, investigation := range investigations {
		s.note(EntryInvestigation, "", investigation.Line())
	}
}
