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
	"fmt"
	"net"
	"path"
	"sync/atomic"
	"testing"
	"time"

	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/pkg/common/pbutils"
	"github.com/octelium/octelium/pkg/utils/ldflags"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health/grpc_health_v1"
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

type tstAgent struct {
	ccordiumv1.UnimplementedWorkspaceServiceServer
	grpc_health_v1.UnimplementedHealthServer

	checkFn    func(ctx context.Context)
	shutdownFn func(ctx context.Context)
	shutdowns  atomic.Int32
}

func (a *tstAgent) Check(ctx context.Context, req *grpc_health_v1.HealthCheckRequest) (*grpc_health_v1.HealthCheckResponse, error) {
	if a.checkFn != nil {
		a.checkFn(ctx)
	}
	return &grpc_health_v1.HealthCheckResponse{
		Status: grpc_health_v1.HealthCheckResponse_SERVING,
	}, nil
}

func (a *tstAgent) Shutdown(ctx context.Context, req *ccordiumv1.ShutdownRequest) (*ccordiumv1.ShutdownResponse, error) {
	a.shutdowns.Add(1)
	if a.shutdownFn != nil {
		a.shutdownFn(ctx)
	}
	return &ccordiumv1.ShutdownResponse{}, nil
}

func setTestAgent(t *testing.T, srv *Server, agent *tstAgent) {
	sockPath := path.Join(t.TempDir(), "workspace.sock")
	lis, err := net.Listen("unix", sockPath)
	assert.Nil(t, err)

	grpcSrv := grpc.NewServer()
	ccordiumv1.RegisterWorkspaceServiceServer(grpcSrv, agent)
	grpc_health_v1.RegisterHealthServer(grpcSrv, agent)
	go grpcSrv.Serve(lis)
	t.Cleanup(grpcSrv.Stop)

	conn, err := grpc.NewClient(fmt.Sprintf("unix://%s", sockPath),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	assert.Nil(t, err)
	t.Cleanup(func() {
		conn.Close()
	})

	srv.wsC = ccordiumv1.NewWorkspaceServiceClient(conn)
	srv.healthCheckC = grpc_health_v1.NewHealthClient(conn)
	srv.isInitializeRequested = true
	close(srv.initializeDoneCh)
}

func TestShutdownAgent(t *testing.T) {
	waitCtx := func(ctx context.Context) {
		<-ctx.Done()
	}

	t.Run("the agent is shut down before the Workspace is stopped", func(t *testing.T) {
		srv := newTestShutdownServer(t)
		srv.setWorkspaceState(cordiumv1.Workspace_Status_RUNNING)

		var isDone atomic.Bool
		agent := &tstAgent{
			shutdownFn: func(ctx context.Context) {
				time.Sleep(500 * time.Millisecond)
				assert.Equal(t, cordiumv1.Workspace_Status_STOPPING, srv.getStatus())
				isDone.Store(true)
			},
		}
		setTestAgent(t, srv, agent)

		err := srv.doShutdown()
		assert.Nil(t, err)
		assert.True(t, isDone.Load())
		assert.Equal(t, int32(1), agent.shutdowns.Load())
		assert.Equal(t, cordiumv1.Workspace_Status_STOPPED, srv.getStatus())
	})

	t.Run("an unresponsive agent does not block the shutdown", func(t *testing.T) {
		srv := newTestShutdownServer(t)
		agent := &tstAgent{
			checkFn:    waitCtx,
			shutdownFn: waitCtx,
		}
		setTestAgent(t, srv, agent)

		startedAt := time.Now()
		err := srv.doShutdown()
		assert.Nil(t, err)
		assert.Equal(t, int32(0), agent.shutdowns.Load())
		assert.Equal(t, cordiumv1.Workspace_Status_STOPPED, srv.getStatus())
		assert.Less(t, time.Since(startedAt), 10*time.Second)
	})

	t.Run("the agent is not awaited for long once the pod is terminated", func(t *testing.T) {
		srv := newTestShutdownServer(t)
		srv.agentShutdownTermTimeout = 500 * time.Millisecond

		ctxTerm, cancel := context.WithCancel(context.Background())
		defer cancel()
		srv.ctxTerm = ctxTerm

		agent := &tstAgent{
			shutdownFn: func(ctx context.Context) {
				time.Sleep(200 * time.Millisecond)
				cancel()
				waitCtx(ctx)
			},
		}
		setTestAgent(t, srv, agent)

		startedAt := time.Now()
		err := srv.doShutdown()
		assert.Nil(t, err)
		assert.Equal(t, int32(1), agent.shutdowns.Load())
		assert.Equal(t, cordiumv1.Workspace_Status_STOPPED, srv.getStatus())
		assert.Greater(t, time.Since(startedAt), 600*time.Millisecond)
		assert.Less(t, time.Since(startedAt), 10*time.Second)
	})
}
