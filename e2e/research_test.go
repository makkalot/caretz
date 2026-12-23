//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/makkalot/caretz/internal/app"
	sessionstore "github.com/makkalot/caretz/internal/sessions"
)

const researchSource = "https://93.184.216.34/evidence"

func TestResearchResumesAfterKilledProcess(t *testing.T) {
	workspace, config, home := t.TempDir(), t.TempDir(), t.TempDir()
	settings := `{"profiles":{"general":{"toolConfig":{"webSearch":{"maxPerTurn":1}},"permissions":{"deny":["WebFetch(domain:8.8.8.8)"]}}}}`
	if err := os.WriteFile(filepath.Join(config, "config.json"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	run := func(mode, parentID, runID string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestResearchChildProcess$")
		cmd.Env = append(os.Environ(),
			"CARETZ_RESEARCH_TEST_MODE="+mode, "CARETZ_RESEARCH_TEST_WORKSPACE="+workspace,
			"CARETZ_RESEARCH_TEST_CONFIG="+config, "CARETZ_RESEARCH_TEST_PARENT="+parentID,
			"CARETZ_RESEARCH_TEST_RUN="+runID, "HOME="+home, "CARETZ_E2E_BINARY="+os.Args[0],
			"BRAVE_SEARCH_API_KEY=fixture", "TAVILY_API_KEY=", "CARETZ_E2E_BRAVE_SEARCH_URL=",
		)
		return cmd.CombinedOutput()
	}
	output, err := run("kill", "", "")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != -1 || strings.Contains(string(output), "unexpected") {
		t.Fatalf("first process did not stop in the writer: %v\n%s", err, output)
	}
	if _, err := os.Stat(filepath.Join(workspace, "writer-entered")); err != nil {
		t.Fatalf("first process did not reach the writer: %v\n%s", err, output)
	}
	base := filepath.Join(config, "sessions")
	parents, err := sessionstore.List(base)
	if err != nil || len(parents) != 1 {
		t.Fatalf("top-level sessions = %v, %v", parents, err)
	}
	parent := parents[0]
	entries, err := os.ReadDir(filepath.Join(base, parent.AdapterType))
	if err != nil {
		t.Fatal(err)
	}
	var runID string
	prefix := parent.ID + "-flow-"
	for _, entry := range entries {
		if suffix, ok := strings.CutPrefix(entry.Name(), prefix); ok && len(suffix) == 36 {
			runID = entry.Name()
			break
		}
	}
	if runID == "" {
		t.Fatal("research run was not saved")
	}
	output, err = run("resume", parent.ID, runID)
	if err != nil || !strings.Contains(string(output), "I found verified evidence.") {
		t.Fatalf("resumed process: %v\n%s", err, output)
	}
	report, err := os.ReadFile(filepath.Join(base, parent.AdapterType, runID, "report.md"))
	if err != nil || !strings.Contains(string(report), "Source supports the answer [1]") ||
		!strings.Contains(string(report), researchSource) || strings.Contains(string(report), "invented quote") ||
		!strings.Contains(string(report), "web search limit reached") ||
		!strings.Contains(string(report), "8.8.8.8: web access denied by permission policy") {
		t.Fatalf("saved report = %s, %v", report, err)
	}
}

func TestResearchChildProcess(t *testing.T) {
	mode := os.Getenv("CARETZ_RESEARCH_TEST_MODE")
	if mode == "" {
		t.Skip("run by TestResearchResumesAfterKilledProcess")
	}
	workspace := os.Getenv("CARETZ_RESEARCH_TEST_WORKSPACE")
	fake := &researchTransport{t: t, kill: mode == "kill", workspace: workspace}
	old := http.DefaultTransport
	http.DefaultTransport = fake
	t.Cleanup(func() { http.DefaultTransport = old })
	args := []string{"--workspace", workspace, "--config-root", os.Getenv("CARETZ_RESEARCH_TEST_CONFIG"),
		"--no-model-discovery", "--base-url", "http://127.0.0.1:19477/v1", "--model", "fixture",
		"--api-key", "fake-key", "--llm-max-attempts", "1", "--no-memory"}
	if fake.kill {
		args = append(args, "-p", "/research --yes What happened?")
	} else {
		args = append(args, "-s", os.Getenv("CARETZ_RESEARCH_TEST_PARENT"), "-p", "/research --resume "+os.Getenv("CARETZ_RESEARCH_TEST_RUN"))
	}
	if code := app.Run(t.Context(), args, os.Stdout, os.Stderr); code != 0 {
		t.Fatalf("caretz exit code = %d", code)
	}
	if fake.kill || fake.writerCalls.Load() != 3 || fake.reports.Load() != 1 {
		t.Fatalf("writer calls = %d, report turns = %d", fake.writerCalls.Load(), fake.reports.Load())
	}
}

type researchTransport struct {
	t            *testing.T
	kill         bool
	workspace    string
	writerCalls  atomic.Int32
	extractCalls atomic.Int32
	reports      atomic.Int32
	searches     atomic.Int32
}

func (f *researchTransport) unexpected(format string, args ...any) (*http.Response, error) {
	err := fmt.Errorf("unexpected "+format, args...)
	f.t.Error(err)
	return nil, err
}

func (f *researchTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	switch {
	case req.URL.Host == "api.search.brave.com" && f.kill:
		if f.searches.Add(1) != 1 {
			return f.unexpected("search after the shared research budget was exhausted")
		}
		return researchResponse(req, "application/json", `{"web":{"results":[{"title":"Evidence","url":"`+researchSource+`"},{"title":"Denied","url":"https://8.8.8.8/denied"},{"title":"Redirect","url":"https://93.184.216.34/redirect"}]}}`), nil
	case req.URL.String() == researchSource && f.kill:
		return researchResponse(req, "text/html", "<p>Observed water rose.</p>"), nil
	case req.URL.String() == "https://93.184.216.34/redirect":
		// Failed fetches are retried after resume; the finished evidence fetch is not.
		resp := researchResponse(req, "text/plain", "")
		resp.StatusCode = http.StatusFound
		resp.Header.Set("Location", "http://127.0.0.1:7777/private")
		return resp, nil
	case req.URL.Host == "127.0.0.1:19477" && req.URL.Path == "/v1/chat/completions":
		return f.chat(req)
	default:
		return f.unexpected("network request %s %s", req.Method, req.URL)
	}
}

func (f *researchTransport) chat(req *http.Request) (*http.Response, error) {
	defer func() { _ = req.Body.Close() }()
	var input struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
		Tools []json.RawMessage `json:"tools"`
	}
	if err := json.NewDecoder(req.Body).Decode(&input); err != nil {
		return nil, err
	}
	var system string
	for _, msg := range input.Messages {
		if msg.Role == "system" {
			system = msg.Content
		}
	}
	last := input.Messages[len(input.Messages)-1].Content
	if strings.Contains(last, "Full result:") || strings.Contains(last, "Source supports the answer [1]") {
		if f.kill || !strings.Contains(last, researchSource) || strings.Contains(last, "invented quote") {
			return f.unexpected("research report: %s", last)
		}
		f.reports.Add(1)
		return researchChat(req, "I found verified evidence."), nil
	}
	if len(input.Tools) != 0 {
		return f.unexpected("tool definitions in research role: %s", system)
	}
	switch {
	case f.kill && strings.Contains(system, "Plan research"):
		return researchChat(req, `{"questions":["find the source"]}`), nil
	case f.kill && strings.Contains(system, "Extract evidence"):
		if f.extractCalls.Add(1) == 1 {
			return researchChat(req, `{"results":[]}`), nil
		}
		if !strings.Contains(last, "facts must be an array") {
			return f.unexpected("extractor correction prompt: %s", last)
		}
		return researchChat(req, "```json\n"+`{"facts":[{"claim":"Supported","quote":"water rose"},{"claim":"Unsupported","quote":"invented quote"}]}`+"\n```"), nil
	case f.kill && strings.Contains(system, "Review the research"):
		return researchChat(req, `{"questions":["look for one more source"]}`), nil
	case strings.Contains(system, "Answer the question using the numbered verified facts"):
		return f.writeReport(req, last)
	default:
		return f.unexpected("model turn in mode kill=%t: %s\n%s", f.kill, system, last)
	}
}

func (f *researchTransport) writeReport(req *http.Request, last string) (*http.Response, error) {
	switch f.writerCalls.Add(1) {
	case 1:
		if !strings.Contains(last, "water rose") || strings.Contains(last, "invented quote") {
			return f.unexpected("writer evidence: %s", last)
		}
		if f.kill {
			if err := os.WriteFile(filepath.Join(f.workspace, "writer-entered"), nil, 0600); err != nil {
				return nil, err
			}
			process, err := os.FindProcess(os.Getpid())
			if err != nil {
				return nil, err
			}
			return nil, process.Kill()
		}
		return researchChat(req, `{"report":[1]}`), nil
	case 2:
		if !strings.Contains(last, "cannot unmarshal array") {
			return f.unexpected("typed correction prompt: %s", last)
		}
		return researchChat(req, `{"report":"Unknown [9]."}`), nil
	case 3:
		if !strings.Contains(last, "unknown citation [9]") {
			return f.unexpected("citation correction prompt: %s", last)
		}
		return researchChat(req, `{"report":"Source supports the answer [1]."}`), nil
	default:
		return f.unexpected("extra writer request: %s", last)
	}
}

func researchChat(req *http.Request, content string) *http.Response {
	data, _ := json.Marshal(content)
	body := fmt.Sprintf("data: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":%s},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n",
		data)
	return researchResponse(req, "text/event-stream", body)
}

func researchResponse(req *http.Request, contentType, body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {contentType}},
		Body: io.NopCloser(strings.NewReader(body)), Request: req}
}
