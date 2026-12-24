/*
 * Copyright Octelium Labs, LLC. All rights reserved.
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package workspace

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/octelium/octelium/cluster/common/vutils"
	"go.uber.org/zap"
)

type eventPublisher struct {
	mu          sync.RWMutex
	subMap      map[string]*eventSubscription
	sendTimeout time.Duration
	lastFailure *ccordiumv1.ListenEventResponse
}

func newEventPublisher() *eventPublisher {
	return &eventPublisher{
		subMap:      make(map[string]*eventSubscription),
		sendTimeout: 5 * time.Second,
	}
}

func (p *eventPublisher) subscribe() *eventSubscription {
	ret := &eventSubscription{
		id:     vutils.UUIDv4(),
		resp:   make(chan *ccordiumv1.ListenEventResponse, 1000),
		doneCh: make(chan struct{}),
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.subMap[ret.id] = ret
	if p.lastFailure != nil {
		ret.resp <- p.lastFailure
	}
	return ret
}

func (p *eventPublisher) unsubscribe(id string) {
	p.mu.Lock()
	sub, ok := p.subMap[id]
	delete(p.subMap, id)
	p.mu.Unlock()

	if !ok {
		return
	}

	close(sub.doneCh)

	if droppedN := sub.droppedN.Load(); droppedN > 0 {
		zap.L().Warn("Event subscriber unsubscribed with dropped events",
			zap.String("subID", sub.id), zap.Uint64("droppedEvents", droppedN))
	}
}

func (p *eventPublisher) publish(event *ccordiumv1.ListenEventResponse) {
	p.mu.Lock()
	if event.GetFailure() != nil {
		p.lastFailure = event
	}
	subs := make([]*eventSubscription, 0, len(p.subMap))
	for _, itm := range p.subMap {
		subs = append(subs, itm)
	}
	p.mu.Unlock()

	for _, itm := range subs {
		itm.send(event, p.sendTimeout)
	}
}

type eventSubscription struct {
	id     string
	resp   chan *ccordiumv1.ListenEventResponse
	doneCh chan struct{}

	isLagging atomic.Bool
	droppedN  atomic.Uint64
}

func (s *eventSubscription) send(event *ccordiumv1.ListenEventResponse, timeout time.Duration) {
	select {
	case s.resp <- event:
		s.setCaughtUp()
		return
	case <-s.doneCh:
		return
	default:
	}

	if s.isLagging.Load() && event.GetFailure() == nil {
		s.droppedN.Add(1)
		return
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case s.resp <- event:
		s.setCaughtUp()
	case <-s.doneCh:
	case <-timer.C:
		s.droppedN.Add(1)
		if !s.isLagging.Swap(true) {
			zap.L().Warn("Event subscriber is not draining its events. Dropping events until it catches up",
				zap.String("subID", s.id))
		}
	}
}

func (s *eventSubscription) setCaughtUp() {
	if s.isLagging.CompareAndSwap(true, false) {
		zap.L().Info("Event subscriber caught up",
			zap.String("subID", s.id), zap.Uint64("droppedEvents", s.droppedN.Swap(0)))
	}
}

func (s *Server) ListenEvent(req *ccordiumv1.ListenEventRequest, srv ccordiumv1.WorkspaceService_ListenEventServer) error {

	ctx := srv.Context()

	zap.L().Debug("Starting ListenEvent loop")

	sub := s.eventPublisher.subscribe()
	defer s.eventPublisher.unsubscribe(sub.id)

	for {
		select {
		case <-ctx.Done():
			zap.L().Debug("Exiting ListenEvent. ctx done")
			return nil
		case msg, ok := <-sub.resp:
			if !ok {
				zap.L().Debug("Exiting ListenTerminal. Subscription ended")
				return nil
			}

			if err := srv.Send(msg); err != nil {
				zap.L().Error("Could not send ListenEventResp",
					zap.Error(err))
				return err
			}
		}
	}

}
