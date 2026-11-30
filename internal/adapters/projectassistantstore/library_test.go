package projectassistantstore

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func libraryTestPicture(t *testing.T, s Attachments, key pa.BotKey, w int) pa.Attachment {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, 2))); err != nil {
		t.Fatal(err)
	}
	a, err := s.Put(key, "image/png", b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// A reclaim removes only bytes no shown reference names; a removal that
// fails is counted and the next reclaim finishes it; a picture sent again
// after the reclaim started is kept.
func TestLibraryReclaimKeepsSharedBytesAndRetriesFailures(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	fence := inputTestFence()
	key := fence.Key
	pictures := Attachments{Dir: dir}
	shared := libraryTestPicture(t, pictures, key, 3)
	alone := libraryTestPicture(t, pictures, key, 4)
	data := []byte("old notes\n")
	file := inputTestFile("33333333-3333-4333-8333-333333333333", "notes.txt", data)
	if _, err := (Inputs{Dir: dir}).Put(ctx, fence, file, 0, data, true, inputCheck); err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "out.txt"), []byte("result"), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := (Outputs{Dir: dir}).Snapshot(ctx, key, project, "out.txt", false, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	out.ID, out.Name = "result", "out.txt"
	file.Deleted, out.Deleted, alone.Deleted = true, true, true
	deadShared := shared
	deadShared.Deleted = true
	dead := []pa.LibraryFile{
		{Kind: pa.LibraryPicture, Fence: fence, Picture: deadShared},
		{Kind: pa.LibraryPicture, Fence: fence, Picture: alone},
		{Kind: pa.LibraryInput, Fence: fence, Input: file},
		{Kind: pa.LibraryOutput, Fence: fence, Output: out},
	}
	live := []pa.LibraryFile{{Kind: pa.LibraryPicture, Fence: fence, Picture: shared}}
	started := time.Now().Add(time.Second)
	want := alone.Bytes + file.Bytes + out.Bytes
	library := Library{Dir: dir}
	before, err := library.Usage(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if got := library.Measure(key, dead, live); got != want {
		t.Fatalf("measure=%d want %d", got, want)
	}
	failing := Library{Dir: dir, remove: func(path string) error {
		if filepath.Base(path) == alone.ID {
			return errors.New("injected")
		}
		return os.Remove(path)
	}}
	first, err := failing.Reclaim(ctx, key, dead, live, started)
	if err != nil {
		t.Fatal(err)
	}
	if first.Failed != 1 || first.Bytes != file.Bytes+out.Bytes {
		t.Fatalf("first reclaim %+v", first)
	}
	second, err := library.Reclaim(ctx, key, dead, live, started)
	if err != nil {
		t.Fatal(err)
	}
	if second.Failed != 0 || second.Bytes != alone.Bytes {
		t.Fatalf("retry %+v", second)
	}
	if _, err = pictures.Read(key, shared); err != nil {
		t.Fatalf("shared picture removed: %v", err)
	}
	if _, _, err = (Inputs{Dir: dir}).Resolve(ctx, fence, file.ID); err == nil {
		t.Fatal("input still readable")
	}
	after, err := library.Usage(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if before.Bytes-after.Bytes < want || after.Files != 1 {
		t.Fatalf("usage before %+v after %+v", before, after)
	}
	// Sending the shared picture again refreshes it, so a reclaim that
	// started earlier and finds no shown reference still keeps it.
	early := time.Now().Add(-time.Minute)
	if err = os.Chtimes(filepath.Join(pictures.botDir(key), shared.ID), early.Add(-time.Hour), early.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	libraryTestPicture(t, pictures, key, 3)
	if r, err := library.Reclaim(ctx, key, dead, nil, early); err != nil || r.Bytes != 0 || r.Failed != 0 {
		t.Fatalf("resent picture reclaim %+v %v", r, err)
	}
	if _, err = pictures.Read(key, shared); err != nil {
		t.Fatalf("resent picture removed: %v", err)
	}
}

func TestDeleteLibraryFilesCopiesAndMarksEveryFile(t *testing.T) {
	m := pa.Message{ID: "m", Output: &pa.Output{ID: "o"}, Files: []pa.InputFile{{ID: "f"}}, Attachments: []pa.Attachment{{ID: "a"}}}
	next, changed := pa.DeleteLibraryFiles(m)
	if !changed || !next.Output.Deleted || !next.Files[0].Deleted || !next.Attachments[0].Deleted {
		t.Fatalf("marks %+v", next)
	}
	if m.Output.Deleted || m.Files[0].Deleted || m.Attachments[0].Deleted {
		t.Fatal("the original message changed")
	}
	if _, again := pa.DeleteLibraryFiles(next); again {
		t.Fatal("a second delete reported a change")
	}
}
