package http

import (
	"context"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/enrollment"
)

// pairingOnlyLine is a Cloud line that has an identity and nothing else.
type pairingOnlyLine struct{ pairing *enrollment.Pairing }

func (l pairingOnlyLine) Status() cloudtransport.Status { return cloudtransport.Status{Enabled: true} }
func (l pairingOnlyLine) Pairing() *enrollment.Pairing  { return l.pairing }
func (l pairingOnlyLine) RotationCost() []string        { return nil }
func (l pairingOnlyLine) RotateSigningKey(context.Context, bool) (cloudtransport.RotationOutcome, error) {
	return cloudtransport.RotationOutcome{}, nil
}
