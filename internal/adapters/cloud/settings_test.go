package cloud

import (
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"os"
	"path/filepath"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
)

func settingsFile(t *testing.T, body string) *nextconfig.File {
	t.Helper()
	dir := t.TempDir()
	if body != "" {
		if err := os.WriteFile(filepath.Join(dir, nextconfig.FileName), []byte(body), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	return nextconfig.Open(dir)
}

// No file, no switch, no line. A first run must not reach anybody's account.
func TestTheLineIsOffUntilSomebodySaysOtherwise(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"no file":        "",
		"empty object":   `{}`,
		"other keys":     `{"hotkey":"cmd+shift+k"}`,
		"switch absent":  `{"cloud_relay_url":"wss://relay.clawdline.com/v1/connect"}`,
		"switch false":   `{"cloud_enabled":false}`,
		"switch not set": `{"cloud_enabled":null}`,
	} {
		settings, err := ReadSettings(settingsFile(t, body))
		if name == "switch not set" {
			// `null` is not `true`; it is also not a boolean, so it is a
			// refusal rather than a silent off. Either answer keeps the line
			// down, and the refusal says why.
			if err == nil && settings.Enabled {
				t.Fatalf("%s: the line came up", name)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if settings.Enabled {
			t.Fatalf("%s: the line is on", name)
		}
	}
}

// The defaults point at production, so a machine that is switched on without
// any other configuration goes where it should.
func TestTheDefaultsArePublicClawdline(t *testing.T) {
	t.Parallel()
	settings, err := ReadSettings(settingsFile(t, `{"cloud_enabled":true}`))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !settings.Enabled {
		t.Fatal("the switch did not take")
	}
	if settings.RelayURL != domaincloud.DefaultRelayURL || settings.APIBase != domaincloud.DefaultAPIBase {
		t.Fatalf("endpoints: %s %s", settings.RelayURL, settings.APIBase)
	}
	if !settings.TerminalDirect || settings.DirectUDPPort != 0 || settings.DirectPublicIP != "" {
		t.Fatalf("direct defaults: %+v", settings)
	}
}

// Same-network direct connections are off until the file says true, and the
// switch survives a write of anything else.
func TestSameNetworkDirectIsOffUntilTurnedOn(t *testing.T) {
	t.Parallel()
	settings, err := ReadSettings(settingsFile(t, `{"cloud_enabled":true,"cloud_terminal_direct":true}`))
	if err != nil || settings.DirectLocalNetwork {
		t.Fatalf("same network on by default: %+v %v", settings, err)
	}
	if _, err := ReadSettings(settingsFile(t, `{"cloud_direct_local_network":"yes"}`)); err == nil {
		t.Fatal("accepted a same-network switch that is not a boolean")
	}
	file := settingsFile(t, `{"cloud_terminal_direct":false}`)
	for _, on := range []bool{true, false, true} {
		if err := SetDirectLocalNetwork(file, on); err != nil {
			t.Fatal(err)
		}
		settings, err := ReadSettings(file)
		if err != nil || settings.DirectLocalNetwork != on || settings.TerminalDirect {
			t.Fatalf("round trip to %v: %+v %v", on, settings, err)
		}
	}
}

func TestFixedDirectEndpointRequiresAPublicIPv4AndPort(t *testing.T) {
	t.Parallel()
	settings, err := ReadSettings(settingsFile(t, `{"cloud_direct_udp_port":3479,"cloud_direct_public_ip":"198.51.100.10"}`))
	if err != nil || settings.DirectUDPPort != 3479 || settings.DirectPublicIP != "198.51.100.10" {
		t.Fatalf("fixed endpoint: %+v %v", settings, err)
	}
	for _, body := range []string{
		`{"cloud_direct_udp_port":3479}`,
		`{"cloud_direct_public_ip":"198.51.100.10"}`,
		`{"cloud_direct_udp_port":80,"cloud_direct_public_ip":"198.51.100.10"}`,
		`{"cloud_direct_udp_port":3479,"cloud_direct_public_ip":"127.0.0.1"}`,
		`{"cloud_direct_udp_port":3479,"cloud_direct_public_ip":"invalid"}`,
	} {
		if _, err := ReadSettings(settingsFile(t, body)); err == nil {
			t.Fatalf("accepted incomplete or unsafe endpoint: %s", body)
		}
	}
}

// A malformed endpoint stops the line and says so. The alternative is a
// machine that quietly falls back to production when somebody meant to point
// it at a relay of their own.
func TestABadEndpointIsARefusalNotADefault(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"switch is a string":   `{"cloud_enabled":"yes"}`,
		"relay is not a URL":   `{"cloud_relay_url":"::not a url::"}`,
		"relay is http":        `{"cloud_relay_url":"http://relay.clawdline.com/v1/connect"}`,
		"relay has a query":    `{"cloud_relay_url":"wss://relay.clawdline.com/v1/connect?token=abc"}`,
		"relay has a password": `{"cloud_relay_url":"wss://u:p@relay.clawdline.com/v1/connect"}`,
		"relay path is wrong":  `{"cloud_relay_url":"wss://relay.clawdline.com/v2/socket"}`,
		"api is not a URL":     `{"cloud_api_base":"::nope::"}`,
	} {
		if _, err := ReadSettings(settingsFile(t, body)); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
}

// Plain ws:// is for a relay on this machine and nowhere else. A device token
// on an unencrypted socket to another host is the credential in clear.
func TestPlainWebSocketsAreOnlyForThisMachine(t *testing.T) {
	t.Parallel()
	if err := ValidateRelayURL("ws://127.0.0.1:8787/v1/connect"); err != nil {
		t.Fatalf("a local relay: %v", err)
	}
	if err := ValidateRelayURL("ws://localhost:8787/v1/connect"); err != nil {
		t.Fatalf("localhost: %v", err)
	}
	if err := ValidateRelayURL("ws://relay.example.com/v1/connect"); err == nil {
		t.Fatal("an unencrypted socket to another host was accepted")
	}
	if err := ValidateAPIBase("http://example.com"); err == nil {
		t.Fatal("an unencrypted control plane on another host was accepted")
	}
	if err := ValidateAPIBase("http://127.0.0.1:8180"); err != nil {
		t.Fatalf("a local control plane: %v", err)
	}
}

// Turning the switch on keeps every other key, including one this daemon has
// never heard of.
func TestTheSwitchIsAMergeNotAnOverwrite(t *testing.T) {
	t.Parallel()
	file := settingsFile(t, `{"hotkey":"cmd+shift+k","something_else":{"kept":true}}`)
	if err := SetEnabled(file, true); err != nil {
		t.Fatalf("set: %v", err)
	}
	values, err := file.Read()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if hotkey, ok := values.String("hotkey"); !ok || hotkey != "cmd+shift+k" {
		t.Fatalf("the hotkey did not survive: %q %v", hotkey, ok)
	}
	if _, ok := values.Raw["something_else"]; !ok {
		t.Fatal("an unknown key did not survive")
	}
	settings, err := ReadSettings(file)
	if err != nil || !settings.Enabled {
		t.Fatalf("after the write: %+v %v", settings, err)
	}
}
