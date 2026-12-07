package http

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	adapterpush "github.com/sainteye/clawdline/internal/adapters/push"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
)

type botBrowserDecoderRouter struct{ calls int }

func (r *botBrowserDecoderRouter) Do(_ context.Context, request cloudops.LocalRequest) (cloudops.LocalResponse, error) {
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
	root, err := filepath.Abs("../../..")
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
	router := &botBrowserDecoderRouter{}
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

func TestBotPushKeepsTheAgentSwitchAndLedger(t *testing.T) {
	f := newBotCoreFixture(t)
	f.s.executionMachineID = f.key.MachineID
	var destination string
	notifyEnabled := true
	f.s.broker.Notifications = orchestrator.NotificationPortFuncs{
		OnSend: func(ctx context.Context, _, _, session, _ string, dest orchestrator.PushDestination) (int, int, error) {
			destination = f.s.pushDestinationURL(applyPushDestination(ctx, dest), session)
			return 1, 0, nil
		},
		OnNotifyEnabled: func() bool { return notifyEnabled },
	}
	if _, err := f.s.broker.MachineNotifyBot(t.Context(), "Bot notice", "Synthetic site", f.key.BotID, "current"); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(destination)
	q, _ := url.ParseQuery(u.EscapedFragment())
	if q.Get("bot") != f.key.BotID || q.Get("conversation") != "current" || q.Get("machine") != f.s.executionMachine() || q.Has("session") {
		t.Fatalf("destination = %q", destination)
	}
	_, hour, err := f.s.broker.Store.NotificationCounts(t.Context(), "")
	if err != nil || hour != 1 {
		t.Fatalf("ledger = %d %v", hour, err)
	}
	notifyEnabled = false
	if _, err := f.s.broker.MachineNotifyBot(t.Context(), "Bot notice", "Synthetic site", f.key.BotID, "current"); err == nil || !strings.Contains(err.Error(), "turned off") {
		t.Fatalf("disabled = %v", err)
	}
}

func TestBotPushDestinationUsesBotSourceIdentity(t *testing.T) {
	f := newBotCoreFixture(t)
	localID := "bot-local-0123456789abcdef0123456789abcdef"
	fixtureBots(f.s).identity = adaptercloud.Identity{MachineID: localID}

	// Simulate a machine that enabled local Bots first and later linked a Cloud line.
	f.s.executionMachineID = ""
	cloudLines.Store(f.s.cfg.Dir, stubCloudLine{machineID: "cloud-machine-other"})
	t.Cleanup(func() { cloudLines.Delete(f.s.cfg.Dir) })

	ctx := adapterpush.WithBotMessage(adapterpush.WithBotDestination(t.Context(), "bot-one", "conv-one"), "msg-one")
	got := f.s.pushDestinationURL(ctx, "")
	u, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	q, err := url.ParseQuery(u.EscapedFragment())
	if err != nil {
		t.Fatal(err)
	}
	if q.Get("machine") != localID || q.Get("bot") != "bot-one" || q.Get("conversation") != "conv-one" || q.Get("message") != "msg-one" {
		t.Fatalf("pushDestinationURL = %q, want machine=%q", got, localID)
	}
}

type stubCloudLine struct{ machineID string }

func (l stubCloudLine) Status() cloudtransport.Status {
	return cloudtransport.Status{MachineID: l.machineID}
}
