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

	"github.com/octelium/cordium/cluster/common/tests"
	wssrv "github.com/octelium/cordium/cluster/workspace/workspace"
	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/pkg/utils/ldflags"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc"
)

func TestServer(t *testing.T) {
	ctx := context.Background()

	tst, err := tests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})

	srv, err := NewServer(ctx)
	assert.Nil(t, err)

	wsSrv, err := wssrv.NewServer(ctx)
	assert.Nil(t, err)

	err = wsSrv.Run(ctx)
	assert.Nil(t, err, "%+v", err)

	assert.Equal(t, srv.octeliumGID, srv.octeliumUID)
	assert.NotEqual(t, 0, srv.octeliumUID)

	srv.setStatus(cordiumv1.Workspace_Status_STOPPING)
	assert.Equal(t, cordiumv1.Workspace_Status_STOPPING, srv.getStatus())

	err = wsSrv.Close()
	assert.Nil(t, err)

	time.Sleep(2 * time.Second)

}

func TestWaitUntilWorkspaceAgentReady(t *testing.T) {
	ctx := context.Background()

	tst, err := tests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})

	srv, err := NewServer(ctx)
	assert.Nil(t, err)

	{
		err := srv.waitUntilWorkspaceAgentReady()
		assert.NotNil(t, err)
	}

	wsSrv, err := wssrv.NewServer(ctx)
	assert.Nil(t, err)

	defer wsSrv.Close()

	err = wsSrv.Run(ctx)
	assert.Nil(t, err, "%+v", err)

	{
		err := srv.waitUntilWorkspaceAgentReady()
		assert.Nil(t, err, "%+v", err)
	}
}

func TestWaitUntilWorkspaceAgentReadyOnShutdown(t *testing.T) {

	oldTestMode := ldflags.TestMode
	t.Cleanup(func() { ldflags.TestMode = oldTestMode })
	ldflags.TestMode = "false"

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	srv := &Server{ctxMain: ctx}

	err := srv.waitUntilWorkspaceAgentReady()
	assert.NotNil(t, err)
	assert.Nil(t, srv.wsC, "the initialization must not proceed without a Workspace agent client")
}

func TestLimits(t *testing.T) {
	ctx := context.Background()

	tst, err := tests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})

	srv, err := NewServer(ctx)
	assert.Nil(t, err)

	{
		assert.Equal(t, int64(256), srv.getLimitMemoryMegabytes())
		assert.Equal(t, int64(100), srv.getLimitMillicores())
	}

	srv.initReq = &ccordiumv1.InitializeRequest{
		Workspace: &cordiumv1.Workspace{
			Status: &cordiumv1.Workspace_Status{},
		},
	}

	{
		assert.Equal(t, int64(256), srv.getLimitMemoryMegabytes())
		assert.Equal(t, int64(100), srv.getLimitMillicores())
	}

	srv.initReq.Workspace.Status.Limit = &cordiumv1.Workspace_Spec_Limit{
		Memory: &cordiumv1.Workspace_Spec_Limit_Memory{
			Megabytes: 2048,
		},
		Cpu: &cordiumv1.Workspace_Spec_Limit_CPU{
			Millicores: 2000,
		},
	}

	{
		assert.Equal(t, int64(2048), srv.getLimitMemoryMegabytes())
		assert.Equal(t, int64(2000), srv.getLimitMillicores())
	}

	srv.initReq.Workspace.Status.Limit = &cordiumv1.Workspace_Spec_Limit{
		Memory: &cordiumv1.Workspace_Spec_Limit_Memory{
			Megabytes: 1024 * 1024,
		},
		Cpu: &cordiumv1.Workspace_Spec_Limit_CPU{
			Millicores: 1000 * 1000 * 1000,
		},
	}

	{
		assert.Equal(t, int64(128*1000), srv.getLimitMemoryMegabytes())
		assert.Equal(t, int64(10000*1000), srv.getLimitMillicores())
	}
}

type tstListenStateSrv struct {
	grpc.ServerStream
	ctx    context.Context
	states []cordiumv1.Workspace_Status_State
	onSend func(st cordiumv1.Workspace_Status_State)
}

func (s *tstListenStateSrv) Context() context.Context {
	return s.ctx
}

func (s *tstListenStateSrv) Send(msg *ccordiumv1.ListenStateResponse) error {
	s.states = append(s.states, msg.State)
	s.onSend(msg.State)
	return nil
}

func TestListenState(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	srv := &Server{}
	srv.statusSubscribersMap.subscribersMap = make(map[string]*statusSubscription)
	srv.setStatus(cordiumv1.Workspace_Status_PREPARING)

	strm := &tstListenStateSrv{
		ctx: ctx,
		onSend: func(st cordiumv1.Workspace_Status_State) {
			switch st {
			case cordiumv1.Workspace_Status_PREPARING:
				srv.setStatus(cordiumv1.Workspace_Status_RUNNING)
			case cordiumv1.Workspace_Status_RUNNING:
				srv.setStatus(cordiumv1.Workspace_Status_STOPPING)
			case cordiumv1.Workspace_Status_STOPPING:
				cancel()
			}
		},
	}

	err := srv.ListenState(&ccordiumv1.ListenStateRequest{}, strm)
	assert.Nil(t, err, "%+v", err)
	assert.Equal(t, []cordiumv1.Workspace_Status_State{
		cordiumv1.Workspace_Status_PREPARING,
		cordiumv1.Workspace_Status_RUNNING,
		cordiumv1.Workspace_Status_STOPPING,
	}, strm.states)
	assert.Equal(t, 0, len(srv.statusSubscribersMap.subscribersMap))
}

func TestSetWorkspaceState(t *testing.T) {
	failure := &cordiumv1.Workspace_Status_Failure{
		Type: &cordiumv1.Workspace_Status_Failure_ImagePull_{
			ImagePull: &cordiumv1.Workspace_Status_Failure_ImagePull{},
		},
	}

	srv := &Server{}

	for _, tc := range []struct {
		state     cordiumv1.Workspace_Status_State
		isCleared bool
	}{
		{cordiumv1.Workspace_Status_PREPARING, false},
		{cordiumv1.Workspace_Status_RUNNING, true},
		{cordiumv1.Workspace_Status_STOPPING, false},
	} {
		srv.setFailure(failure)
		srv.setWorkspaceState(tc.state)
		assert.Equal(t, tc.state, srv.getStatus())
		assert.Equal(t, tc.isCleared, srv.getFailure() == nil)
	}
}
