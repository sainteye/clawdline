package projectsops

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/projectfiles"
)

func TestProjectFilesRouteListsReadsAndComparesWrites(t *testing.T) {
	s := newProjectFixture(t, Options{})
	path := filepath.Join(s.root, "AGENTS.md")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	request := s.request
	base := "/v1/projects/" + s.place + "/files"
	list := request("GET", base, "", "", s.local)
	if list.Code != 200 {
		t.Fatalf("list: %d %s", list.Code, list.Body.String())
	}
	var catalog projectfiles.Listing
	if err := json.Unmarshal(list.Body.Bytes(), &catalog); err != nil {
		t.Fatal(err)
	}
	var id string
	for _, f := range catalog.Files {
		if f.Location == "AGENTS.md" {
			id = f.ID
			break
		}
	}
	if id == "" {
		t.Fatal("AGENTS.md absent")
	}
	fileURL := base + "/" + id
	read := request("GET", fileURL, "", "", s.local)
	var before projectfiles.Content
	if err := json.Unmarshal(read.Body.Bytes(), &before); err != nil || before.Text != "before" {
		t.Fatalf("read: %d %s %v", read.Code, read.Body.String(), err)
	}
	update := `{"expected_version":"` + before.Version + `","content":"after"}`
	unauthorized := request("PUT", fileURL, update, "once", "")
	if unauthorized.Code == 200 {
		t.Fatal("unauthorized write accepted")
	}
	write := request("PUT", fileURL, update, "once", s.local)
	if write.Code != 200 {
		t.Fatalf("write: %d %s", write.Code, write.Body.String())
	}
	if got, _ := os.ReadFile(path); string(got) != "after" {
		t.Fatalf("saved %q", got)
	}
	if replay := request("PUT", fileURL, update, "once", s.local); replay.Code != 200 {
		t.Fatalf("replay: %d %s", replay.Code, replay.Body.String())
	}
	changedBody := request("PUT", fileURL, `{"expected_version":"`+before.Version+`","content":"other"}`, "once", s.local)
	if changedBody.Code != 409 {
		t.Fatalf("same key different body: %d %s", changedBody.Code, changedBody.Body.String())
	}
	stale := request("PUT", fileURL, update, "twice", s.local)
	if stale.Code != 409 {
		t.Fatalf("stale: %d %s", stale.Code, stale.Body.String())
	}
	unknown := request("GET", base+"/unknown", "", "", s.local)
	if unknown.Code != 404 {
		t.Fatalf("unknown id: %d", unknown.Code)
	}
	otherPlace := request("GET", "/v1/projects/not-a-place/files", "", "", s.local)
	if otherPlace.Code != 404 {
		t.Fatalf("unknown project: %d", otherPlace.Code)
	}
}
