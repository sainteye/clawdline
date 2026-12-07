package outboxsvc

import (
	"sync"
	"time"
)

type noticeMemory struct {
	mu       sync.Mutex
	deferred map[string]time.Time
	// drafts is the composer text a held notice was last held for, so a
	// stash is only tried on text that stood still for a whole hold.
	drafts map[string]string
}

// deferredUntil is when a deferred notice may be tried again, zero when it is
// not deferred. A deferral that has passed is forgotten on the way out, so the
// map holds only waits that are still running.
func (o *noticeMemory) deferredUntil(noticeID string, now time.Time) time.Time {
	o.mu.Lock()
	defer o.mu.Unlock()
	until, ok := o.deferred[noticeID]
	if ok && !until.After(now) {
		delete(o.deferred, noticeID)
		return time.Time{}
	}
	return until
}

func (o *noticeMemory) deferNotice(noticeID string, until time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.deferred == nil {
		o.deferred = map[string]time.Time{}
	}
	o.deferred[noticeID] = until
}

func (o *noticeMemory) ForgetNotice(noticeID string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.deferred, noticeID)
	delete(o.drafts, noticeID)
}

func (o *noticeMemory) forgetDraft(noticeID string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.drafts, noticeID)
}

// sawDraft records the composer text a notice is held for and answers what it
// was at the look before, "" the first time.
func (o *noticeMemory) sawDraft(noticeID, text string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.drafts == nil {
		o.drafts = map[string]string{}
	}
	was := o.drafts[noticeID]
	o.drafts[noticeID] = text
	return was
}

func (s *Service[R]) DeferredNotices() int {
	s.noticeMemory.mu.Lock()
	defer s.noticeMemory.mu.Unlock()
	return len(s.noticeMemory.deferred)
}
