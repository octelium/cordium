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
	"context"
	"testing"
	"time"

	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/pkg/common/pbutils"
	"github.com/octelium/octelium/pkg/utils/ldflags"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc"
)

func newTestShutdownServer(t *testing.T) *Server {
	oldTestMode := ldflags.TestMode
	t.Cleanup(func() { ldflags.TestMode = oldTestMode })
	ldflags.TestMode = "true"

	srv, err := NewServer(context.Background())
	assert.Nil(t, err)
	srv.grpcSrv = grpc.NewServer()

	return srv
}

func getStatusSubscriptionStates(sub *statusSubscription) []cordiumv1.Workspace_Status_State {
	var ret []cordiumv1.Workspace_Status_State
	for {
		select {
		case st := <-sub.statusCh:
			ret = append(ret, st)
		default:
			return ret
		}
	}
}

func TestShutdownWhileInitializing(t *testing.T) {
	ctx := context.Background()

	srv := newTestShutdownServer(t)
	srv.setStatus(cordiumv1.Workspace_Status_PULLING_IMAGE)
	srv.isInitializeRequested = true

	sub, _ := srv.subscribeStatusListener()
	defer srv.unsubscribeStatusListener(sub)

	go func() {
		defer close(srv.initializeDoneCh)
		<-srv.ctxMain.Done()
		srv.initializationCh <- errors.Errorf("ctx canceled")
		time.Sleep(500 * time.Millisecond)
		srv.setFailure(&cordiumv1.Workspace_Status_Failure{
			Type: &cordiumv1.Workspace_Status_Failure_ImagePull_{
				ImagePull: &cordiumv1.Workspace_Status_Failure_ImagePull{},
			},
		})
		srv.setStatus(cordiumv1.Workspace_Status_STARTING_RUNTIME)
	}()

	go srv.waitAndDoShutdownByAPI()

	_, err := srv.Shutdown(ctx, &ccordiumv1.ShutdownRequest{})
	assert.Nil(t, err)
	_, err = srv.ShutdownAck(ctx, &ccordiumv1.ShutdownAckRequest{})
	assert.Nil(t, err)

	startedAt := time.Now()
	err = srv.waitForTermInner(ctx)
	assert.Nil(t, err)

	assert.Equal(t, []cordiumv1.Workspace_Status_State{
		cordiumv1.Workspace_Status_STOPPING,
		cordiumv1.Workspace_Status_STOPPED,
	}, getStatusSubscriptionStates(sub))
	assert.Nil(t, srv.getFailure())
	assert.Less(t, time.Since(startedAt), 10*time.Second)
}

func TestShutdownAfterInitializationFailure(t *testing.T) {
	ctx := context.Background()

	srv := newTestShutdownServer(t)

	sub, _ := srv.subscribeStatusListener()
	defer srv.unsubscribeStatusListener(sub)

	_, err := srv.Initialize(ctx, &ccordiumv1.InitializeRequest{})
	assert.Nil(t, err)
	_, err = srv.ShutdownAck(ctx, &ccordiumv1.ShutdownAckRequest{})
	assert.Nil(t, err)

	startedAt := time.Now()
	err = srv.waitForTermInner(ctx)
	assert.Nil(t, err)

	assert.Equal(t, []cordiumv1.Workspace_Status_State{
		cordiumv1.Workspace_Status_STOPPING,
		cordiumv1.Workspace_Status_STOPPED,
	}, getStatusSubscriptionStates(sub))
	assert.NotNil(t, srv.getFailure().GetStartupUnknown())
	assert.Less(t, time.Since(startedAt), 10*time.Second)
}

func TestInitializeAfterShutdown(t *testing.T) {
	ctx := context.Background()

	srv := newTestShutdownServer(t)

	err := srv.doShutdown()
	assert.Nil(t, err)
	assert.Equal(t, cordiumv1.Workspace_Status_STOPPED, srv.getStatus())

	_, err = srv.Initialize(ctx, &ccordiumv1.InitializeRequest{})
	assert.Nil(t, err)
	assert.False(t, srv.isInitializeRequested)
	assert.Nil(t, srv.initReq)
}

func TestAgentExit(t *testing.T) {
	ctx := context.Background()

	taskFailure := &cordiumv1.Workspace_Status_Failure{
		Type: &cordiumv1.Workspace_Status_Failure_Task_{
			Task: &cordiumv1.Workspace_Status_Failure_Task{
				Name:     "build",
				ExitCode: 3,
			},
		},
	}

	doExit := func(t *testing.T, fn func(srv *Server)) *cordiumv1.Workspace_Status_Failure {
		srv := newTestShutdownServer(t)
		srv.setWorkspaceState(cordiumv1.Workspace_Status_PREPARING)

		_, err := srv.ShutdownAck(ctx, &ccordiumv1.ShutdownAckRequest{})
		assert.Nil(t, err)

		srv.wsAgentExitCh <- nil
		fn(srv)

		err = srv.waitForTermInner(ctx)
		assert.Nil(t, err)
		assert.Equal(t, cordiumv1.Workspace_Status_STOPPED, srv.getStatus())

		return srv.getFailure()
	}

	t.Run("before running", func(t *testing.T) {
		failure := doExit(t, func(srv *Server) {
			close(srv.eventLoopDoneCh)
		})
		assert.NotNil(t, failure.GetStartupUnknown())
	})

	t.Run("before running and before listening to its events", func(t *testing.T) {
		failure := doExit(t, func(srv *Server) {})
		assert.NotNil(t, failure.GetStartupUnknown())
	})

	t.Run("the failure of the agent is received after its exit", func(t *testing.T) {
		failure := doExit(t, func(srv *Server) {
			go func() {
				time.Sleep(200 * time.Millisecond)
				srv.handleEvent(&ccordiumv1.ListenEventResponse{
					Type: &ccordiumv1.ListenEventResponse_Failure{
						Failure: taskFailure,
					},
				})
				close(srv.eventLoopDoneCh)
			}()
		})
		assert.True(t, pbutils.IsEqual(taskFailure, failure))
	})

	t.Run("after running", func(t *testing.T) {
		failure := doExit(t, func(srv *Server) {
			srv.setWorkspaceState(cordiumv1.Workspace_Status_RUNNING)
			close(srv.eventLoopDoneCh)
		})
		assert.Nil(t, failure)
	})
}
