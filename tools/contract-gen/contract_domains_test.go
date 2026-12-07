package main

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/cloudvocab"
)

func TestContractDomainsKeepGoAndTypeScriptTogether(t *testing.T) {
	prior := defs
	t.Cleanup(func() { defs = prior })
	defs = map[string]*def{
		"Result":                   {name: "Result", origin: "common.schema.json", s: &schema{Enum: []string{"ready"}}},
		"CloudMachine":             {name: "CloudMachine", origin: "cloud.schema.json", s: &schema{Type: "object"}},
		"AuthToken":                {name: "AuthToken", origin: "auth.schema.json", s: &schema{Type: "object"}},
		"ProjectAssistantBot":      {name: "ProjectAssistantBot", origin: "project-assistants.schema.json", s: &schema{Type: "object"}},
		"ProjectAssistantReadMode": {name: "ProjectAssistantReadMode", origin: "project-assistants.schema.json", s: &schema{Enum: []string{"full"}}},
		"ProjectAssistantReadView": {
			name:   "ProjectAssistantReadView",
			origin: "project-assistants.schema.json",
			s: &schema{Type: "object", Properties: map[string]*schema{
				"machine": {Ref: "cloud.schema.json#/$defs/CloudMachine"},
				"bot":     {Ref: "#/$defs/ProjectAssistantBot"},
				"mode":    {Ref: "#/$defs/ProjectAssistantReadMode"},
				"result":  {Ref: "common.schema.json#/$defs/Result"},
				"results": {Type: "array", Items: &schema{Type: "array", Items: &schema{Ref: "common.schema.json#/$defs/Result"}}},
			}},
		},
	}

	root := t.TempDir()
	outputs := renderContractFiles(root)
	wantDomains := []string{"auth_cloud", "common", "project_assistants_activity", "project_assistants_core"}
	if len(outputs) != 2*len(wantDomains)+1 {
		t.Fatalf("outputs = %v", sortedKeys(outputs))
	}
	barrel := string(outputs[filepath.Join(root, contractBarrel)])
	for _, domain := range wantDomains {
		goBody := string(outputs[filepath.Join(root, contractGoDir, "zz_generated_"+domain+".go")])
		tsBody := string(outputs[filepath.Join(root, contractTSDir, domain+".ts")])
		if !strings.Contains(goBody, "package contract\n") || !strings.Contains(tsBody, "export ") {
			t.Errorf("%s is missing its Go package or TypeScript exports", domain)
		}
		if got := strings.Contains(goBody, "// Package contract "); got != (domain == "common") {
			t.Errorf("%s package documentation present = %v", domain, got)
		}
		if !strings.Contains(barrel, `export * from "./generated/`+domain+`.ts"`) {
			t.Errorf("barrel does not export %s", domain)
		}
	}
	auth := string(outputs[filepath.Join(root, contractTSDir, "auth_cloud.ts")])
	if strings.Contains(auth, "import ") || !strings.Contains(auth, "export interface AuthToken") || !strings.Contains(auth, "export interface CloudMachine") {
		t.Fatalf("auth and cloud declarations should share a module with no imports:\n%s", auth)
	}
	activity := string(outputs[filepath.Join(root, contractTSDir, "project_assistants_activity.ts")])
	var imports []string
	for _, line := range strings.Split(activity, "\n") {
		if strings.HasPrefix(line, "import ") {
			imports = append(imports, line)
		}
	}
	wantImports := []string{
		`import type { CloudMachine } from "./auth_cloud.ts"`,
		`import type { Result } from "./common.ts"`,
		`import type { ProjectAssistantBot } from "./project_assistants_core.ts"`,
	}
	if !reflect.DeepEqual(imports, wantImports) {
		t.Errorf("activity imports = %q, want %q", imports, wantImports)
	}
	if !strings.Contains(activity, "results?: Result[][]") || !strings.Contains(activity, "mode?: ProjectAssistantReadMode") {
		t.Errorf("activity lost its nested or same-domain reference:\n%s", activity)
	}
}

func TestCloudDecoderFilesKeepTheIndexAndDomains(t *testing.T) {
	ops, err := cloudvocab.Operations()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	files, err := renderCloudDecoders(root, ops)
	if err != nil {
		t.Fatal(err)
	}
	for domain, expected := range map[string][]string{
		"index":                       {"var generatedDecoders", "var generatedUnrouted", "var handDecoded", `"project-assistants.send":`, `"sessions.snapshot":`, `"dispatch":`},
		"sessions":                    {"func genDecodeAgent(", "func genDecodeSessionsSnapshot("},
		"project_assistants_activity": {"func genDecodeProjectAssistantsSend("},
		"project_assistants_core":     {"func genDecodeProjectAssistantsGet("},
		"project_assistant_charters":  {"func genDecodeProjectAssistantsCharter("},
		"project_assistant_groups":    {"func genDecodeProjectAssistantsGroups("},
		"project_assistant_routines":  {"func genDecodeProjectAssistantsRoutines("},
	} {
		body := string(files[filepath.Join(root, cloudDecoderDir, "zz_decode_"+domain+"_generated.go")])
		for _, part := range expected {
			if !strings.Contains(body, part) {
				t.Errorf("%s file is missing %q", domain, part)
			}
		}
		if domain == "index" && strings.Contains(body, "\nfunc ") {
			t.Error("decoder index includes a decoder function")
		}
	}
}
