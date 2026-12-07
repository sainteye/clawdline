package computer

import (
	"net/http"

	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/computer"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type personGrant int

const (
	grantNone personGrant = iota
	grantRead
	grantOperate
)

type person struct {
	device string
	remote bool
	grant  personGrant
}

// personOf judges a person's caller using only the request's gate access context
// and verified Cloud viewer grant. The orchestrator credential and a bare
// local-token Bearer header are never a person.
func (s *Service) personOf(r *http.Request) (person, bool) {
	a := httptransport.AccessOf(r)
	if a.IsMachine() || !a.HasGate() {
		return person{}, false
	}
	v := a.Revalidate()
	if !v.Allowed || !v.Caps.Has(auth.Read) {
		return person{}, false
	}
	ctx := r.Context()
	if sender := cloudtransport.CloudViewerOf(ctx); sender != "" {
		s.mu.Lock()
		accountFn := s.accountID
		s.mu.Unlock()
		if accountFn == nil {
			return person{}, false
		}
		accountID, ok := accountFn()
		if !ok || accountID == "" {
			return person{}, false
		}
		g, err := cloudtransport.CloudViewerGrant(ctx, accountID)
		if err != nil {
			return person{}, false
		}
		p := person{device: "cloud:" + g.PrincipalID, remote: true, grant: grantRead}
		if g.Writable {
			p.grant = grantOperate
		}
		return p, true
	}
	if cloudtransport.ViaCloud(ctx) {
		return person{}, false
	}
	if v.Local {
		if a.IsLocalBearer() {
			return person{}, false
		}
		p := person{device: v.Device, grant: grantRead}
		if v.Caps.Has(auth.Send) {
			p.grant = grantOperate
		}
		return p, true
	}
	// A transport boundary (forged actor header, Tailscale) strips v.Local
	// while the underlying device record is still local; refuse it here.
	if d, held := a.HoldsDevice(v.Device); !held || d.Local {
		return person{}, false
	}
	p := person{device: v.Device, grant: grantRead}
	if v.Caps.Has(auth.Send) {
		p.grant = grantOperate
	}
	return p, true
}

// PersonOperates reports whether r is an authenticated person with operate grant.
func (s *Service) PersonOperates(r *http.Request) bool {
	p, ok := s.personOf(r)
	return ok && p.grant >= grantOperate
}

func (s *Service) requirePerson(w http.ResponseWriter, r *http.Request, need personGrant) (person, bool) {
	p, ok := s.personOf(r)
	if !ok {
		httptransport.WriteRawRefusal(w, http.StatusForbidden, "forbidden", "Only the person, from a paired device or browser, may do this.")
		return p, false
	}
	if p.grant < need {
		httptransport.WriteRawRefusal(w, http.StatusForbidden, "forbidden", "This device may read computer control, and not change it.")
		return p, false
	}
	return p, true
}

func (s *Service) sessionActor(r *http.Request, conversation string) (computer.Actor, error) {
	if !httptransport.MachineAuthed(r) {
		return computer.Actor{}, computer.Refuse(computer.CodeBadRequest, "only a Session on this machine may run computer commands")
	}
	s.mu.Lock()
	liveFn := s.liveSession
	s.mu.Unlock()
	if liveFn == nil {
		return computer.Actor{}, computer.Refuse(computer.CodeDriverUnavailable, "the live Session registry is unavailable")
	}
	sess, err := liveFn(r.Context(), conversation)
	if err != nil {
		return computer.Actor{}, computer.Refuse(computer.CodeBadRequest, "computer commands must come from a live Session on this machine")
	}
	return computer.Actor{
		Kind:        computer.ActorSession,
		ID:          conversation,
		DisplayName: sess.Label,
		Incarnation: SessionIncarnation(sess.ID, sess.PID),
	}, nil
}
