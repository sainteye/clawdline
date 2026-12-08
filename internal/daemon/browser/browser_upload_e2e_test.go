package browser

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func registerUploadFixture(pages *http.ServeMux) {
	const receive = `async files => (await Promise.all(Array.from(files, async file => {
		const digest = await crypto.subtle.digest("SHA-256", await file.arrayBuffer())
		return file.name + " " + file.size + " " + Array.from(new Uint8Array(digest), b => b.toString(16).padStart(2, "0")).join("")
	}))).join(" | ")`
	pages.HandleFunc("/upload", func(w http.ResponseWriter, r *http.Request) {
		_, port, _ := net.SplitHostPort(r.Host)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><title>Upload fixture</title>
<label for="document">Supporting PDF</label><input hidden id="document" type="file">
<button id="button" type="button">Choose two files</button><input hidden id="chooser" type="file" multiple>
<div id="zone" style="padding: 25px; border: 1px solid"><span>Drop documents</span></div>
<iframe title="Same-site attachment" src="/upload-frame?label=Same-site+attachment"></iframe>
<iframe title="Cross-site attachment" src="http://localhost:%s/upload-frame?label=Cross-site+attachment"></iframe>
<form id="guard"><button>Unexpected submit</button><button type="reset">Unexpected reset</button></form>
<button type="button" id="action">Unrelated action</button>
<section aria-label="Requested section">
  <button type="button" disabled aria-controls="chooser">Disabled alias</button>
  <button type="button" aria-controls="chooser">Outside alias</button>
  <button type="button" aria-controls="linked">Linked alias</button>
  <input id="linked" hidden type="file">
</section>
<section aria-label="Repeated section"><input type="file" aria-label="Repeated scope file"></section>
<section aria-label="Repeated section"><p>Another section</p></section>
<p id="effects">Unrelated actions 0</p>
<p role="status" id="status"></p>
<script>
const report = %s
const status = document.getElementById("status")
document.getElementById("document").addEventListener("change", async e => { status.textContent = "hidden " + await report(e.target.files) })
const chooser = document.getElementById("chooser")
document.getElementById("button").onclick = () => chooser.click()
chooser.addEventListener("change", async e => { status.textContent = "picker " + await report(e.target.files) })
document.getElementById("linked").addEventListener("change", async e => { status.textContent = "linked " + await report(e.target.files) })
let actions = 0
const unexpected = () => { document.getElementById("effects").textContent = "Unrelated actions " + ++actions }
document.getElementById("guard").onsubmit = e => { e.preventDefault(); unexpected() }
document.getElementById("guard").onreset = unexpected
document.getElementById("action").onclick = unexpected
const zone = document.getElementById("zone")
zone.ondragover = e => e.preventDefault()
zone.ondrop = async e => { e.preventDefault(); status.textContent = "drop " + await report(e.dataTransfer.files) }
window.onmessage = e => { status.textContent = e.data }
</script>`, port, receive)
	})
	pages.HandleFunc("/upload-frame", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// The only accepted labels are test fixture constants above.
		label := "Same-site attachment"
		if r.URL.Query().Get("label") == "Cross-site attachment" {
			label = "Cross-site attachment"
		}
		fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><label>%s <input multiple type="file"></label>
<script>const report = %s; document.querySelector("input").onchange = async e => parent.postMessage(%q + " " + await report(e.target.files), "*")</script>`, label, receive, label)
	})
}

func testBrowserFileUpload(t *testing.T, svc *Service, run func(...string) (string, string, int), mode, url string) {
	t.Helper()
	dir := t.TempDir()
	large := bytes.Repeat([]byte("synthetic bytes"), 1+(20<<20)/len("synthetic bytes"))[:20<<20]
	copy(large, "%PDF-1.4\n")
	small := []byte("second attachment")
	pdf, txt := filepath.Join(dir, "document.pdf"), filepath.Join(dir, "second.txt")
	if err := os.WriteFile(pdf, large, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(txt, small, 0600); err != nil {
		t.Fatal(err)
	}
	description := func(path string, data []byte) string {
		return fmt.Sprintf("%s %d %x", filepath.Base(path), len(data), sha256.Sum256(data))
	}
	wantPDF, wantBoth := description(pdf, large), description(pdf, large)+" | "+description(txt, small)
	shell := func(op string, args ...string) json.RawMessage {
		t.Helper()
		out, errOut, code := run(append([]string{"browser", op}, args...)...)
		var result struct {
			Value json.RawMessage `json:"value"`
		}
		if code != 0 || json.Unmarshal([]byte(out), &result) != nil {
			t.Fatalf("Session %s on %s: %d %s %s", op, mode, code, out, errOut)
		}
		return result.Value
	}
	scratchParent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(scratchParent, "bot-scratch", "fixture")
	if err := os.MkdirAll(scratch, 0700); err != nil {
		t.Fatal(err)
	}
	scratchText := filepath.Join(scratch, filepath.Base(txt))
	if err := os.WriteFile(scratchText, small, 0600); err != nil {
		t.Fatal(err)
	}
	policy, err := svc.Policy()
	if err != nil {
		t.Fatal(err)
	}
	bot := func(op string, args map[string]any) json.RawMessage {
		t.Helper()
		raw, _ := json.Marshal(args)
		result, err := svc.Profiles().DoBot(t.Context(), nil, "bot-upload-fixture", op, raw, policy, mode, pa.BotFileScope{Workspace: dir, Scratch: scratch})
		if err != nil {
			t.Fatalf("Bot %s on %s: %v", op, mode, err)
		}
		return result
	}
	checkAttachment := func(raw json.RawMessage, paths []string) {
		t.Helper()
		var receipt struct {
			Attached bool `json:"attached"`
			Files    []struct {
				Name  string `json:"name"`
				Bytes int    `json:"bytes"`
			} `json:"files"`
		}
		if err := json.Unmarshal(raw, &receipt); err != nil || !receipt.Attached || len(receipt.Files) != len(paths) {
			t.Fatalf("unexpected attachment receipt %s", raw)
		}
		for i, file := range receipt.Files {
			info, err := os.Stat(paths[i])
			if err != nil || file.Name != info.Name() || int64(file.Bytes) != info.Size() {
				t.Fatalf("unexpected file metadata at %d: %+v (%v)", i, file, err)
			}
		}
	}
	wait := func(raw json.RawMessage) {
		t.Helper()
		var result struct {
			Matched bool `json:"matched"`
		}
		if err := json.Unmarshal(raw, &result); err != nil || !result.Matched {
			t.Fatalf("the page did not receive the expected bytes: %s", raw)
		}
	}

	shell("open", url)
	checkAttachment(shell("upload", "--label", "Supporting PDF", pdf), []string{pdf})
	wait(shell("wait", "hidden "+wantPDF))
	checkAttachment(shell("upload", "--picker", "--label", "Choose two files", pdf, txt), []string{pdf, txt})
	wait(shell("wait", "picker "+wantBoth))
	checkAttachment(shell("upload", "--drop", "--label", "Drop documents", pdf, txt), []string{pdf, txt})
	wait(shell("wait", "drop "+wantBoth))
	for _, label := range []string{"Same-site attachment", "Cross-site attachment"} {
		checkAttachment(shell("upload", "--label", label, pdf, txt), []string{pdf, txt})
		wait(shell("wait", label+" "+wantBoth))
	}
	if _, stderr, code := run("browser", "upload", "--label", "Supporting PDF", pdf, txt); code == 0 || !strings.Contains(stderr, "browser_upload_multiple") {
		t.Fatalf("single file field must refuse before attachment: %d, %s", code, stderr)
	}
	reject := func(expected string, args ...string) {
		t.Helper()
		if _, stderr, code := run(append([]string{"browser", "upload"}, args...)...); code == 0 || !strings.Contains(stderr, expected) {
			t.Fatalf("upload should refuse %s: %d, %s", expected, code, stderr)
		}
	}
	reject("browser_field_unavailable", "--picker", "--label", "Unexpected submit", pdf)
	reject("browser_field_unavailable", "--picker", "--label", "Unexpected reset", pdf)
	reject("browser_field_unavailable", "--label", "Unrelated action", pdf)
	reject("browser_field_unavailable", "--within", "Requested section", "--label", "Disabled alias", pdf)
	reject("browser_field_unavailable", "--within", "Requested section", "--label", "Outside alias", pdf)
	reject("browser_element_ambiguous", "--within", "Repeated section", "--label", "Repeated scope file", pdf)
	checkAttachment(shell("upload", "--within", "Requested section", "--label", "Linked alias", pdf), []string{pdf})
	wait(shell("wait", "linked "+wantPDF))
	wait(shell("wait", "Unrelated actions 0"))
	shell("close")

	bot("open", map[string]any{"url": url})
	checkAttachment(bot("upload", map[string]any{"label": "Supporting PDF", "paths": []string{filepath.Base(pdf)}}), []string{pdf})
	wait(bot("wait", map[string]any{"text": "hidden " + wantPDF}))
	checkAttachment(bot("upload", map[string]any{"label": "Drop documents", "drop": true, "paths": []string{pdf, scratchText}}), []string{pdf, scratchText})
	wait(bot("wait", map[string]any{"text": "drop " + wantBoth}))
	bot("close", nil)
	t.Logf("%s delivered the 20 MiB fixture and both files with matching SHA-256 via Session and Bot bridge entry points", mode)
}
