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
	"context"
	"fmt"
	"net"
	"path"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/pkg/common/pbutils"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func newTestLogEvent(idx int, size int) *ccordiumv1.ListenEventResponse {
	data := make([]byte, max(size, 8))
	copy(data, fmt.Sprintf("%08d", idx))
	return &ccordiumv1.ListenEventResponse{
		Type: &ccordiumv1.ListenEventResponse_ListenLogResponse{
			ListenLogResponse: &cordiumv1.ListenLogResponse{
				Type: cordiumv1.ListenLogResponse_TYPE_TASK,
				Mode: cordiumv1.ListenLogResponse_MODE_STDOUT,
				Data: data,
			},
		},
	}
}

func newTestFailureEvent(name string) *ccordiumv1.ListenEventResponse {
	return &ccordiumv1.ListenEventResponse{
		Type: &ccordiumv1.ListenEventResponse_Failure{
			Failure: &cordiumv1.Workspace_Status_Failure{
				Type: &cordiumv1.Workspace_Status_Failure_Task_{
					Task: &cordiumv1.Workspace_Status_Failure_Task{
						Name:     name,
						ExitCode: 1,
					},
				},
			},
		},
	}
}

func getTestEventIdx(t *testing.T, event *ccordiumv1.ListenEventResponse) int {
	ret, err := strconv.Atoi(string(event.GetListenLogResponse().GetData()[:8]))
	assert.Nil(t, err)
	return ret
}

func fillTestSubscription(p *eventPublisher, sub *eventSubscription) {
	for i := len(sub.resp); i < cap(sub.resp); i++ {
		p.publish(newTestLogEvent(i, 8))
	}
}

func getTestSubscriptionLen(p *eventPublisher) int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return len(p.subMap)
}

func doWithTimeout(fn func(), timeout time.Duration) bool {
	doneCh := make(chan struct{})
	go func() {
		fn()
		close(doneCh)
	}()

	select {
	case <-doneCh:
		return true
	case <-time.After(timeout):
		return false
	}
}

func TestEventPublisher(t *testing.T) {
	p := newEventPublisher()

	sub1 := p.subscribe()
	sub2 := p.subscribe()
	assert.Equal(t, 2, getTestSubscriptionLen(p))

	for i := range 10 {
		p.publish(newTestLogEvent(i, 8))
	}

	for _, sub := range []*eventSubscription{sub1, sub2} {
		assert.Equal(t, 10, len(sub.resp))
		for i := range 10 {
			assert.Equal(t, i, getTestEventIdx(t, <-sub.resp))
		}
	}

	p.unsubscribe(sub1.id)
	assert.Equal(t, 1, getTestSubscriptionLen(p))

	p.unsubscribe(sub1.id)
	p.unsubscribe("does-not-exist")
	assert.Equal(t, 1, getTestSubscriptionLen(p))

	p.publish(newTestLogEvent(10, 8))
	assert.Equal(t, 0, len(sub1.resp))
	assert.Equal(t, 1, len(sub2.resp))
	assert.Equal(t, 10, getTestEventIdx(t, <-sub2.resp))

	p.unsubscribe(sub2.id)
	assert.Equal(t, 0, getTestSubscriptionLen(p))

	p.publish(newTestLogEvent(11, 8))
}

func TestEventPublisherUnsubscribeReleasesBlockedPublish(t *testing.T) {
	p := newEventPublisher()
	p.sendTimeout = time.Hour

	sub := p.subscribe()
	fillTestSubscription(p, sub)

	publishDoneCh := make(chan struct{})
	go func() {
		p.publish(newTestLogEvent(cap(sub.resp), 8))
		close(publishDoneCh)
	}()

	select {
	case <-publishDoneCh:
		t.Fatal("publish to a full subscription returned before the timeout")
	case <-time.After(100 * time.Millisecond):
	}

	assert.True(t, doWithTimeout(func() {
		p.unsubscribe(sub.id)
	}, 5*time.Second))

	select {
	case <-publishDoneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("publish was not released by unsubscribe")
	}

	assert.Equal(t, 0, getTestSubscriptionLen(p))

	assert.True(t, doWithTimeout(func() {
		sub := p.subscribe()
		p.publish(newTestLogEvent(0, 8))
		p.unsubscribe(sub.id)
	}, 5*time.Second))
}

func TestEventPublisherStalledSubscriber(t *testing.T) {
	p := newEventPublisher()
	p.sendTimeout = 200 * time.Millisecond

	stalled := p.subscribe()
	healthy := p.subscribe()

	total := 2*cap(stalled.resp) + 100

	var received []int
	receivedDoneCh := make(chan struct{})
	go func() {
		defer close(receivedDoneCh)
		for len(received) < total {
			select {
			case event := <-healthy.resp:
				received = append(received, getTestEventIdx(t, event))
			case <-time.After(10 * time.Second):
				return
			}
		}
	}()

	startedAt := time.Now()
	for i := range total {
		p.publish(newTestLogEvent(i, 8))
	}
	assert.Less(t, time.Since(startedAt), 5*time.Second)

	<-receivedDoneCh
	assert.Equal(t, total, len(received))
	for i := range received {
		assert.Equal(t, i, received[i])
	}

	assert.True(t, stalled.isLagging.Load())
	assert.False(t, healthy.isLagging.Load())
	assert.Equal(t, uint64(total-cap(stalled.resp)), stalled.droppedN.Load())
	assert.Equal(t, uint64(0), healthy.droppedN.Load())
	assert.Equal(t, cap(stalled.resp), len(stalled.resp))

	assert.True(t, doWithTimeout(func() {
		p.unsubscribe(stalled.id)
	}, 5*time.Second))
	assert.Equal(t, 1, getTestSubscriptionLen(p))

	assert.True(t, doWithTimeout(func() {
		p.publish(newTestLogEvent(total, 8))
	}, 5*time.Second))
	assert.Equal(t, total, getTestEventIdx(t, <-healthy.resp))
}

func TestEventPublisherLaggingSubscriberRecovers(t *testing.T) {
	p := newEventPublisher()
	p.sendTimeout = 100 * time.Millisecond

	sub := p.subscribe()
	fillTestSubscription(p, sub)

	p.publish(newTestLogEvent(cap(sub.resp), 8))
	assert.True(t, sub.isLagging.Load())
	assert.Equal(t, uint64(1), sub.droppedN.Load())

	startedAt := time.Now()
	for i := range 100 {
		p.publish(newTestLogEvent(cap(sub.resp)+1+i, 8))
	}
	assert.Less(t, time.Since(startedAt), p.sendTimeout)
	assert.Equal(t, uint64(101), sub.droppedN.Load())

	assert.Equal(t, 0, getTestEventIdx(t, <-sub.resp))

	p.publish(newTestLogEvent(5000, 8))
	assert.False(t, sub.isLagging.Load())
	assert.Equal(t, uint64(0), sub.droppedN.Load())
	assert.Equal(t, cap(sub.resp), len(sub.resp))

	for i := 1; i < cap(sub.resp); i++ {
		assert.Equal(t, i, getTestEventIdx(t, <-sub.resp))
	}
	assert.Equal(t, 5000, getTestEventIdx(t, <-sub.resp))
	assert.Equal(t, 0, len(sub.resp))
}

func TestEventPublisherLaggingSubscriberFailure(t *testing.T) {
	p := newEventPublisher()
	p.sendTimeout = 2 * time.Second

	sub := p.subscribe()
	fillTestSubscription(p, sub)

	sub.isLagging.Store(true)

	publishDoneCh := make(chan struct{})
	go func() {
		p.publish(newTestFailureEvent("task-1"))
		close(publishDoneCh)
	}()

	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, 0, getTestEventIdx(t, <-sub.resp))

	select {
	case <-publishDoneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("failure publish did not return")
	}

	assert.False(t, sub.isLagging.Load())

	for i := 1; i < cap(sub.resp); i++ {
		assert.Equal(t, i, getTestEventIdx(t, <-sub.resp))
	}
	event := <-sub.resp
	assert.Equal(t, "task-1", event.GetFailure().GetTask().GetName())

	p.sendTimeout = 100 * time.Millisecond
	fillTestSubscription(p, sub)
	sub.isLagging.Store(true)

	startedAt := time.Now()
	p.publish(newTestFailureEvent("task-2"))
	assert.GreaterOrEqual(t, time.Since(startedAt), p.sendTimeout)
	assert.True(t, sub.isLagging.Load())
	assert.Equal(t, uint64(1), sub.droppedN.Load())
}

func TestEventPublisherConcurrent(t *testing.T) {
	p := newEventPublisher()
	p.sendTimeout = 50 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	wg := &sync.WaitGroup{}

	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ctx.Err() == nil; i++ {
				p.publish(newTestLogEvent(i, 8))
			}
		}()
	}

	for i := range 50 {
		sub := p.subscribe()
		if i%2 == 0 {
			for range 10 {
				select {
				case <-sub.resp:
				case <-time.After(time.Second):
				}
			}
		}
		assert.True(t, doWithTimeout(func() {
			p.unsubscribe(sub.id)
		}, 5*time.Second))
	}

	cancel()
	assert.True(t, doWithTimeout(wg.Wait, 5*time.Second))
	assert.Equal(t, 0, getTestSubscriptionLen(p))
}

func TestListenEvent(t *testing.T) {
	ctx := context.Background()

	srv, err := NewServer(ctx)
	assert.Nil(t, err)

	srv.eventPublisher.sendTimeout = 2 * time.Second

	sockPath := path.Join(t.TempDir(), "workspace.sock")
	lis, err := net.Listen("unix", sockPath)
	assert.Nil(t, err)

	grpcSrv := grpc.NewServer()
	ccordiumv1.RegisterWorkspaceServiceServer(grpcSrv, srv)
	go grpcSrv.Serve(lis)
	t.Cleanup(grpcSrv.Stop)

	conn, err := grpc.NewClient(fmt.Sprintf("unix://%s", sockPath),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	assert.Nil(t, err)
	t.Cleanup(func() {
		conn.Close()
	})

	c := ccordiumv1.NewWorkspaceServiceClient(conn)

	stalledCtx, stalledCancel := context.WithCancel(ctx)
	defer stalledCancel()
	_, err = c.ListenEvent(stalledCtx, &ccordiumv1.ListenEventRequest{})
	assert.Nil(t, err)

	assert.Eventually(t, func() bool {
		return getTestSubscriptionLen(srv.eventPublisher) == 1
	}, 5*time.Second, 10*time.Millisecond)

	healthyCtx, healthyCancel := context.WithCancel(ctx)
	defer healthyCancel()
	healthyStream, err := c.ListenEvent(healthyCtx, &ccordiumv1.ListenEventRequest{})
	assert.Nil(t, err)

	assert.Eventually(t, func() bool {
		return getTestSubscriptionLen(srv.eventPublisher) == 2
	}, 5*time.Second, 10*time.Millisecond)

	receivedCh := make(chan int, 10000)
	go func() {
		for {
			event, err := healthyStream.Recv()
			if err != nil {
				close(receivedCh)
				return
			}
			receivedCh <- getTestEventIdx(t, event)
		}
	}()

	total := 3000
	var maxLatency time.Duration
	for i := range total {
		startedAt := time.Now()
		srv.eventPublisher.publish(newTestLogEvent(i, 32*1024))
		maxLatency = max(maxLatency, time.Since(startedAt))
	}
	assert.Less(t, maxLatency, 10*time.Second)

	for i := range total {
		select {
		case idx := <-receivedCh:
			assert.Equal(t, i, idx)
		case <-time.After(10 * time.Second):
			t.Fatalf("healthy subscriber did not receive event %d", i)
		}
	}

	stalledCancel()

	assert.Eventually(t, func() bool {
		return getTestSubscriptionLen(srv.eventPublisher) == 1
	}, 5*time.Second, 10*time.Millisecond)

	assert.True(t, doWithTimeout(func() {
		srv.eventPublisher.publish(newTestLogEvent(total, 32*1024))
	}, 5*time.Second))

	select {
	case idx := <-receivedCh:
		assert.Equal(t, total, idx)
	case <-time.After(10 * time.Second):
		t.Fatal("healthy subscriber did not receive the event after the stalled one left")
	}

	healthyCancel()

	assert.Eventually(t, func() bool {
		return getTestSubscriptionLen(srv.eventPublisher) == 0
	}, 5*time.Second, 10*time.Millisecond)
}

func TestEventPublisherLastFailure(t *testing.T) {
	p := newEventPublisher()

	failure := &ccordiumv1.ListenEventResponse{
		Type: &ccordiumv1.ListenEventResponse_Failure{
			Failure: &cordiumv1.Workspace_Status_Failure{
				Type: &cordiumv1.Workspace_Status_Failure_Task_{
					Task: &cordiumv1.Workspace_Status_Failure_Task{
						Name:     "build",
						ExitCode: 3,
					},
				},
			},
		},
	}

	p.publish(newTestLogEvent(0, 10))
	early := p.subscribe()
	defer p.unsubscribe(early.id)
	assert.Equal(t, 0, len(early.resp))

	p.publish(failure)
	p.publish(newTestLogEvent(1, 10))
	assert.Equal(t, 2, len(early.resp))

	late := p.subscribe()
	defer p.unsubscribe(late.id)
	assert.Equal(t, 1, len(late.resp))
	assert.True(t, pbutils.IsEqual(failure, <-late.resp))
}
