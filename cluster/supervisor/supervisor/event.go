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

package supervisor

import (
	"io"
	"slices"
	"sync"
	"time"

	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/octelium/octelium/cluster/common/vutils"
	"github.com/octelium/octelium/pkg/grpcerr"
	"github.com/pkg/errors"
	"go.uber.org/zap"
)

const maxLogHistoryBytes = 1024 * 1024

type eventPublisher struct {
	mu     sync.RWMutex
	subMap map[string]*eventSubscription

	logHistory      []*ccordiumv1.ListenEventResponse
	logHistoryBytes int
}

func (p *eventPublisher) subscribe() *eventSubscription {
	ret := &eventSubscription{
		id:   vutils.UUIDv4(),
		resp: make(chan *ccordiumv1.ListenEventResponse, 1000),
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	ret.logHistory = slices.Clone(p.logHistory)
	p.subMap[ret.id] = ret
	return ret
}

func (p *eventPublisher) unsubscribe(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.subMap, id)
}

func (p *eventPublisher) publish(event *ccordiumv1.ListenEventResponse) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.addToLogHistory(event)

	for _, itm := range p.subMap {
		select {
		case itm.resp <- event:
		default:
			zap.L().Warn("Dropping event for a lagging subscriber", zap.String("subID", itm.id))
		}
	}
}

func (p *eventPublisher) addToLogHistory(event *ccordiumv1.ListenEventResponse) {
	if event.GetListenLogResponse() == nil {
		return
	}

	p.logHistory = append(p.logHistory, event)
	p.logHistoryBytes += getLogEventBytes(event)

	for p.logHistoryBytes > maxLogHistoryBytes && len(p.logHistory) > 1 {
		p.logHistoryBytes -= getLogEventBytes(p.logHistory[0])
		p.logHistory[0] = nil
		p.logHistory = p.logHistory[1:]
	}
}

func getLogEventBytes(event *ccordiumv1.ListenEventResponse) int {
	return len(event.GetListenLogResponse().GetData()) + 64
}

type eventSubscription struct {
	id         string
	resp       chan *ccordiumv1.ListenEventResponse
	logHistory []*ccordiumv1.ListenEventResponse
}

func (s *Server) runListenEventLoop() {
	defer close(s.eventLoopDoneCh)

	if err := s.startListenEvent(); err != nil {
		if errors.Is(err, io.EOF) || grpcerr.IsUnavailable(err) {
			return
		}
		zap.L().Error("Could not listen to events of the Workspace container", zap.Error(err))
	}
}

func (s *Server) startListenEvent() error {

	flr, err := s.wsC.ListenEvent(s.ctxMain, &ccordiumv1.ListenEventRequest{})
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return errors.Errorf("Could not do listenEvent: %+v", err)
	}

	zap.L().Debug("Starting listenEvent loop")
	defer zap.L().Debug("Exiting listenEvent loop")
	for {
		select {
		case <-s.ctxMain.Done():
			return nil
		default:
			msg, err := flr.Recv()
			if err != nil {
				if errors.Is(err, io.EOF) {
					zap.L().Debug("Received EOF on listenEvent. Exiting the loop.")
					return nil
				}
				if s.ctxMain.Err() != nil {
					return nil
				}
				return err
			}

			if err := s.handleEvent(msg); err != nil {
				zap.L().Error("Could not handle event", zap.Error(err), zap.Any("event", msg))
				time.Sleep(200 * time.Millisecond)
			}
		}
	}
}

func (s *Server) handleEvent(event *ccordiumv1.ListenEventResponse) error {

	switch event.Type.(type) {
	case *ccordiumv1.ListenEventResponse_Failure:
		zap.L().Debug("Got failure from inside the Workspace container",
			zap.Any("failure", event.GetFailure()))
		s.setFailure(event.GetFailure())
	default:

	}

	s.eventPublisher.publish(event)

	return nil
}
