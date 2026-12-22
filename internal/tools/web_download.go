package tools

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
)

const (
	maxWebDownload     = 25 * 1024 * 1024
	webDownloadTimeout = 2 * time.Minute
)

// FileSaver stores a file a tool downloaded and returns its path. ext includes
// the leading dot.
type FileSaver func(tool, ext string, data []byte) (string, error)

type fileSaverKey struct{}

// WithFileSaver lets tools called with ctx keep downloaded files.
func WithFileSaver(ctx context.Context, save FileSaver) context.Context {
	return context.WithValue(ctx, fileSaverKey{}, save)
}

func fileSaverFromContext(ctx context.Context) FileSaver {
	save, _ := ctx.Value(fileSaverKey{}).(FileSaver)
	return save
}

type webFileKind int

const (
	webFileImage webFileKind = iota + 1
	webFilePDF
	webFileDocument
	webFileMedia
)

// webFileKinds lists the file extensions WebFetch saves.
var webFileKinds = map[string]webFileKind{
	".png": webFileImage, ".jpg": webFileImage, ".gif": webFileImage, ".webp": webFileImage,
	".pdf": webFilePDF,
	".doc": webFileDocument, ".docx": webFileDocument, ".odt": webFileDocument, ".epub": webFileDocument,
	".xls": webFileDocument, ".xlsx": webFileDocument, ".ods": webFileDocument,
	".ppt": webFileDocument, ".pptx": webFileDocument, ".odp": webFileDocument,
	".mp4": webFileMedia, ".webm": webFileMedia, ".mov": webFileMedia,
	".mp3": webFileMedia, ".m4a": webFileMedia, ".wav": webFileMedia, ".ogg": webFileMedia,
}

var webFileExtensions = map[string]string{
	"image/png":          ".png",
	"image/jpeg":         ".jpg",
	"image/gif":          ".gif",
	"image/webp":         ".webp",
	"application/pdf":    ".pdf",
	"application/msword": ".doc",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   ".docx",
	"application/vnd.oasis.opendocument.text":                                   ".odt",
	"application/epub+zip":                                                      ".epub",
	"application/vnd.ms-excel":                                                  ".xls",
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         ".xlsx",
	"application/vnd.oasis.opendocument.spreadsheet":                            ".ods",
	"application/vnd.ms-powerpoint":                                             ".ppt",
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": ".pptx",
	"application/vnd.oasis.opendocument.presentation":                           ".odp",
	"video/mp4":       ".mp4",
	"video/webm":      ".webm",
	"video/quicktime": ".mov",
	"audio/mpeg":      ".mp3",
	"audio/mp4":       ".m4a",
	"audio/x-m4a":     ".m4a",
	"audio/wav":       ".wav",
	"audio/wave":      ".wav",
	"audio/x-wav":     ".wav",
	"audio/ogg":       ".ogg",
	"application/ogg": ".ogg",
}

// webFileExtension returns the extension to save a response under, or "" when
// it isn't a supported file. Servers often send files with a generic type, so
// those fall back to the URL's extension and then to the first bytes.
func webFileExtension(contentType, urlPath string, head []byte) string {
	mediaType, _, _ := mime.ParseMediaType(contentType)
	if ext := webFileExtensions[mediaType]; ext != "" {
		return ext
	}
	switch mediaType {
	case "", "application/octet-stream", "binary/octet-stream", "application/zip":
	default:
		return ""
	}
	ext := strings.ToLower(path.Ext(urlPath))
	if ext == ".jpeg" {
		ext = ".jpg"
	}
	if webFileKinds[ext] != 0 {
		return ext
	}
	return webFileExtensions[http.DetectContentType(head)]
}

// saveWebFile saves a response body and describes where it went and how to
// read it. A partial file is useless, so one over the limit is an error.
func (r *Registry) saveWebFile(ctx context.Context, resp *http.Response, body *bufio.Reader, ext string) (string, error) {
	save := fileSaverFromContext(ctx)
	if save == nil {
		return "", fmt.Errorf("cannot fetch a %s file: this session does not save files", ext)
	}
	tooLarge := fmt.Errorf("file is larger than the %d MiB download limit", maxWebDownload/(1024*1024))
	if resp.ContentLength > maxWebDownload {
		return "", tooLarge
	}
	data, err := io.ReadAll(io.LimitReader(body, maxWebDownload+1))
	if err != nil {
		return "", fmt.Errorf("read http response: %w", err)
	}
	if len(data) > maxWebDownload {
		return "", tooLarge
	}
	saved, err := save("WebFetch", ext, data)
	if err != nil {
		return "", fmt.Errorf("save downloaded file: %w", err)
	}
	return fmt.Sprintf("Saved file: %s\n%d bytes. %s", saved, len(data), r.webFileHint(webFileKinds[ext])), nil
}

func (r *Registry) webFileHint(kind webFileKind) string {
	switch kind {
	case webFileImage:
		if r.localImageEnabled() {
			return "Use LocalImage to look at it."
		}
		return "LocalImage is not configured, so its contents can't be viewed here."
	case webFilePDF:
		return "Extract its text with Bash, for example pdftotext if installed."
	case webFileDocument:
		return "Extract its text with Bash, for example pandoc, textutil or unzip if installed."
	default:
		return "Inspect it with Bash, for example ffprobe or ffmpeg if installed."
	}
}
