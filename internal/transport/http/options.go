package http

import (
	"errors"

	"github.com/sainteye/clawdline/internal/domain/apiperformance"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/refusalmetrics"
)

// Option configures a Server at construction time so the composition root
// (internal/daemon) supplies concrete platform adapters without internal/transport/http
// importing them directly.
type Option func(*Server)

// DeviceFiles supplies the gate's authority state, machine token and log paths.
type DeviceFiles interface {
	auth.Store
	MachineToken() (string, error)
	LocalTokenPath() string
	MachineTokenPath() string
	AuditPath() string
	AuditReading() capacity.Reading
	DevicesReading() capacity.Reading
}

var (
	ErrDeviceListFull     = errors.New("device_list_full")
	ErrDeviceListTooLarge = errors.New("the device list would be larger than the daemon reads")
)

// GateOptions supplies the gate's persistence and startup settings readers.
// ReadTailscale returns a validated name or an empty string.
type GateOptions struct {
	OpenDeviceFiles func(dir string) (DeviceFiles, error)
	ReadTailscale   func(dir string) (remote bool, host string, ok bool)
}

func WithDeviceFilesOpener(opener func(string) (DeviceFiles, error)) Option {
	return func(s *Server) { s.gateOptions.OpenDeviceFiles = opener }
}

func WithTailscaleReader(reader func(string) (bool, string, bool)) Option {
	return func(s *Server) { s.gateOptions.ReadTailscale = reader }
}

func WithAPIPerformanceStore(opener apiperformance.StoreOpener) Option {
	return func(s *Server) { s.apiPerfStore = opener }
}

func WithRefusalMetricsStore(opener refusalmetrics.StoreOpener) Option {
	return func(s *Server) { s.refusalMetricsStore = opener }
}
