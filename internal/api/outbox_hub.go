package api

import (
	"context"
	"sync"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
)

const maxOutboxStreamSubscribersPerOrg = 256

type outboxSubscriber struct {
	notify chan struct{}
}

type outboxOrgPoller struct {
	subs    map[*outboxSubscriber]struct{}
	lastSeq int
	cancel  context.CancelFunc
}

// outboxHub shares one outbox sequence poller per organization among all open
// SSE subscribers, replacing per-client polling. Subscribers still read the
// durable outbox with their own cursor/project filter on wakeup, preserving
// Last-Event-ID recovery and exactly-once cursor advancement.
type outboxHub struct {
	s          *server
	queryMaxFn func(context.Context, string) (int, error)

	mu   sync.Mutex
	orgs map[string]*outboxOrgPoller
}

func newOutboxHub(s *server) *outboxHub {
	return &outboxHub{
		s:    s,
		orgs: make(map[string]*outboxOrgPoller),
	}
}

func (h *outboxHub) queryMax(ctx context.Context, orgID string) (int, error) {
	if h.queryMaxFn != nil {
		return h.queryMaxFn(ctx, orgID)
	}
	return h.s.queryOutboxMaxSequence(ctx, orgID)
}

func (h *outboxHub) subscribe(orgID string) (*outboxSubscriber, func(), error) {
	h.mu.Lock()
	if h.orgs == nil {
		h.orgs = make(map[string]*outboxOrgPoller)
	}
	poller := h.orgs[orgID]
	if poller == nil {
		ctx, cancel := context.WithCancel(context.Background())
		poller = &outboxOrgPoller{
			subs:    make(map[*outboxSubscriber]struct{}),
			lastSeq: -1,
			cancel:  cancel,
		}
		h.orgs[orgID] = poller
		go h.runPoller(ctx, orgID, poller)
	}
	if len(poller.subs) >= maxOutboxStreamSubscribersPerOrg {
		h.mu.Unlock()
		return nil, nil, apperr.Unavailable("outbox stream subscriber limit reached")
	}
	sub := &outboxSubscriber{notify: make(chan struct{}, 1)}
	poller.subs[sub] = struct{}{}
	h.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			h.mu.Lock()
			current := h.orgs[orgID]
			if current != nil {
				delete(current.subs, sub)
				if len(current.subs) == 0 {
					delete(h.orgs, orgID)
					current.cancel()
				}
			}
			h.mu.Unlock()
		})
	}
	return sub, unsubscribe, nil
}

func (h *outboxHub) runPoller(ctx context.Context, orgID string, poller *outboxOrgPoller) {
	interval := h.s.outboxStreamPollInterval
	if interval <= 0 {
		interval = defaultOutboxStreamPollInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			maxSeq, err := h.queryMax(queryCtx, orgID)
			cancel()
			if ctx.Err() != nil {
				return
			}
			h.mu.Lock()
			subs := make([]*outboxSubscriber, 0, len(poller.subs))
			for sub := range poller.subs {
				subs = append(subs, sub)
			}
			notify := false
			if err != nil {
				notify = true
			} else if maxSeq > poller.lastSeq {
				poller.lastSeq = maxSeq
				notify = true
			}
			h.mu.Unlock()
			if notify {
				for _, sub := range subs {
					select {
					case sub.notify <- struct{}{}:
					default:
					}
				}
			}
		}
	}
}

func (h *outboxHub) subscriberCount(orgID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	poller := h.orgs[orgID]
	if poller == nil {
		return 0
	}
	return len(poller.subs)
}

func (h *outboxHub) totalSubscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	total := 0
	for _, poller := range h.orgs {
		total += len(poller.subs)
	}
	return total
}
