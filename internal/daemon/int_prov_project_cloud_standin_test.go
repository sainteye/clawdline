package daemon

import ()

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/config"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
)

func intProvProjectCloudStandIn(t *testing.T) *intProvStandIn {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	state := filepath.Join(home, "state")
	project := filepath.Join(home, "project")
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	intProvSetFixtureProjectPlaces(t, project)
	server := intProvNew(t, config.Config{Dir: state})
	places := listProjectPlaces(server, nil, 40)
	if len(places) != 1 {
		t.Fatalf("fixture places: %v", places)
	}
	handler := server.Handler()
	local, machine, err := server.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	return &intProvStandIn{server: server, handler: handler, place: places[0].ID, machine: machine,
		bridge: cloudops.Bridge{MachineID: "mac-01", Router: cloudtransport.Router{Handler: handler, Authorize: cloudtransport.LocalAuthorizer(local, machine)}, AllowCommands: func() bool { return true }}}
}
