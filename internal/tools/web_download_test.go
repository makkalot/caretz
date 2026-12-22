package tools

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func fetchFile(t *testing.T, r *Registry, url string, resp *http.Response) (content, savedExt, savedData string, err error) {
	t.Helper()
	r.HTTPClient = roundTripFunc(func(*http.Request) (*http.Response, error) { return resp, nil })
	ctx := WithFileSaver(context.Background(), func(tool, ext string, data []byte) (string, error) {
		if tool != "WebFetch" {
			t.Errorf("saved for tool %q", tool)
		}
		savedExt, savedData = ext, string(data)
		return "/saved/file" + ext, nil
	})
	msg, err := r.HandleToolCallContext(ctx, makeToolCall("WebFetch", "fetch", map[string]any{"url": url}))
	return msg.Content, savedExt, savedData, err
}

func TestWebFetchSavesFiles(t *testing.T) {
	const png = "\x89PNG\r\n\x1a\n\x00\xff"
	for _, tc := range []struct{ name, contentType, path, body, ext, hint string }{
		{"declared image", "image/png", "/logo", png, ".png", "LocalImage is not configured"},
		{"type with parameters", "application/pdf; charset=binary", "/paper", "%PDF-1.7", ".pdf", "pdftotext"},
		{"office document", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "/spec", "PK\x03\x04", ".docx", "pandoc"},
		{"video", "video/mp4", "/clip", "\x00\x00", ".mp4", "ffprobe"},
		{"generic type, extension in URL", "application/octet-stream", "/sheet.XLSX", "PK\x03\x04", ".xlsx", "pandoc"},
		{"generic type, known bytes", "application/octet-stream", "/download", png, ".png", "LocalImage"},
		{"no type, known bytes", "", "/download", "%PDF-1.7", ".pdf", "pdftotext"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content, ext, data, err := fetchFile(t, &Registry{}, "http://1.1.1.1"+tc.path, textResponse(200, tc.contentType, tc.body))
			if err != nil || ext != tc.ext || data != tc.body {
				t.Fatalf("saved %q as %q, error %v; want %q as %q", data, ext, err, tc.body, tc.ext)
			}
			for _, want := range []string{"Saved file: /saved/file" + tc.ext, tc.hint} {
				if !strings.Contains(content, want) {
					t.Errorf("result missing %q:\n%s", want, content)
				}
			}
		})
	}
}

func TestWebFetchKeepsTextInline(t *testing.T) {
	for _, tc := range []struct{ contentType, body string }{
		{"", "plain words"},
		{"image/svg+xml", `<svg><text>label</text></svg>`},
	} {
		content, ext, _, err := fetchFile(t, &Registry{}, "http://1.1.1.1/x", textResponse(200, tc.contentType, tc.body))
		if err != nil || ext != "" || !strings.HasSuffix(content, tc.body) {
			t.Errorf("type %q: got %q, saved as %q, error %v", tc.contentType, content, ext, err)
		}
	}
}

func TestWebFetchRejectsFilesItCannotKeepWhole(t *testing.T) {
	declared := textResponse(200, "video/mp4", "x")
	declared.ContentLength = maxWebDownload + 1
	undeclared := textResponse(200, "video/mp4", strings.Repeat("x", maxWebDownload+1))
	undeclared.ContentLength = -1
	for name, resp := range map[string]*http.Response{"declared size": declared, "undeclared size": undeclared} {
		_, ext, _, err := fetchFile(t, &Registry{}, "http://1.1.1.1/clip", resp)
		if err == nil || !strings.Contains(err.Error(), "25 MiB download limit") || ext != "" {
			t.Errorf("%s: saved as %q, error %v", name, ext, err)
		}
	}

	r := &Registry{HTTPClient: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return textResponse(200, "image/png", "x"), nil
	})}
	_, err := r.HandleToolCall(makeToolCall("WebFetch", "fetch", map[string]any{"url": "http://1.1.1.1/a.png"}))
	if err == nil || !strings.Contains(err.Error(), "does not save files") {
		t.Errorf("fetch without a file saver: error %v", err)
	}
}

func TestWebFetchRejectsUnsupportedFiles(t *testing.T) {
	for _, tc := range []struct{ contentType, path string }{
		{"application/x-msdownload", "/setup.pdf"},
		{"application/zip", "/source.zip"},
	} {
		_, ext, _, err := fetchFile(t, &Registry{}, "http://1.1.1.1"+tc.path, textResponse(200, tc.contentType, "MZ"))
		if err == nil || !strings.Contains(err.Error(), "unsupported content type") || ext != "" {
			t.Errorf("%s: saved as %q, error %v", tc.contentType, ext, err)
		}
	}
	if _, ext, _, err := fetchFile(t, &Registry{}, "http://127.0.0.1/a.png", textResponse(200, "image/png", "x")); err == nil || ext != "" {
		t.Errorf("private address: saved as %q, error %v", ext, err)
	}
}
