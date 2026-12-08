package store_test

import (
	"io"
	"reflect"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
)

var _ brokerstate.BrokerStorePort = (*store.BrokerStore)(nil)

func TestBrokerStoreDoesNotPromoteStoreLifecycleOrObservers(t *testing.T) {
	if _, ok := any((*store.BrokerStore)(nil)).(io.Closer); ok {
		t.Fatal("*store.BrokerStore must not implement io.Closer")
	}
	typ := reflect.TypeOf((*store.BrokerStore)(nil))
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
