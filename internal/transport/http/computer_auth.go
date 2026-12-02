package http

import (
	"net/http"

	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/computer"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
)

// computerGrant is what a person's caller may do on /v1/computer/*.
type computerGrant int

const (
	computerNone computerGrant = iota
	computerRead
	computerOperate
)

// computerPerson is an authenticated person on a computer route: the device
// that a takeover binds to, whether they came through Cloud, and their grant.
type computerPerson struct {
	device string
	remote bool
	grant  computerGrant
}

// computerPersonOf judges a person's caller. A Cloud request is judged by its
// verified viewer grant alone and never by the daemon credential it was
// dispatched with. A local request must be either a paired device (a paired
// phone or browser, or the browser device `clawdline open` mints) or this
// machine's own desktop shell window carrying the local token in the HttpOnly
// session cookie (shell/darwin/Pairing.swift), whose writes are enforced by
// gate.go's same-origin Origin and Sec-Fetch-Site checks. The orchestrator
// credential and a bare local-token Bearer header are never a person.
func (s *Server) computerPersonOf(r *http.Request) (computerPerson, bool) {
	a := accessOf(r)
	if a.machine || a.gate == nil {
		return computerPerson{}, false
	}
	v := a.gate.auth.Revalidate(a.verdict)
	if !v.Allowed || !v.Caps.Has(auth.Read) {
		return computerPerson{}, false
	}
	ctx := r.Context()
	if sender := cloudtransport.CloudViewerOf(ctx); sender != "" {
		i, err := s.projectAssistantIdentity()
		if err != nil || !i.Valid() {
			return computerPerson{}, false
		}
		g, err := cloudtransport.CloudViewerGrant(ctx, i.AccountID)
		if err != nil {
			return computerPerson{}, false
		}
		p := computerPerson{device: "cloud:" + g.PrincipalID, remote: true, grant: computerRead}
		if g.Writable {
			p.grant = computerOperate
		}
		return p, true
	}
	if cloudtransport.ViaCloud(ctx) {
		return computerPerson{}, false
	}
	if v.Local {
		if a.localBearer {
			return computerPerson{}, false
		}
		p := computerPerson{device: v.Device, grant: computerRead}
		if v.Caps.Has(auth.Send) {
			p.grant = computerOperate
		}
		return p, true
	}
	// A transport boundary (forged actor header, Tailscale) strips v.Local
	// while the underlying device record is still local; refuse it here.
	if d, held := a.gate.auth.Holds(v.Device); !held || d.Local {
		return computerPerson{}, false
	}
	p := computerPerson{device: v.Device, grant: computerRead}
	if v.Caps.Has(auth.Send) {
		p.grant = computerOperate
	}
	return p, true
}

// requireComputerPerson answers a refusal unless a person with at least the
// grant is asking.
func (s *Server) requireComputerPerson(w http.ResponseWriter, r *http.Request, need computerGrant) (computerPerson, bool) {
	p, ok := s.computerPersonOf(r)
	if !ok {
		writeRawRefusal(w, http.StatusForbidden, "forbidden", "Only the person, from a paired device or browser, may do this.")
		return p, false
	}
	if p.grant < need {
		writeRawRefusal(w, http.StatusForbidden, "forbidden", "This device may read computer control, and not change it.")
		return p, false
	}
	return p, true
}

// computerSessionActor resolves a Session caller: the orchestrator
// credential and a conversation bound to a live Session on this machine.
func (s *Server) computerSessionActor(r *http.Request, conversation string) (computer.Actor, error) {
	if !machineAuthed(r) {
		return computer.Actor{}, computer.Refuse(computer.CodeBadRequest, "only a Session on this machine may run computer commands")
	}
	if s.broker == nil {
		return computer.Actor{}, computer.Refuse(computer.CodeDriverUnavailable, "the live Session registry is unavailable")
	}
	sess, err := s.broker.LiveSession(r.Context(), conversation)
	if err != nil {
		return computer.Actor{}, computer.Refuse(computer.CodeBadRequest, "computer commands must come from a live Session on this machine")
	}
	return computer.Actor{Kind: computer.ActorSession, ID: conversation, DisplayName: sess.Label,
		Incarnation: sessionIncarnation(sess.ID, sess.PID)}, nil
}
