package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReportFilesValidatePersistAndRead(t *testing.T) {
	src := t.TempDir()
	reportPath := filepath.Join(src, "audit-report.md")
	body := "# Audit Report\n\nAll checks passed.\n"
	if err := os.WriteFile(reportPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	read, err := ReadReportFileFromDisk(reportPath)
	if err != nil {
		t.Fatalf("ReadReportFileFromDisk: %v", err)
	}
	if read.Name != "audit-report.md" || read.Bytes != len(body) || read.Content != body || len(read.SHA256) != 64 {
		t.Fatalf("unexpected report file: %+v", read)
	}

	storeDir := filepath.Join(t.TempDir(), "report-files")
	meta, err := PersistReportFiles(storeDir, []ReportFile{read})
	if err != nil {
		t.Fatalf("PersistReportFiles: %v", err)
	}
	if len(meta) != 1 || meta[0].Content != "" || meta[0].Name != "audit-report.md" || meta[0].SHA256 != read.SHA256 {
		t.Fatalf("unexpected persisted metadata: %+v", meta)
	}
	// Source deletion must not affect reading the persisted copy.
	if err := os.Remove(reportPath); err != nil {
		t.Fatal(err)
	}
	got, err := ReadPersistedReportFile(storeDir, meta, "audit-report.md")
	if err != nil {
		t.Fatalf("ReadPersistedReportFile: %v", err)
	}
	if got.Content != body || got.SHA256 != read.SHA256 || got.Bytes != len(body) {
		t.Fatalf("persisted content mismatch: %+v", got)
	}

	// Unattached file sitting in the same directory must not be readable.
	if err := os.WriteFile(filepath.Join(storeDir, "unattached.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPersistedReportFile(storeDir, meta, "unattached.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unattached file read err = %v, want os.ErrNotExist", err)
	}
	if _, err := ReadPersistedReportFile(storeDir, meta, "../audit-report.md"); err != ReportFileError("report_file_invalid_name") {
		t.Fatalf("traversal read err = %v, want report_file_invalid_name", err)
	}

	// Reusing the same filename in a later report stores a new content-addressed
	// blob and NEVER overwrites or breaks the earlier report's persisted copy.
	v2 := ReportFile{Name: "audit-report.md", Content: "# Audit Report v2\n\nNew content.\n"}
	meta2, err := PersistReportFiles(storeDir, []ReportFile{v2})
	if err != nil {
		t.Fatalf("PersistReportFiles v2: %v", err)
	}
	stillV1, err := ReadPersistedReportFile(storeDir, meta, "audit-report.md")
	if err != nil || stillV1.Content != body {
		t.Fatalf("v1 report broken after v2 with same filename: %+v %v", stillV1, err)
	}
	gotV2, err := ReadPersistedReportFile(storeDir, meta2, "audit-report.md")
	if err != nil || gotV2.Content != v2.Content {
		t.Fatalf("v2 report mismatch: %+v %v", gotV2, err)
	}

	// Symlinked intermediate subdirectory is rejected by os.OpenRoot.
	baseDir := t.TempDir()
	outsideDir := t.TempDir()
	if err := os.Symlink(outsideDir, filepath.Join(baseDir, "tasks")); err != nil {
		t.Fatal(err)
	}
	if _, err := PersistReportFilesIn(baseDir, filepath.Join("tasks", "t1"), []ReportFile{v2}); err == nil {
		t.Fatal("PersistReportFilesIn followed symlinked intermediate directory")
	}

	// Tampered content blob must fail digest verification.
	if err := os.WriteFile(filepath.Join(storeDir, persistedReportBlobName(meta[0].SHA256)), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPersistedReportFile(storeDir, meta, "audit-report.md"); err != ReportFileError("report_file_invalid") {
		t.Fatalf("tampered file read err = %v, want report_file_invalid", err)
	}
}

func TestReportFilesBoundsAndRejections(t *testing.T) {
	dir := t.TempDir()

	// Symlink and directory are refused.
	target := filepath.Join(dir, "real.md")
	if err := os.WriteFile(target, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.md")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadReportFileFromDisk(link); err != ReportFileError("report_file_invalid") {
		t.Fatalf("symlink err = %v, want report_file_invalid", err)
	}
	if _, err := ReadReportFileFromDisk(dir); err != ReportFileError("report_file_invalid") {
		t.Fatalf("dir err = %v, want report_file_invalid", err)
	}

	// Binary / NUL / invalid UTF-8 refused.
	nulPath := filepath.Join(dir, "nul.txt")
	if err := os.WriteFile(nulPath, []byte("a\x00b"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadReportFileFromDisk(nulPath); err != ReportFileError("report_file_not_utf8") {
		t.Fatalf("nul file err = %v, want report_file_not_utf8", err)
	}
	badUTF8 := filepath.Join(dir, "bad.txt")
	if err := os.WriteFile(badUTF8, []byte{0xff, 0xfe}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadReportFileFromDisk(badUTF8); err != ReportFileError("report_file_not_utf8") {
		t.Fatalf("bad utf8 err = %v, want report_file_not_utf8", err)
	}

	// Per-file byte limit.
	bigPath := filepath.Join(dir, "big.md")
	if err := os.WriteFile(bigPath, []byte(strings.Repeat("x", ReportFileBytesLimit+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadReportFileFromDisk(bigPath); err != ReportFileError("report_file_too_large") {
		t.Fatalf("oversized file err = %v, want report_file_too_large", err)
	}

	// Invalid names.
	for _, bad := range []string{"", ".", "..", "a/b.md", `a\b.md`, "a..b.md", " bad.md", "bad\n.md", strings.Repeat("a", ReportFileNameBytesLimit+1)} {
		if ValidateReportFileName(bad) {
			t.Errorf("ValidateReportFileName(%q) = true, want false", bad)
		}
	}

	// Count limit (> 8).
	tooMany := make([]ReportFile, ReportFilesPerReportLimit+1)
	for i := range tooMany {
		tooMany[i] = ReportFile{Name: strings.Repeat("f", i+1) + ".md", Content: "ok"}
	}
	if _, err := ValidateReportFiles(tooMany, true); err != ReportFileError("report_files_too_many") {
		t.Fatalf("too many files err = %v, want report_files_too_many", err)
	}

	// Case-folded duplicate name refused.
	if _, err := ValidateReportFiles([]ReportFile{
		{Name: "Report.md", Content: "a"},
		{Name: "report.md", Content: "b"},
	}, true); err != ReportFileError("report_file_duplicate") {
		t.Fatalf("duplicate err = %v, want report_file_duplicate", err)
	}

	// Total byte limit (> 256 KiB across 5 valid files).
	chunk := strings.Repeat("a", ReportFileBytesLimit)
	overTotal := []ReportFile{
		{Name: "1.md", Content: chunk},
		{Name: "2.md", Content: chunk},
		{Name: "3.md", Content: chunk},
		{Name: "4.md", Content: chunk},
		{Name: "5.md", Content: "x"},
	}
	if _, err := ValidateReportFiles(overTotal, true); err != ReportFileError("report_files_total_too_large") {
		t.Fatalf("total too large err = %v, want report_files_total_too_large", err)
	}
}
