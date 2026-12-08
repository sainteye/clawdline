package cloudhttp

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/cloudkeys"
	"github.com/sainteye/clawdline/internal/adapters/peerstore"
	"github.com/sainteye/clawdline/internal/domain/agenthandoff"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

type peerStore struct{ *peerstore.Store }

func (s *Service) peerStoreDir() string {
	return filepath.Join(s.stateDir, cloudkeys.DirName)
}

func (s *Service) openPeerStore() (*peerStore, error) {
	st, err := peerstore.Open(s.peerStoreDir())
	if err != nil {
		return nil, err
	}
	return &peerStore{st}, nil
}

func isMissingPeerRecord(err error) bool { return errors.Is(err, agenthandoff.ErrRecordNotFound) }

func (st *peerStore) putMessage(ctx context.Context, request agenthandoff.Request, body []byte) error {
	return st.PutInbox(ctx, agenthandoff.InboxItem{Request: request, Body: string(body), At: time.Now().UTC()})
}

func (st *peerStore) acceptRemoteTask(ctx context.Context, start agenthandoff.TaskStart, body []byte) error {
	if _, err := st.RemoteTask(ctx, start.TaskID); err == nil {
		return errors.New("peer_task_opening_already_claimed")
	} else if !isMissingPeerRecord(err) {
		return err
	}
	return st.SaveRemoteTask(ctx, agenthandoff.RemoteTask{Start: start, Body: string(body),
		State: "accepted", At: time.Now().UTC()})
}

func (s *Service) peerStoreCapacity(name string) capacity.Reading {
	usage, err := peerstore.ReadUsage(context.Background(), s.peerStoreDir())
	if err != nil {
		return capacity.Unmeasured(err.Error())
	}
	var used int64
	switch name {
	case capacity.CloudPeerPairs:
		used = usage.Pairs
	case capacity.CloudPeerGrants:
		used = usage.Grants
	case capacity.CloudPeerInbox:
		used = usage.Inbox
	case capacity.CloudPeerOutbox:
		used = usage.Outbox
	}
	return capacity.Reading{Known: true, Used: used}
}
