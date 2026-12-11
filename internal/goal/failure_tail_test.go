package goal

import (
	"strings"
	"testing"
)

// A go test run whose failing test is followed by long passing output: the
// plain tail showed only passing tests and "FAIL", so the planner could not
// tell which test failed.
func TestFailureTailKeepsTheFailingTestTheEndWouldCut(t *testing.T) {
	var out strings.Builder
	for i := 0; i < 30; i++ {
		out.WriteString("=== RUN   TestPartnersList\n--- PASS: TestPartnersList (0.01s)\n")
	}
	out.WriteString(`=== RUN   TestBackupStartAnswersStartedAndASecondStartIsExit7
    sync_backup_e2e_test.go:208: a second concurrent ` + "`emctl backup start`" + ` exited 0, want 7 (409 conflict)
        stdout: {"message":"Backup started","status":"started"}

        stderr:
--- FAIL: TestBackupStartAnswersStartedAndASecondStartIsExit7 (0.02s)
`)
	long := strings.Repeat(`{"error":{"code":"sync_failed","message":"Failed to resolve 'oauth2.googleapis.com'"}} `, 6)
	for i := 0; i < 10; i++ {
		out.WriteString("=== RUN   TestSyncGmail\n    sync_backup_e2e_test.go:246: answered 502 sync_failed: " + long + "\n--- PASS: TestSyncGmail (0.01s)\n")
	}
	out.WriteString("FAIL\nFAIL\tgithub.com/example/e2e\t19.027s\nFAIL\nmake: *** [e2e-cli] Error 1\nFAIL: make e2e-cli exited non-zero (run1)")

	if plain := OutputTail(out.String(), CheckTailSize); strings.Contains(plain, "TestBackupStart") {
		t.Fatal("the fixture no longer hides the failure from a plain tail")
	}
	got := FailureTail(out.String(), CheckTailSize)
	for _, want := range []string{"--- FAIL: TestBackupStartAnswersStartedAndASecondStartIsExit7", "exited 0, want 7", "FAIL: make e2e-cli exited non-zero (run1)"} {
		if !strings.Contains(got, want) {
			t.Errorf("tail lacks %q:\n%s", want, got)
		}
	}
	if len(got) > CheckTailSize+16 {
		t.Errorf("tail is %d bytes, limit %d", len(got), CheckTailSize)
	}
	if short := "ok\nFAIL: x"; FailureTail(short, CheckTailSize) != short {
		t.Errorf("short output changed")
	}
}

// /goal:why shows each failing script once, its failing test with the
// test's messages, and short last lines; not a wall of raw output.
func TestFailureReportShowsTheFailingTestAndGroupsOneScript(t *testing.T) {
	long := strings.Repeat(`{"error":"sync_failed"} `, 20)
	tail := strings.Join([]string{
		"=== RUN   TestBackupStart",
		"    sync_backup_e2e_test.go:208: second start exited 0, want 7",
		"--- FAIL: TestBackupStart (0.02s)",
		"=== RUN   TestSyncGmail",
		"    sync_backup_e2e_test.go:246: answered 502: " + long,
		"--- PASS: TestSyncGmail (0.01s)",
		"FAIL",
		"FAIL\tgithub.com/example/e2e\t17.274s",
		"make: *** [e2e-cli] Error 1",
		"FAIL: make e2e-cli exited non-zero (run1)",
	}, "\n")
	reason := "exit 1: FAIL: make e2e-cli exited non-zero (run1)"
	state := State{ID: "goal-ab12", Stage: Replanning, Failures: []Failure{
		{Source: "E5", Check: "bash tests/v.sh", Status: CheckFailed, Reason: reason, Tail: tail},
		{Source: "regression goal-ab12-T9", Check: "./tests/v.sh", Status: CheckFailed, Reason: reason, Tail: tail},
	}}
	report := FailureReport(state)
	if strings.Count(report, "Failing lines:") != 1 || !strings.Contains(report, "Same check: regression T9 `./tests/v.sh`") {
		t.Fatalf("one script reported twice:\n%s", report)
	}
	excerpt := strings.SplitN(strings.SplitN(report, "Failing lines:", 2)[1], "Last lines:", 2)[0]
	for _, want := range []string{"--- FAIL: TestBackupStart", "second start exited 0, want 7"} {
		if !strings.Contains(excerpt, want) {
			t.Errorf("failing lines lack %q:\n%s", want, excerpt)
		}
	}
	for _, noise := range []string{"TestSyncGmail", "make: ***", "FAIL\tgithub.com"} {
		if strings.Contains(excerpt, noise) {
			t.Errorf("failing lines include %q:\n%s", noise, excerpt)
		}
	}
	for _, line := range strings.Split(report, "\n") {
		if len([]rune(line)) > reportLineWidth+1 {
			t.Errorf("line of %d characters:\n%s", len([]rune(line)), line)
		}
	}
}
