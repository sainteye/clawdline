package browserbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/privacy"
	bot "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

const (
	MaxUploadPreparations               = 4
	UploadSnapshotRetentionSecondsLimit = 24 * 60 * 60
)

const (
	UploadFileAccess Refusal = "browser_upload_file_access"
	UploadMultiple   Refusal = "browser_upload_multiple"
)

const uploadSnapshotMarker = ".clawdline-upload"

type uploadFile struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

type uploadSource struct {
	scope bot.BotFileScope
	parts *multipart.Reader
}

type uploadRequest struct {
	Tab    int          `json:"tab,omitempty"`
	Label  string       `json:"label"`
	Within string       `json:"within,omitempty"`
	Drop   bool         `json:"drop,omitempty"`
	Picker bool         `json:"picker,omitempty"`
	Paths  []string     `json:"paths,omitempty"`
	Files  []uploadFile `json:"files,omitempty"`
}

func decodeUpload(raw json.RawMessage) (uploadRequest, error) {
	var a uploadRequest
	fields, err := objectFields(raw)
	if err != nil {
		return a, badArg("args", "give a field label and local file paths")
	}
	for key, value := range fields {
		if string(value) == "null" {
			return a, badArg(key, "omit unused upload fields")
		}
		switch key {
		case "tab", "label", "within", "drop", "picker", "paths":
		default:
			return a, badArg(key, "use paths and label, with optional tab, within, drop or picker")
		}
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		if field, ok := err.(*json.UnmarshalTypeError); ok {
			return a, badArg(field.Field, "give a label and an array of local file paths")
		}
		return a, badArg("args", "give a field label and local file paths")
	}
	switch {
	case a.Tab < 0:
		return a, badArg("tab", "use a positive tab number")
	case strings.TrimSpace(a.Label) == "":
		return a, badArg("label", "give the exact file field, picker button or drop zone label")
	case fields["within"] != nil && strings.TrimSpace(a.Within) == "":
		return a, badArg("within", "give the visible name of the enclosing section or omit within")
	case a.Drop && a.Picker:
		return a, badArg("picker", "choose either drop or picker mode")
	case len(a.Paths) == 0:
		return a, badArg("paths", "give one or more local file paths explicitly")
	}
	return a, nil
}

// prepareUpload writes one private snapshot from each authorized source. The
// Session transport supplies the actual bytes from the CLI's open descriptor.
// Bots supply paths that the daemon opens within the Host-derived directory.
func prepareUpload(ctx context.Context, raw json.RawMessage, source uploadSource, snapshot string) (wire json.RawMessage, err error) {
	a, err := decodeUpload(raw)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, Cancelled
	}
	if os.MkdirAll(filepath.Dir(snapshot), 0o700) != nil || os.Mkdir(snapshot, 0o700) != nil {
		return nil, badArg("paths", "the local upload snapshot could not be created; check available storage and retry")
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(snapshot)
		}
	}()
	if os.WriteFile(filepath.Join(snapshot, uploadSnapshotMarker), nil, 0o600) != nil {
		return nil, badArg("paths", "the local upload snapshot could not be recorded; check available storage and retry")
	}
	for i, path := range a.Paths {
		if ctx.Err() != nil {
			return nil, Cancelled
		}
		field := fmt.Sprintf("paths[%d]", i)
		folder := filepath.Join(snapshot, fmt.Sprint(i))
		if os.Mkdir(folder, 0o700) != nil {
			return nil, badArg(field, "the local upload snapshot could not be created; check available storage and retry")
		}
		var file uploadFile
		if source.parts != nil {
			file, err = snapshotUploadPart(ctx, source.parts, path, field, folder)
		} else {
			file, err = snapshotUploadFile(ctx, path, field, source.scope, folder)
		}
		if err != nil {
			return nil, err
		}
		a.Files = append(a.Files, file)
	}
	if source.parts != nil {
		if _, err := source.parts.NextPart(); err != io.EOF {
			return nil, badArg("paths", "the upload stream must end after the explicitly listed files")
		}
	}
	a.Paths = nil
	out, err := json.Marshal(a)
	if err != nil || len(out) > MaxArgBytes {
		return nil, badArg("paths", "split the path list into smaller commands where the website supports it")
	}
	now := time.Now()
	if os.Chtimes(snapshot, now, now) != nil {
		return nil, badArg("paths", "the local upload snapshot could not be finalized; check available storage and retry")
	}
	return out, nil
}

// OpenSessionUploadPath opens a regular file under the CLI caller's own
// filesystem permissions. The caller sends bytes from this descriptor.
func OpenSessionUploadPath(path string) (*os.File, os.FileInfo, error) {
	return openUploadSource(path, "paths", bot.BotFileScope{})
}

func openUploadSource(path, field string, scope bot.BotFileScope) (*os.File, os.FileInfo, error) {
	if strings.TrimSpace(path) == "" || strings.ContainsRune(path, 0) {
		return nil, nil, badArg(field, "give an explicit local file path")
	}
	if scope.Workspace != "" {
		root, relative, ok := scope.Source(path)
		if !ok {
			return nil, nil, badArg(field, "%s", botUploadSourceHint(scope.Scratch))
		}
		physical, err := filepath.EvalSymlinks(root)
		if err != nil || !filepath.IsAbs(physical) || root == scope.Scratch && physical != root {
			return nil, nil, badArg(field, "%s", botUploadSourceHint(scope.Scratch))
		}
		path = filepath.Join(physical, relative)
		if root != scope.Scratch && !app.WorkspaceOutsideBotScratch(path, scope.Scratch) {
			return nil, nil, badArg(field, "%s", botUploadSourceHint(scope.Scratch))
		}
	}
	if !filepath.IsAbs(path) {
		return nil, nil, badArg(field, "give an absolute local file path")
	}
	path = filepath.Clean(path)
	if privacy.CredentialPath(path) {
		return nil, nil, badArg(field, "the path names a credential store; choose a non-sensitive file")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, nil, badArg(field, "the file is unavailable; check the path and try again")
	}
	if privacy.CredentialPath(resolved) {
		return nil, nil, badArg(field, "the path resolves to a credential store; choose a non-sensitive file")
	}
	if scope.Workspace != "" && path != resolved {
		return nil, nil, badArg(field, "the path uses a symlink; use a regular file directly in the Bot's working directory or scratch directory")
	}
	file, info, err := openUploadPath(resolved)
	if err != nil {
		return nil, nil, badArg(field, "the path is unavailable or changed; choose a readable regular file on this machine")
	}
	return file, info, nil
}

func botUploadSourceHint(scratch string) string {
	if scratch == "" {
		return "use a readable file in the Bot's working directory"
	}
	return "use a readable file in your working directory or copy it to " + strconv.Quote(scratch) + " and give its absolute path"
}

type uploadReader struct {
	ctx  context.Context
	file io.Reader
}

func (r uploadReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.file.Read(p)
}

func snapshotUploadFile(ctx context.Context, path, field string, scope bot.BotFileScope, folder string) (uploadFile, error) {
	source, before, err := openUploadSource(path, field, scope)
	if err != nil {
		return uploadFile{}, err
	}
	defer source.Close()
	file, err := saveUploadFile(ctx, folder, filepath.Base(path), field, source)
	if err != nil {
		return uploadFile{}, err
	}
	after, err := source.Stat()
	if err != nil || file.Bytes != before.Size() || file.Bytes != after.Size() || !after.ModTime().Equal(before.ModTime()) {
		return uploadFile{}, badArg(field, "the file changed while preparing the upload; choose a stable copy and retry")
	}
	return file, nil
}

func snapshotUploadPart(ctx context.Context, parts *multipart.Reader, name, field, folder string) (uploadFile, error) {
	if filepath.Base(name) != name || name == "." || name == ".." ||
		strings.TrimSpace(name) == "" || strings.ContainsAny(name, "/\\\x00\r\n") || privacy.CredentialPath(name) {
		return uploadFile{}, badArg(field, "use a non-sensitive file with a plain filename")
	}
	part, err := parts.NextPart()
	if err != nil || part.FormName() != "file" || part.FileName() != name {
		return uploadFile{}, badArg(field, "the local file stream does not match the requested attachment")
	}
	return saveUploadFile(ctx, folder, name, field, part)
}

func saveUploadFile(ctx context.Context, folder, name, field string, contents io.Reader) (uploadFile, error) {
	address := filepath.Join(folder, name)
	snapshot, err := os.OpenFile(address, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return uploadFile{}, badArg(field, "the upload snapshot could not be opened; check available storage and retry")
	}
	size, copyErr := io.Copy(snapshot, uploadReader{ctx: ctx, file: contents})
	closeErr := snapshot.Close()
	if ctx.Err() != nil {
		return uploadFile{}, Cancelled
	}
	if copyErr != nil || closeErr != nil {
		return uploadFile{}, badArg(field, "the upload snapshot could not be saved; check available storage and file access")
	}
	return uploadFile{Path: address, Name: name, Bytes: size}, nil
}

func knownUnattached(message string) bool {
	switch Refusal(message) {
	case UploadFileAccess, UploadMultiple, FieldUnavailable, NotFound, ElementAmbiguous,
		Cancelled, ExtensionReloadRequired, SessionBusy:
		return true
	}
	return false
}

func uploadFailure(message string) error {
	switch Refusal(message) {
	case UploadFileAccess:
		return &ArgError{Code: UploadFileAccess, Field: "paths", Message: "Chrome has not granted local file access to this extension; use the browser's file picker or restore the extension setting"}
	case UploadMultiple:
		return &ArgError{Code: UploadMultiple, Field: "paths", Message: "this file picker accepts one file; give one path or choose a multiple-files control"}
	case FieldUnavailable:
		return &ArgError{Code: FieldUnavailable, Field: "label", Message: "choose an enabled file field or drop zone; use picker only for a standalone file-picker button"}
	case NotFound, ElementAmbiguous:
		return &ArgError{Code: Refusal(message), Field: "label", Message: "give an exact, unique upload label; use within to disambiguate named sections"}
	case EditRejected:
		return &ArgError{Code: EditRejected, Field: "paths", Message: "Chrome could not confirm the attachment; check the page and file before retrying"}
	}
	return extensionFailure("upload", message)
}
