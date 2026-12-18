package api

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestOutboxHubSharesPollerAndCleansUpSubscribers(t *testing.T) {
	var mu sync.Mutex
	polls := 0
	hub := &outboxHub{
		s: &server{outboxStreamPollInterval: 5 * time.Millisecond},
		queryMaxFn: func(context.Context, string) (int, error) {
			mu.Lock()
			polls++
			mu.Unlock()
			return 1, nil
		},
	}
	sub1, unsub1, err := hub.subscribe("org_1")
	if err != nil {
		t.Fatalf("subscribe 1: %v", err)
	}
	sub2, unsub2, err := hub.subscribe("org_1")
	if err != nil {
		t.Fatalf("subscribe 2: %v", err)
	}
	if sub1 == sub2 {
		t.Fatalf("subscribers share a channel")
	}
	if got := hub.subscriberCount("org_1"); got != 2 {
		t.Fatalf("subscriber count = %d, want 2", got)
	}
	select {
	case <-sub1.notify:
	case <-time.After(time.Second):
		t.Fatalf("subscriber 1 not notified")
	}
	select {
	case <-sub2.notify:
	case <-time.After(time.Second):
		t.Fatalf("subscriber 2 not notified")
	}
	unsub1()
	if got := hub.subscriberCount("org_1"); got != 1 {
		t.Fatalf("subscriber count after unsub1 = %d, want 1", got)
	}
	mu.Lock()
	before := polls
	mu.Unlock()
	time.Sleep(30 * time.Millisecond)
	unsub2()
	if got := hub.subscriberCount("org_1"); got != 0 {
		t.Fatalf("subscriber count after unsub2 = %d, want 0", got)
	}
	mu.Lock()
	after := polls
	mu.Unlock()
	if before == 0 || after < before {
		t.Fatalf("shared poller did not run: before=%d after=%d", before, after)
	}
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	settled := polls
	mu.Unlock()
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	finalPolls := polls
	mu.Unlock()
	if finalPolls != settled {
		t.Fatalf("poller kept running after last unsubscribe: settled=%d final=%d", settled, finalPolls)
	}
}

func TestOutboxHubEnforcesPerOrgSubscriberLimit(t *testing.T) {
	hub := &outboxHub{
		s: &server{outboxStreamPollInterval: time.Hour},
		queryMaxFn: func(context.Context, string) (int, error) {
			return 0, nil
		},
	}
	unsubs := make([]func(), 0, maxOutboxStreamSubscribersPerOrg)
	for i := 0; i < maxOutboxStreamSubscribersPerOrg; i++ {
		_, unsub, err := hub.subscribe("org_limit")
		if err != nil {
			t.Fatalf("subscribe %d: %v", i, err)
		}
		unsubs = append(unsubs, unsub)
	}
	if _, _, err := hub.subscribe("org_limit"); err == nil {
		t.Fatalf("subscribe above limit succeeded")
	}
	_, unsubOther, err := hub.subscribe("org_other")
	if err != nil {
		t.Fatalf("other org should not be limited: %v", err)
	}
	for _, unsub := range unsubs {
		unsub()
	}
	unsubOther()
}
