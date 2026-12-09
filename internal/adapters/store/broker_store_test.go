package store_test

import (
	"io"
	"reflect"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskstore"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/adapters/workstore"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
)

var (
	_ brokerstate.BrokerEventRepository        = (*store.Store)(nil)
	_ brokerstate.BrokerTaskRepository         = (*store.BrokerTaskStore)(nil)
	_ brokerstate.BrokerNoticeRepository       = (*taskstore.NoticeStore)(nil)
	_ brokerstate.BrokerCoordinationRepository = (*taskstore.CoordStore)(nil)
	_ brokerstate.BrokerOutboxRepository       = (*taskstore.OutboxStore)(nil)
	_ brokerstate.BrokerReceiptRepository      = (*taskstore.ReceiptStore)(nil)
	_ brokerstate.HandoverRepository           = (*proposalstore.HandoverStore)(nil)
	_ brokerstate.ResourceRepository           = (*usagestore.ResourceStore)(nil)
	_ brokerstate.SessionBoardRepository       = (*sessionstore.BoardStore)(nil)
	_ brokerstate.SessionPauseRepository       = (*sessionstore.Store)(nil)
	_ brokerstate.SquadLaunchRepository        = (*squadstore.LaunchStore)(nil)
	_ brokerstate.BrokerWorkBoardRepository    = (*store.BrokerWorkBoardStore)(nil)
	_ brokerstate.BrokerWorkItemRepository     = (*store.BrokerWorkItemStore)(nil)
	_ brokerstate.BrokerTodoRepository         = (*workstore.WorkflowStore)(nil)
	_ brokerstate.BrokerWorkflowRepository     = (*workstore.WorkflowStore)(nil)
)

func TestBrokerStoreDoesNotPromoteStoreLifecycleOrObservers(t *testing.T) {
	if _, ok := any((*store.BrokerStore)(nil)).(io.Closer); ok {
		t.Fatal("*store.BrokerStore must not implement io.Closer")
	}
	typ := reflect.TypeOf((*store.BrokerStore)(nil))
	if typ.NumMethod() != 0 {
		t.Errorf("*store.BrokerStore has %d methods, want 0 promoted or forwarding methods", typ.NumMethod())
	}
	for _, forbidden := range []string{
		"Close",
		"DB",
		"ObserveFailing",
		"MaintainEvery",
		"PruneEvents",
		"PruneBrokerNotices",
		"ReadPool",
		"ProjectAssistantDatabase",
		"ProjectAssistantReader",
	} {
		if _, exists := typ.MethodByName(forbidden); exists {
			t.Errorf("*store.BrokerStore unexpectedly promotes Store method %s", forbidden)
		}
	}
}
