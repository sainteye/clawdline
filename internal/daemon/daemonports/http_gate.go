package daemonports

import (
	"errors"
	"net/http"

	"github.com/sainteye/clawdline/internal/adapters/devices"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// NewHTTPServer constructs a core with the daemon's gate adapters.
func NewHTTPServer(cfg config.Config, opts ...httptransport.Option) *httptransport.Server {
	defaults := []httptransport.Option{
		httptransport.WithDeviceFilesOpener(openDeviceFiles),
		httptransport.WithTailscaleReader(readTailscale),
	}
	return httptransport.New(cfg, append(defaults, opts...)...)
}

// NewRouter mounts feature routes behind the same gate as the fully wired daemon.
func NewRouter(cfg config.Config, modules ...httptransport.RouteModule) (http.Handler, *httptransport.GateHandle, error) {
	return httptransport.NewRouter(cfg, gateOptions(), modules...)
}

// GateForConfig provides access to the authority shared by the daemon and routers.
func GateForConfig(cfg config.Config) *httptransport.GateHandle {
	return httptransport.GateForConfig(cfg, gateOptions())
}

func gateOptions() httptransport.GateOptions {
	return httptransport.GateOptions{OpenDeviceFiles: openDeviceFiles, ReadTailscale: readTailscale}
}

func openDeviceFiles(dir string) (httptransport.DeviceFiles, error) {
	files, err := devices.Open(dir, ReservedStateDirs()...)
	if err != nil {
		return nil, err
	}
	files.SetAuditLimit(httptransport.CapacityLimit(capacity.AuditSecurity))
	files.SetDeviceLimit(httptransport.CapacityLimit(capacity.DevicesList))
	return deviceFiles{files}, nil
}

type deviceFiles struct{ *devices.Files }

func (f deviceFiles) Save(state auth.State) error {
	err := f.Files.Save(state)
	switch {
	case errors.Is(err, devices.ErrDeviceListFull):
		return deviceListLimitError{err, httptransport.ErrDeviceListFull}
	case errors.Is(err, devices.ErrDeviceListTooLarge):
		return deviceListLimitError{err, httptransport.ErrDeviceListTooLarge}
	default:
		return err
	}
}

type deviceListLimitError struct {
	error
	kind error
}

func (e deviceListLimitError) Is(target error) bool { return target == e.kind }
func (e deviceListLimitError) Unwrap() error        { return e.error }

func readTailscale(dir string) (bool, string, bool) {
	values, err := nextconfig.Open(dir).Read()
	if err != nil {
		return false, "", false
	}
	remote, host := tailscaleHost(values)
	return remote, host, true
}

// UpdateTailscale applies the policy from the committed settings snapshot.
func UpdateTailscale(core *httptransport.Server, values nextconfig.Values) {
	core.UpdateTailscaleHost(tailscaleHost(values))
}

func tailscaleHost(values nextconfig.Values) (bool, string) {
	remote, _ := values.Bool("remote")
	host, _ := values.String("tailscale_hostname")
	if !nextconfig.ValidTailscaleHostname(host) {
		host = ""
	}
	return remote, host
}
