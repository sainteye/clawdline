package session

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// ReportFilesPerReportLimit bounds how many text/markdown report files a
	// worker may attach to one session delivery or task result.
	ReportFilesPerReportLimit = 8
	// ReportFileBytesLimit bounds each attached UTF-8 text/markdown report file.
	ReportFileBytesLimit = 64 << 10
	// ReportFilesTotalBytesLimit bounds the combined bytes of all report files
	// attached to one report.
	ReportFilesTotalBytesLimit = 256 << 10
	// ReportFileNameBytesLimit bounds each attached report filename in UTF-8 bytes.
	ReportFileNameBytesLimit = 128
)

// ReportFileError is a typed validation refusal for attached report files.
type ReportFileError string

func (e ReportFileError) Error() string { return string(e) }

// ReportFile is one text/markdown report explicitly attached by a worker to a
// child result or Root session delivery. Content is copied into daemon storage
// and omitted from compact metadata projections.
type ReportFile struct {
	Name    string `json:"name"`
	Bytes   int    `json:"bytes"`
	SHA256  string `json:"sha256"`
	Content string `json:"content,omitempty"`
}

// ReportFileMeta returns the metadata-only view (without inline Content).
func (f ReportFile) Meta() ReportFile {
	return ReportFile{Name: f.Name, Bytes: f.Bytes, SHA256: f.SHA256}
}

// ValidateReportFileName accepts only plain single-segment filenames without
// path separators, traversal, NUL, or control characters.
func ValidateReportFileName(name string) bool {
	if name == "" || len(name) > ReportFileNameBytesLimit || strings.TrimSpace(name) != name || !utf8.ValidString(name) {
		return false
	}
	if name == "." || name == ".." || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return false
	}
	for _, r := range name {
		if r == 0 || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validReportFileSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

// ReadReportFileFromDisk reads one regular UTF-8 text/markdown file without
// following symlinks, enforcing ReportFileBytesLimit.
func ReadReportFileFromDisk(path string) (ReportFile, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return ReportFile{}, err
	}
	if !before.Mode().IsRegular() {
		return ReportFile{}, ReportFileError("report_file_invalid")
	}
	name := filepath.Base(path)
	if !ValidateReportFileName(name) {
		return ReportFile{}, ReportFileError("report_file_invalid_name")
	}
	f, err := os.Open(path)
	if err != nil {
		return ReportFile{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return ReportFile{}, err
	}
	if !info.Mode().IsRegular() || !os.SameFile(before, info) {
		return ReportFile{}, ReportFileError("report_file_invalid")
	}
	raw, err := io.ReadAll(io.LimitReader(f, ReportFileBytesLimit+1))
	if err != nil {
		return ReportFile{}, err
	}
	if len(raw) > ReportFileBytesLimit {
		return ReportFile{}, ReportFileError("report_file_too_large")
	}
	if bytes.ContainsRune(raw, 0) || !utf8.Valid(raw) {
		return ReportFile{}, ReportFileError("report_file_not_utf8")
	}
	sum := sha256.Sum256(raw)
	return ReportFile{
		Name:    name,
		Bytes:   len(raw),
		SHA256:  hex.EncodeToString(sum[:]),
		Content: string(raw),
	}, nil
}

// ValidateReportFiles validates count, filename safety, uniqueness (case-
// folded so case-insensitive filesystems cannot collide), UTF-8 text rules,
// per-file and total byte limits, and digest consistency.
func ValidateReportFiles(files []ReportFile, requireContent bool) ([]ReportFile, error) {
	if len(files) == 0 {
		return nil, nil
	}
	if len(files) > ReportFilesPerReportLimit {
		return nil, ReportFileError("report_files_too_many")
	}
	seen := make(map[string]bool, len(files))
	out := make([]ReportFile, 0, len(files))
	total := 0
	for _, f := range files {
		if !ValidateReportFileName(f.Name) {
			return nil, ReportFileError("report_file_invalid_name")
		}
		folded := strings.ToLower(f.Name)
		if seen[folded] {
			return nil, ReportFileError("report_file_duplicate")
		}
		seen[folded] = true
		if requireContent || f.Content != "" {
			if len(f.Content) > ReportFileBytesLimit {
				return nil, ReportFileError("report_file_too_large")
			}
			if strings.ContainsRune(f.Content, 0) || !utf8.ValidString(f.Content) {
				return nil, ReportFileError("report_file_not_utf8")
			}
			sum := sha256.Sum256([]byte(f.Content))
			digest := hex.EncodeToString(sum[:])
			if f.SHA256 != "" && f.SHA256 != digest {
				return nil, ReportFileError("report_file_invalid")
			}
			if f.Bytes != 0 && f.Bytes != len(f.Content) {
				return nil, ReportFileError("report_file_invalid")
			}
			f.Bytes = len(f.Content)
			f.SHA256 = digest
		} else {
			if f.Bytes < 0 || f.Bytes > ReportFileBytesLimit || !validReportFileSHA256(f.SHA256) {
				return nil, ReportFileError("report_file_invalid")
			}
		}
		total += f.Bytes
		if total > ReportFilesTotalBytesLimit {
			return nil, ReportFileError("report_files_total_too_large")
		}
		out = append(out, f)
	}
	return out, nil
}

// PersistReportFiles writes validated report files with Content into dir using
// 0700 directory and 0600 files, and returns metadata-only copies.
func PersistReportFiles(dir string, files []ReportFile) ([]ReportFile, error) {
	checked, err := ValidateReportFiles(files, true)
	if err != nil || len(checked) == 0 {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	meta := make([]ReportFile, 0, len(checked))
	for _, f := range checked {
		target := filepath.Join(dir, f.Name)
		tmp := filepath.Join(dir, fmt.Sprintf(".%s.tmp-%d", f.Name, os.Getpid()))
		if err := os.WriteFile(tmp, []byte(f.Content), 0o600); err != nil {
			return nil, err
		}
		if err := os.Rename(tmp, target); err != nil {
			_ = os.Remove(tmp)
			return nil, err
		}
		meta = append(meta, f.Meta())
	}
	return meta, nil
}

// ReadPersistedReportFile reads one explicitly attached report file from dir,
// verifying the name against the task's attached metadata list and checking its
// SHA-256 digest before returning content.
func ReadPersistedReportFile(dir string, attached []ReportFile, name string) (ReportFile, error) {
	if !ValidateReportFileName(name) {
		return ReportFile{}, ReportFileError("report_file_invalid_name")
	}
	var expected *ReportFile
	for i := range attached {
		if attached[i].Name == name {
			expected = &attached[i]
			break
		}
	}
	if expected == nil {
		return ReportFile{}, os.ErrNotExist
	}
	read, err := ReadReportFileFromDisk(filepath.Join(dir, name))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ReportFile{}, os.ErrNotExist
		}
		return ReportFile{}, err
	}
	if read.SHA256 != expected.SHA256 || read.Bytes != expected.Bytes {
		return ReportFile{}, ReportFileError("report_file_invalid")
	}
	return read, nil
}
