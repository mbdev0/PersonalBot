package subscriptionhub

import (
	"personal_bot/backend/pkg/logger"
	"sync"
)

type Hub[K comparable, M any] struct {
	subscriptions map[K]subscribers[M]
	last          map[K]M
	mu            sync.Mutex
	buffer        int
}

type subscribers[M any] struct {
	subs map[*Sub[M]]struct{}
}

type Sub[M any] struct {
	C    chan M
	once sync.Once
}

func NewSubHub[K comparable, M any]() *Hub[K, M] {
	return &Hub[K, M]{
		subscriptions: map[K]subscribers[M]{},
		last:          map[K]M{},
		buffer:        300,
	}
}

func (h *Hub[K, M]) Subscribe(k K) (sub *Sub[M], unsub func()) {
	h.mu.Lock()
	defer h.mu.Unlock()

	msgChan := make(chan M, h.buffer)
	group, ok := h.subscriptions[k]
	if !ok {
		group = subscribers[M]{subs: map[*Sub[M]]struct{}{}}
		h.subscriptions[k] = group
	}

	subscriber := &Sub[M]{C: msgChan}
	group.subs[subscriber] = struct{}{}
	h.subscriptions[k] = group

	if last, ok := h.last[k]; ok {
		subscriber.C <- last
	}

	unsub = func() {
		h.unsubscribe(k, subscriber)
	}

	return subscriber, unsub
}

func (h *Hub[K, M]) unsubscribe(k K, s *Sub[M]) {
	h.mu.Lock()
	defer h.mu.Unlock()

	delete(h.subscriptions[k].subs, s)

	if len(h.subscriptions[k].subs) <= 0 {
		delete(h.subscriptions, k)
		delete(h.last, k)
	}

	s.once.Do(func() { close(s.C) })
}

func (h *Hub[K, M]) Publish(k K, m M) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.last[k] = m

	for s := range h.subscriptions[k].subs {
		select {
		case s.C <- m:
		default:
			logger.InfoMessage("cannot pass event onto subscription channel")
		}
	}
}

func (h *Hub[K, M]) Remove(k K) {
	h.mu.Lock()
	defer h.mu.Unlock()

	for s := range h.subscriptions[k].subs {
		s.once.Do(func() { close(s.C) })
	}
	delete(h.subscriptions, k)
	delete(h.last, k)
}
