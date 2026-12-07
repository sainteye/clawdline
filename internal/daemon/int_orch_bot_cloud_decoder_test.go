package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/sainteye/clawdline/internal/app/cloudops"
)

type intOrchBotBrowserDecoderRouter struct{ calls int }

func (r *intOrchBotBrowserDecoderRouter) Do(_ context.Context, request cloudops.LocalRequest) (cloudops.LocalResponse, error) {
	fields := map[string]any{}
	if request.Method == "GET" {
		for key, value := range request.Query {
			fields[key] = value
		}
	} else if err := json.Unmarshal(request.Body, &fields); err != nil {
		return cloudops.LocalResponse{}, err
	}
	if fields["bot_id"] != "synthetic-bot" || fields["conversation"] != "current" || fields["owner"] != nil || fields["machine_id"] != nil {
		return cloudops.LocalResponse{}, fmt.Errorf("wrong browser target: %v", fields)
	}
	r.calls++
	return cloudops.LocalResponse{Status: 200, Body: []byte(`{"ok":true}`)}, nil
}

// The real TypeScript SourceClient and real Go Cloud decoder share a request,
// rather than two independently maintained fixtures agreeing with each other.
func TestBotBrowserSourceCallsCrossTheCloudDecoder(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node unavailable")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	module := (&url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(root, "web/console/src/cloud/project-assistants.ts"))}).String()
	script := fmt.Sprintf(`
import {ProjectAssistantSourceClient,assistantRelayRequest} from %q;
const grant={accountKey:"synthetic",readerID:"reader",machineID:"machine",authorizationRevision:"one",apiLevel:74,paired:true,online:true,writable:true};
const calls=[],source=new ProjectAssistantSourceClient(grant,async(path,init)=>{
 if(path==="/v1/project-assistants/status")return Response.json({contract_version:"project-assistants.v1",sources:[{machine_id:"machine",state:"online",access:"interactive",readable:true,writable:true,fresh:true}]});
 calls.push(assistantRelayRequest(path,init));return Response.json({ok:true});
},()=>grant),key={machine_id:"machine",bot_id:"synthetic-bot"},signal=new AbortController().signal;
await source.status(signal);
for(const path of ["status","activity","audit?limit=200","screenshot?tab=9&quality=45&browser_mode=isolated"])await source.browser(key,"current","GET","/v1/browser/"+path,undefined,signal);
for(const [path,body] of [["control",{tab:9,person:true,browser_mode:"isolated"}],["person",{tab:9,op:"key",args:{key:"Tab"},browser_mode:"isolated"}],["open",{url:"https://synthetic.example",layout:"mobile"}],["mute",{muted:true}]])await source.browser(key,"current","POST","/v1/browser/"+path,body,signal);
console.log(JSON.stringify(calls));`, module)
	command := exec.Command("node", "--experimental-strip-types", "--input-type=module", "-e", script)
	output, err := command.Output()
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok {
			t.Log(string(e.Stderr))
		}
		t.Fatal(err)
	}
	var calls []struct {
		Word   string         `json:"word"`
		ID     string         `json:"id"`
		Fields map[string]any `json:"fields"`
	}
	if err := json.Unmarshal(output, &calls); err != nil {
		t.Fatal(err)
	}
	router := &intOrchBotBrowserDecoderRouter{}
	bridge := cloudops.Bridge{Router: router, AllowCommands: func() bool { return true }}
	for _, call := range calls {
		call.Fields["type"], call.Fields["session"], call.Fields["request"] = call.Word, cloudops.MachineReplySession, call.ID
		if call.ID == "" {
			call.Fields["request"] = "synthetic-read"
		}
		if call.Word == "chrome-audit" {
			limit := call.Fields["limit"]
			delete(call.Fields, "limit")
			bad, _ := json.Marshal(call.Fields)
			before := router.calls
			answer := bridge.Handle(t.Context(), cloudops.Command{Class: cloudops.ClassCtl, Sender: "synthetic-viewer", Plaintext: bad})
			if answer.Status != 400 || router.calls != before {
				t.Fatalf("audit without a limit crossed the decoder: %+v", answer)
			}
			call.Fields["limit"] = limit
		}
		raw, _ := json.Marshal(call.Fields)
		answer := bridge.Handle(t.Context(), cloudops.Command{Class: cloudops.ClassCtl, Sender: "synthetic-viewer", Plaintext: raw})
		if !answer.OK() {
			t.Fatalf("%s rejected the actual source request: status=%d code=%s payload=%s", call.Word, answer.Status, answer.Code, answer.Payload)
		}
	}
	if router.calls != 8 {
		t.Fatalf("decoded %d browser calls", router.calls)
	}
	t.Log("actual TypeScript browser source requests decoded: 8; audit without limit refused before routing; external model calls: 0")
}
