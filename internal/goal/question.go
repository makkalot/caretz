package goal

import "fmt"

// Who asks a paused goal's question.
const (
	AskerPlanner = "planner"
	AskerWorker  = "worker"
	// AskerHarness is the goal itself: evidence that changed, a check the
	// sandbox refused, or checks that keep failing.
	AskerHarness = "harness"
)

// answerStage is where an answer to the pending question sends the goal.
func (s State) answerStage() Stage {
	if s.Stage == AwaitingApproval || len(s.Tasks) == 0 || s.PendingEdit != nil || s.PausedFrom == Planning || !s.PausedFrom.Running() {
		return Planning
	}
	return s.PausedFrom
}

// QuestionRoute says who asked the pending question and what an answer
// does next, so the user knows whom they answer. asker is "" for a pause
// recorded before goals noted who asked.
func QuestionRoute(s State) (asker, next string) {
	task := ""
	if s.QuestionTask != "" {
		task = s.ShortTaskID(s.QuestionTask)
		if index := s.TaskIndex(s.QuestionTask); index >= 0 {
			task += " (" + Preview(s.Tasks[index].Title, 60) + ")"
		}
	}
	switch {
	case s.QuestionFrom == AskerWorker && task != "":
		asker = "the worker of task " + task
	case s.QuestionFrom == AskerWorker:
		asker = "a task's worker"
	case s.QuestionFrom == AskerPlanner || s.Stage == AwaitingApproval || s.PendingEvidence != nil:
		asker = "the planner"
	case s.QuestionFrom == AskerHarness:
		asker = "the goal harness"
	}
	switch s.answerStage() {
	case Planning:
		next = "the planner, which makes a new plan with it"
	case Replanning:
		next = "the planner, which revises the remaining tasks with it"
	case Verifying:
		next = "the goal harness, which reruns final verification"
		if len(s.TamperedEvidence) > 0 {
			next = "the goal harness: the changed files become the new baseline, then final verification reruns"
		}
	case Working:
		next = "the next worker, which gets your answer in its prompt"
		if s.QuestionFrom == AskerWorker && s.QuestionTask != "" {
			next = fmt.Sprintf("the worker of task %s, which reruns the task with it", s.ShortTaskID(s.QuestionTask))
		}
	default:
		next = "the goal, which continues where it paused"
	}
	return asker, next
}

// QuestionRouteLines renders QuestionRoute as "Asked by" and "Your answer
// goes to" lines.
func QuestionRouteLines(s State) string {
	asker, next := QuestionRoute(s)
	lines := ""
	if asker != "" {
		lines = "Asked by: " + asker + "\n"
	}
	return lines + "Your answer goes to: " + next
}
