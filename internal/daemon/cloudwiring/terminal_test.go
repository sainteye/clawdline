package cloudwiring

import (
	"context"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/capacity"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
)

func TestNewTerminalServiceWiresHostAndLifecycle(t *testing.T) {
	if NewTerminalService(nil) != nil {
		t.Fatal("NewTerminalService(nil) returned non-nil")
	}
	link, _, err := OpenLink(cloudtransport.LinkOptions{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewTerminalService(link)
	if svc == nil {
		t.Fatal("NewTerminalService returned nil for disabled Link")
	}
	link.SetTerminalIngress(svc)

	if r := svc.Capacity(capacity.CloudTerminalConnections); !r.Known || r.Used != 0 {
		t.Fatalf("initial connections capacity = %+v, want Known=true Used=0", r)
	}
	if r := svc.Capacity(capacity.CloudTerminalDirectPeers); !r.Known || r.Used != 0 {
		t.Fatalf("initial direct peers capacity = %+v, want Known=true Used=0", r)
	}

	ctx, cancel := context.WithCancel(context.Background())
	wait := svc.Start(ctx)
	if r := svc.Capacity(capacity.CloudTerminalIngress); !r.Known || r.Used != 0 {
		t.Fatalf("running ingress capacity = %+v, want Known=true Used=0", r)
	}
	cancel()
	wait()
	svc.CloseMux()
}
