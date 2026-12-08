package cloud

import (
	"crypto/rand"
	"strings"
	"testing"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	cloudterminal "github.com/sainteye/clawdline/internal/transport/cloud/terminal"
)

func TestCloudHistoryMaximumReceiptFitsReservedPublishSlot(t *testing.T) {
	signer, err := domaincloud.NewDeviceKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := domaincloud.NewContentKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	channel := "termr/" + strings.Repeat("m", 128) + "/" + strings.Repeat("v", 128) + "/" + strings.Repeat("c", 22)
	envelope, err := domaincloud.Seal(make([]byte, cloudterminal.CloudTerminalHistoryReceiptBytesLimit), domaincloud.SealParams{
		Ch: channel, Seq: 9007199254740991, Ts: 9007199254740991,
		Class: domaincloud.ClassCtl, KeyID: strings.Repeat("k", 64), Sender: strings.Repeat("m", 128),
		Key: key, Signer: signer,
	})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := envelope.CanonicalJSON()
	if err != nil {
		t.Fatal(err)
	}
	frame := adaptercloud.PublishFrame(encoded)
	if len(frame) > 12<<10 {
		t.Fatalf("maximum history publish frame = %d bytes", len(frame))
	}
}
