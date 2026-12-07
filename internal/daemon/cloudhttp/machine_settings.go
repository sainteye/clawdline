package cloudhttp

import (
	"errors"
	"net/http"
	"os"
	"strings"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/cloudkeys"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func (s *Service) readCloudSettings() (adaptercloud.Settings, error) {
	return adaptercloud.ReadSettings(nextconfig.Open(s.stateDir))
}

func (s *Service) machineIdentityExists() (bool, error) {
	keys, err := cloudkeys.Open(s.stateDir)
	if err != nil {
		return false, err
	}
	_, found, err := adaptercloud.NewIdentityStore(keys.Dir()).Load()
	return found, err
}

func (s *Service) setCloudEnabled(on bool) error {
	return adaptercloud.SetEnabled(nextconfig.Open(s.stateDir), on)
}

func (s *Service) setTerminalDirect(on bool) error {
	return adaptercloud.SetTerminalDirect(nextconfig.Open(s.stateDir), on)
}

func (s *Service) setDirectLocalNetwork(on bool) error {
	return adaptercloud.SetDirectLocalNetwork(nextconfig.Open(s.stateDir), on)
}

func writeCloudOnboardingFailure(w http.ResponseWriter, err error) {
	failure := adaptercloud.DescribeFailure(err)
	if failure.Kind != "" {
		httptransport.WriteRawAuthRefusal(w, http.StatusBadGateway, failure.Code, failure.String())
		return
	}
	code := "cloud_local_failed"
	if errors.Is(err, os.ErrPermission) {
		code = "cloud_store_forbidden"
	}
	httptransport.WriteRawAuthRefusal(w, http.StatusInternalServerError, code, strings.TrimSpace(err.Error()))
}
