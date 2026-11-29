package http

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/memory"
	"github.com/sainteye/clawdline/internal/contract"
)

// A session's orchestrator credential adds, lists, shows, updates and
// forgets; each refusal has its own code; a retry of the same add is
// `unchanged`; nothing reaches the store without a credential.
func TestProjectMemoryRoutesKeepOneStorePerProject(t *testing.T) {
	s := projectCloudStandIn(t)
	request := func(method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		out := httptest.NewRecorder()
		s.handler.ServeHTTP(out, req)
		return out
	}
	session := map[string]string{"X-Clawdline-Orchestrator": s.machine}
	base := "/v1/projects/" + s.place + "/memory"
	entry := `{"name":"build-through-heavy","description":"compiles go through tools/heavy.sh","type":"feedback","body":"Invented body.\n"}`

	if out := request("GET", base, "", nil); out.Code == 200 {
		t.Fatal("a read without a credential was answered")
	}
	if out := request("POST", base, entry, nil); out.Code < 400 {
		t.Fatalf("a write without a credential was answered %d", out.Code)
	}
	empty := request("GET", base, "", session)
	var list contract.ProjectMemoryList
	if empty.Code != 200 || json.Unmarshal(empty.Body.Bytes(), &list) != nil || len(list.Entries) != 0 || list.Index != "" {
		t.Fatalf("empty list: %d %s", empty.Code, empty.Body.String())
	}
	if out := request("POST", base, entry, session); out.Code != 201 || !strings.Contains(out.Body.String(), `"created"`) {
		t.Fatalf("add: %d %s", out.Code, out.Body.String())
	}
	if out := request("POST", base, entry, session); out.Code != 200 || !strings.Contains(out.Body.String(), `"unchanged"`) {
		t.Fatalf("the same add again: %d %s", out.Code, out.Body.String())
	}
	changed := strings.Replace(entry, "Invented body.", "Another body.", 1)
	if out := request("POST", base, changed, session); out.Code != 409 || !strings.Contains(out.Body.String(), "memory_entry_exists") {
		t.Fatalf("a different add under the same name: %d %s", out.Code, out.Body.String())
	}
	if out := request("POST", base, strings.Replace(entry, "build-through-heavy", "Bad Name", 1), session); out.Code != 400 ||
		!strings.Contains(out.Body.String(), "memory_entry_invalid") {
		t.Fatalf("a bad name: %d %s", out.Code, out.Body.String())
	}
	if out := request("POST", base, `{"name":"x","extra":1}`, session); out.Code != 400 {
		t.Fatalf("an unknown field: %d", out.Code)
	}
	if out := request("POST", base, strings.Repeat("x", memoryRequestBodyLimit+1), session); out.Code != 413 {
		t.Fatalf("an oversize body: %d", out.Code)
	}
	listed := request("GET", base, "", session)
	if json.Unmarshal(listed.Body.Bytes(), &list) != nil || len(list.Entries) != 1 ||
		!strings.Contains(list.Index, "- build-through-heavy — compiles go through tools/heavy.sh") || list.IndexCut {
		t.Fatalf("list: %s", listed.Body.String())
	}
	project, _ := s.server.workV2Project(t.Context(), s.place)
	if key, _ := memory.KeyFor(project.Path); list.ProjectKey != key {
		t.Fatalf("project key %q, want %q", list.ProjectKey, key)
	}
	one := base + "/build-through-heavy"
	var shown contract.ProjectMemoryEntry
	if out := request("GET", one, "", session); out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &shown) != nil ||
		shown.Body != "Invented body.\n" {
		t.Fatalf("show: %d %s", out.Code, out.Body.String())
	}
	if out := request("PUT", one, changed, session); out.Code != 200 || !strings.Contains(out.Body.String(), `"updated"`) {
		t.Fatalf("update: %d %s", out.Code, out.Body.String())
	}
	if out := request("PUT", base+"/another-name", changed, session); out.Code != 400 {
		t.Fatalf("a path and body that disagree: %d", out.Code)
	}
	if out := request("GET", base+"/never-written", "", session); out.Code != 404 ||
		!strings.Contains(out.Body.String(), "memory_entry_not_found") {
		t.Fatalf("show unknown: %d %s", out.Code, out.Body.String())
	}
	if out := request("DELETE", one, "", session); out.Code != 200 || !strings.Contains(out.Body.String(), `"forgotten"`) {
		t.Fatalf("forget: %d %s", out.Code, out.Body.String())
	}
	if out := request("DELETE", one, "", session); out.Code != 404 {
		t.Fatalf("forget twice: %d", out.Code)
	}
	if out := request("GET", "/v1/projects/no-such-place/memory", "", session); out.Code != 404 ||
		!strings.Contains(out.Body.String(), "project_not_found") {
		t.Fatalf("unknown place: %d %s", out.Code, out.Body.String())
	}
}

// A store that cannot be read is 500 memory_unreadable, never an empty list:
// unknown is not zero.
func TestProjectMemoryThatCannotBeReadIsNotAnEmptyList(t *testing.T) {
	s := projectCloudStandIn(t)
	project, _ := s.server.workV2Project(t.Context(), s.place)
	key, _ := memory.KeyFor(project.Path)
	dir := filepath.Join(s.server.cfg.Dir, "memory", key)
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	// A file where the directory should be: reading it fails, as a directory
	// this daemon may not open does.
	if err := os.WriteFile(dir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "http://127.0.0.1:7757/v1/projects/"+s.place+"/memory", nil)
	req.Header.Set("X-Clawdline-Orchestrator", s.machine)
	out := httptest.NewRecorder()
	s.handler.ServeHTTP(out, req)
	if out.Code != 500 || !strings.Contains(out.Body.String(), "memory_unreadable") {
		t.Fatalf("unreadable store: %d %s", out.Code, out.Body.String())
	}
	if got := s.server.memoryLaunchText(project.Path); got != "" {
		t.Fatalf("a launch was handed %q from a store that could not be read", got)
	}
}

// A group is set with PUT …/memory-groups/<slug>; an entry naming a group
// nobody set is refused with its own code; the list carries every group with
// its count and an index line for it.
func TestProjectMemoryGroupsAreSetThenNamedByEntries(t *testing.T) {
	s := projectCloudStandIn(t)
	request := func(method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		out := httptest.NewRecorder()
		s.handler.ServeHTTP(out, req)
		return out
	}
	session := map[string]string{"X-Clawdline-Orchestrator": s.machine}
	base := "/v1/projects/" + s.place + "/memory"
	group := "/v1/projects/" + s.place + "/memory-groups/release-steps"
	entry := `{"name":"tag-first","description":"invented","type":"project","group":"release-steps","body":"Invented.\n"}`

	if out := request("PUT", group, `{"description":"before cutting a release"}`, nil); out.Code < 400 {
		t.Fatalf("a group set without a credential was answered %d", out.Code)
	}
	if out := request("POST", base, entry, session); out.Code != 400 || !strings.Contains(out.Body.String(), "memory_group_not_found") {
		t.Fatalf("an entry naming an unset group: %d %s", out.Code, out.Body.String())
	}
	if out := request("PUT", group, `{"description":"before cutting a release"}`, session); out.Code != 201 {
		t.Fatalf("group set: %d %s", out.Code, out.Body.String())
	}
	if out := request("PUT", group, `{"description":"before cutting a release"}`, session); out.Code != 200 || !strings.Contains(out.Body.String(), `"unchanged"`) {
		t.Fatalf("the same group again: %d %s", out.Code, out.Body.String())
	}
	if out := request("PUT", group, `{"description":""}`, session); out.Code != 400 || !strings.Contains(out.Body.String(), "memory_entry_invalid") {
		t.Fatalf("an empty description: %d %s", out.Code, out.Body.String())
	}
	if out := request("GET", group, "", session); out.Code != 405 {
		t.Fatalf("GET on a group: %d", out.Code)
	}
	if out := request("POST", base, entry, session); out.Code != 201 {
		t.Fatalf("a grouped add: %d %s", out.Code, out.Body.String())
	}
	var list contract.ProjectMemoryList
	listed := request("GET", base, "", session)
	if json.Unmarshal(listed.Body.Bytes(), &list) != nil || len(list.Groups) != 1 || list.Groups[0].Entries != 1 ||
		list.Entries[0].Group != "release-steps" ||
		!strings.Contains(list.Index, "- release-steps — before cutting a release — 1 entries: `clawdline memory list --group release-steps`") {
		t.Fatalf("list: %s", listed.Body.String())
	}
	var shown contract.ProjectMemoryEntry
	if out := request("GET", base+"/tag-first", "", session); json.Unmarshal(out.Body.Bytes(), &shown) != nil || shown.Group != "release-steps" {
		t.Fatalf("show: %s", out.Body.String())
	}
}

func TestProjectMemoryDreamThroughDaemonRoutes(t *testing.T) {
	f := projectCloudStandIn(t)
	project, ok := f.server.workV2Project(t.Context(), f.place)
	if !ok {
		t.Fatal("fixture Project is missing")
	}
	key, ok := memory.KeyFor(project.Path)
	if !ok {
		t.Fatal("fixture Project key is missing")
	}
	store := f.server.memoryStore()
	dir, err := store.Dir(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range memory.EntryCountLimit {
		name := fmt.Sprintf("fixture-%04d", i)
		description, body := name, "Memory "+name+"."
		if i < 2 {
			description, body = "Duplicate fixture", "The same content."
		}
		entry := memory.Entry{Name: name, Description: description, Type: memory.TypeProject, Body: body}
		if err := os.WriteFile(filepath.Join(dir, name+".md"), []byte(memory.Format(entry)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	base := "/v1/projects/" + f.place + "/memory"
	request := func(method, path, body string, authenticated bool, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
		if authenticated {
			r.Header.Set("X-Clawdline-Orchestrator", f.machine)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		out := httptest.NewRecorder()
		f.handler.ServeHTTP(out, r)
		if status == 0 && out.Code < 400 || status != 0 && out.Code != status {
			t.Fatalf("%s %s: got %d, expected %d: %s", method, path, out.Code, status, out.Body.String())
		}
		return out
	}
	payload := `{"name":"new-memory","description":"new at capacity","type":"user","body":"New durable content."}`
	request("POST", base, payload, true, 201)
	request("POST", base, payload, true, 200)
	out := request("GET", base+"/new-memory", "", true, 200)
	if !strings.Contains(out.Body.String(), "New durable content.") {
		t.Fatalf("the pending entry is not readable: %s", out.Body.String())
	}
	out = request("GET", base, "", true, 200)
	var listing contract.ProjectMemoryList
	if err := json.Unmarshal(out.Body.Bytes(), &listing); err != nil || len(listing.Entries) != memory.EntryCountLimit+1 ||
		!listing.Entries[0].Pending || listing.Entries[0].Name != "new-memory" {
		t.Fatalf("live listing: %d entries, %v", len(listing.Entries), err)
	}
	request("GET", base+"-dream", "", false, 0)
	out = request("GET", base+"-dream", "", true, 200)
	var dream contract.ProjectMemoryDream
	if err := json.Unmarshal(out.Body.Bytes(), &dream); err != nil || dream.Counts.Pending != 1 || len(dream.Archive) != 1 {
		t.Fatalf("preview: %+v %v", dream, err)
	}
	if err := store.MaintainDreams(t.Context(), time.Now().Add(2*memory.DreamQuietTime), func(string) bool { return false }); err != nil {
		t.Fatal(err)
	}
	original := base + "/fixture-0001"
	out = request("GET", original, "", true, 200)
	if !strings.Contains(out.Body.String(), "The same content.") {
		t.Fatalf("archived content did not survive: %s", out.Body.String())
	}
	request("POST", original+"/restore", "", false, 0)
	request("POST", original+"/restore", "", true, 200)
	out = request("GET", base+"-dream", "", true, 200)
	if err := json.Unmarshal(out.Body.Bytes(), &dream); err != nil || dream.Counts.Pending != 1 || len(dream.Archived) != 0 || len(dream.Archive) != 0 {
		t.Fatalf("restored original should wait for an active slot and stay out of the next archive: %+v %v", dream, err)
	}
}

func TestProjectMemoryManagementSearchesAndReviewsTheSelectedProject(t *testing.T) {
	f := projectCloudStandIn(t)
	base := "/v1/projects/" + f.place + "/memory"
	request := func(method, path, body string, token bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
		if token {
			req.Header.Set("X-Clawdline-Orchestrator", f.machine)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		out := httptest.NewRecorder()
		f.handler.ServeHTTP(out, req)
		return out
	}
	for name, body := range map[string]string{"release-local": "Original validation evidence", "release-shipped": "Published result"} {
		payload, _ := json.Marshal(contract.ProjectMemoryEntry{Name: name, Description: name, Type: "project", Body: body})
		if got := request("POST", base, string(payload), true); got.Code != 201 {
			t.Fatalf("add: %d %s", got.Code, got.Body.String())
		}
	}
	source, target := base+"/release-local", base+"/release-shipped"
	getRevision := func(path string) string {
		t.Helper()
		var value struct{ Revision string }
		got := request("GET", path, "", true)
		if err := json.Unmarshal(got.Body.Bytes(), &value); err != nil || got.Code != 200 || value.Revision == "" {
			t.Fatalf("revision: %d %s %v", got.Code, got.Body.String(), err)
		}
		return value.Revision
	}
	if got := request("GET", base+"-search?query=validation", "", false); got.Code < 400 {
		t.Fatal("search leaked memory without a credential")
	}
	proposal := memory.ReviewRequest{Action: "merge", Expected: getRevision(source), Replacement: "release-shipped",
		ExpectedReplacement: getRevision(target), Body: "Combined release and validation evidence"}
	data, _ := json.Marshal(proposal)
	if got := request("POST", source+"/review", string(data), false); got.Code < 400 {
		t.Fatal("review wrote without a credential")
	}
	if got := request("POST", source+"/review", string(data), true); got.Code != 200 {
		t.Fatalf("review: %d %s", got.Code, got.Body.String())
	}
	got := request("GET", base+"-search?query=original%20validation", "", true)
	if got.Code != 200 || !strings.Contains(got.Body.String(), "release-local") {
		t.Fatalf("search archived text: %d %s", got.Code, got.Body.String())
	}
	got = request("GET", target, "", true)
	if got.Code != 200 || !strings.Contains(got.Body.String(), "Combined release and validation evidence") {
		t.Fatalf("merged replacement: %d %s", got.Code, got.Body.String())
	}
}

// The optional classification travels over the wire both ways, PUT replaces
// it, and the two forms together are refused with memory_entry_invalid.
func TestProjectMemoryEntryCarriesTheCheckThatEnforcesIt(t *testing.T) {
	s := projectCloudStandIn(t)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
		req.Header.Set("X-Clawdline-Orchestrator", s.machine)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		out := httptest.NewRecorder()
		s.handler.ServeHTTP(out, req)
		return out
	}
	base := "/v1/projects/" + s.place + "/memory"
	both := `{"name":"both-forms","description":"invented","type":"feedback","body":"Invented.\n","enforced_by":"TestX","needs_judgment":"why"}`
	if out := request("POST", base, both); out.Code != 400 || !strings.Contains(out.Body.String(), "memory_entry_invalid") {
		t.Fatalf("both forms: %d %s", out.Code, out.Body.String())
	}
	entry := `{"name":"bounds-registered","description":"invented","type":"feedback","body":"Invented.\n","enforced_by":"TestEveryBoundIsRegistered"}`
	if out := request("POST", base, entry); out.Code != 201 {
		t.Fatalf("add: %d %s", out.Code, out.Body.String())
	}
	show := func() contract.ProjectMemoryEntry {
		t.Helper()
		var e contract.ProjectMemoryEntry
		if out := request("GET", base+"/bounds-registered", ""); out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &e) != nil {
			t.Fatalf("show: %d %s", out.Code, out.Body.String())
		}
		return e
	}
	if e := show(); e.EnforcedBy != "TestEveryBoundIsRegistered" || e.NeedsJudgment != "" {
		t.Fatalf("shown: %+v", e)
	}
	judged := `{"name":"bounds-registered","description":"invented","type":"feedback","body":"Invented.\n","needs_judgment":"a person decides"}`
	if out := request("PUT", base+"/bounds-registered", judged); out.Code != 200 {
		t.Fatalf("update: %d %s", out.Code, out.Body.String())
	}
	if e := show(); e.EnforcedBy != "" || e.NeedsJudgment != "a person decides" {
		t.Fatalf("after update: %+v", e)
	}
	plain := `{"name":"bounds-registered","description":"invented","type":"feedback","body":"Invented.\n"}`
	if out := request("PUT", base+"/bounds-registered", plain); out.Code != 200 {
		t.Fatalf("clear: %d %s", out.Code, out.Body.String())
	}
	if out := request("GET", base+"/bounds-registered", ""); strings.Contains(out.Body.String(), "needs_judgment") || strings.Contains(out.Body.String(), "enforced_by") {
		t.Fatalf("an unclassified entry still answers a classification: %s", out.Body.String())
	}
}
func TestProjectMemoryArchivesAnOriginalAloneAndRestoresIt(t *testing.T) {
	f := projectCloudStandIn(t)
	base := "/v1/projects/" + f.place + "/memory"
	request := func(method, path, body string, token bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
		if token {
			req.Header.Set("X-Clawdline-Orchestrator", f.machine)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		out := httptest.NewRecorder()
		f.handler.ServeHTTP(out, req)
		return out
	}
	payload, _ := json.Marshal(contract.ProjectMemoryEntry{Name: "lone-original", Description: "an invented lesson", Type: "project", Body: "Invented evidence"})
	if got := request("POST", base, string(payload), true); got.Code != 201 {
		t.Fatalf("add: %d %s", got.Code, got.Body.String())
	}
	source := base + "/lone-original"
	var read struct{ Revision, Body string }
	got := request("GET", source, "", true)
	if err := json.Unmarshal(got.Body.Bytes(), &read); err != nil || got.Code != 200 || read.Revision == "" {
		t.Fatalf("read: %d %s %v", got.Code, got.Body.String(), err)
	}
	archive := func(review contract.ProjectMemoryReview, token bool) *httptest.ResponseRecorder {
		data, _ := json.Marshal(review)
		return request("POST", source+"/review", string(data), token)
	}
	if got := archive(contract.ProjectMemoryReview{Action: "archive_original", Expected: read.Revision}, false); got.Code < 400 {
		t.Fatal("archived without a credential")
	}
	for _, bad := range []contract.ProjectMemoryReview{
		{Action: "archive_original", Expected: read.Revision, Replacement: "lone-original"},
		{Action: "archive_original", Expected: read.Revision, Body: "replacement text"},
	} {
		if got := archive(bad, true); got.Code != 400 || !strings.Contains(got.Body.String(), "memory_entry_invalid") {
			t.Fatalf("%+v: %d %s", bad, got.Code, got.Body.String())
		}
	}
	for _, want := range []string{"updated", "unchanged"} {
		got := archive(contract.ProjectMemoryReview{Action: "archive_original", Expected: read.Revision}, true)
		var answer contract.ProjectMemoryWriteAnswer
		if err := json.Unmarshal(got.Body.Bytes(), &answer); err != nil || got.Code != 200 || string(answer.Outcome) != want {
			t.Fatalf("archive, want %s: %d %s", want, got.Code, got.Body.String())
		}
	}
	if got := archive(contract.ProjectMemoryReview{Action: "archive_original", Expected: "stale"}, true); got.Code != 409 || !strings.Contains(got.Body.String(), "memory_review_stale") {
		t.Fatalf("stale: %d %s", got.Code, got.Body.String())
	}
	got = request("GET", source, "", true)
	if got.Code != 200 || !strings.Contains(got.Body.String(), "Invented evidence") {
		t.Fatalf("archived original unreadable: %d %s", got.Code, got.Body.String())
	}
	var dream contract.ProjectMemoryDream
	got = request("GET", "/v1/projects/"+f.place+"/memory-dream", "", true)
	if err := json.Unmarshal(got.Body.Bytes(), &dream); err != nil || len(dream.Archived) != 1 ||
		dream.Archived[0].Name != "lone-original" || dream.Archived[0].Reason != "archived_reviewed" || dream.Archived[0].Replacement != "" {
		t.Fatalf("dream: %d %s %v", got.Code, got.Body.String(), err)
	}
	if got := request("POST", source+"/restore", "", true); got.Code != 200 || !strings.Contains(got.Body.String(), "updated") {
		t.Fatalf("restore: %d %s", got.Code, got.Body.String())
	}
	got = request("GET", base, "", true)
	if got.Code != 200 || !strings.Contains(got.Body.String(), "lone-original") {
		t.Fatalf("restored original is not listed: %d %s", got.Code, got.Body.String())
	}
}
