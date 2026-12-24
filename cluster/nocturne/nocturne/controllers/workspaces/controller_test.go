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

package controller

import (
	"fmt"
	"net"
	"testing"
	"time"

	"context"

	snapshotclientfake "github.com/kubernetes-csi/external-snapshotter/client/v8/clientset/versioned/fake"
	"github.com/octelium/cordium/cluster/common/suputils"
	otests "github.com/octelium/cordium/cluster/common/tests"
	"github.com/octelium/cordium/cluster/common/wsutils"
	"github.com/octelium/cordium/cluster/supervisor/supervisor"
	wssrv "github.com/octelium/cordium/cluster/workspace/workspace"
	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/apis/main/corev1"
	"github.com/octelium/octelium/apis/main/metav1"
	"github.com/octelium/octelium/apis/rsc/rmetav1"
	"github.com/octelium/octelium/cluster/apiserver/apiserver/admin"
	"github.com/octelium/octelium/cluster/common/jwkctl"
	"github.com/octelium/octelium/cluster/common/tests/tstuser"
	"github.com/octelium/octelium/cluster/common/vutils"
	"github.com/octelium/octelium/pkg/apiutils/umetav1"
	"github.com/octelium/octelium/pkg/common/pbutils"
	"github.com/octelium/octelium/pkg/utils/utilrand"
	"github.com/stretchr/testify/assert"
	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
)

type testClient struct {
	sshClient *ssh.Client
	conn      net.Conn
}

func (c *testClient) close() error {
	if c.sshClient != nil {
		c.sshClient.Close()
	}

	if c.conn != nil {
		c.conn.Close()
	}

	return nil
}

func TestServer(t *testing.T) {

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tst, err := otests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})
	fakeC := tst.C

	wsSrv, err := wssrv.NewServer(ctx)
	assert.Nil(t, err)
	defer wsSrv.Close()

	err = wsSrv.Run(ctx)
	assert.Nil(t, err)

	wsSup, err := supervisor.NewServer(ctx)
	assert.Nil(t, err)
	defer wsSup.Close()

	err = wsSup.Run(ctx)
	assert.Nil(t, err)

	go wsSup.WaitForTerm(ctx)

	adminSrv := admin.NewServer(&admin.Opts{
		OcteliumC:  fakeC.OcteliumC,
		IsEmbedded: true,
	})

	usr, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENT)
	assert.Nil(t, err)

	regionRef := &metav1.ObjectReference{
		Name: utilrand.GetRandomStringCanonical(8),
		Uid:  vutils.UUIDv4(),
	}

	org, err := fakeC.OcteliumC.CordiumC().CreateSpace(ctx, &cordiumv1.Space{
		Metadata: &metav1.Metadata{
			Name: utilrand.GetRandomStringCanonical(8),
		},
		Spec: &cordiumv1.Space_Spec{},
		Status: &cordiumv1.Space_Status{
			Type: cordiumv1.Space_Status_ORGANIZATION,
		},
	})
	assert.Nil(t, err)

	tmpl, err := fakeC.OcteliumC.CordiumC().CreateTemplate(ctx, &cordiumv1.Template{
		Metadata: &metav1.Metadata{
			Name: utilrand.GetRandomStringCanonical(8),
		},
		Spec: &cordiumv1.Template_Spec{},
		Status: &cordiumv1.Template_Status{
			SpaceRef: umetav1.GetObjectReference(org),
			BuildInfo: &cordiumv1.Template_Status_BuildInfo{
				CurrentReadyBuildID: utilrand.GetRandomStringCanonical(8),
			},
		},
	})
	assert.Nil(t, err)

	ws := &cordiumv1.Workspace{
		Metadata: &metav1.Metadata{
			Name: wsutils.GenWorkspaceName(),
		},
		Spec: &cordiumv1.Workspace_Spec{},
		Status: &cordiumv1.Workspace_Status{
			State:       cordiumv1.Workspace_Status_INIT_REQUEST,
			UserRef:     umetav1.GetObjectReference(usr.Usr),
			SessionRef:  umetav1.GetObjectReference(usr.Session),
			RegionRef:   regionRef,
			SpaceRef:    umetav1.GetObjectReference(org),
			TemplateRef: umetav1.GetObjectReference(tmpl),
		},
	}

	ws, err = fakeC.OcteliumC.CordiumC().CreateWorkspace(ctx, ws)
	assert.Nil(t, err)

	jwkCtl, err := jwkctl.NewJWKController(ctx, fakeC.OcteliumC, nil)
	assert.Nil(t, err)

	ctl, err := NewController(ctx, ctx, fakeC.OcteliumC, fakeC.K8sC, jwkCtl, regionRef)
	assert.Nil(t, err)

	ctl.snapshotC = snapshotclientfake.NewSimpleClientset()

	err = ctl.startWorkspace(ctx, ws)
	assert.Nil(t, err, "%+v", err)

	time.Sleep(5 * time.Second)

	ws, err = fakeC.OcteliumC.CordiumC().GetWorkspace(ctx, &rmetav1.GetOptions{Uid: ws.Metadata.Uid})
	assert.Nil(t, err)
	assert.Equal(t, cordiumv1.Workspace_Status_RUNNING, ws.Status.State)

	ws.Status.State = cordiumv1.Workspace_Status_STOPPING_REQUEST
	ws, err = fakeC.OcteliumC.CordiumC().UpdateWorkspace(ctx, ws)
	assert.Nil(t, err)

	err = ctl.stopWorkspace(ctx, ws)
	assert.Nil(t, err, "%+v", err)

	time.Sleep(3 * time.Second)

	ws, err = fakeC.OcteliumC.CordiumC().GetWorkspace(ctx, &rmetav1.GetOptions{Uid: ws.Metadata.Uid})
	assert.Nil(t, err)
	assert.Equal(t, cordiumv1.Workspace_Status_STOPPED, ws.Status.State)

	err = ctl.stopWorkspace(ctx, ws)
	assert.Nil(t, err, "tt %+v", err)

}

func TestResumeWorkspace(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tst, err := otests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})
	fakeC := tst.C

	adminSrv := admin.NewServer(&admin.Opts{
		OcteliumC:  fakeC.OcteliumC,
		IsEmbedded: true,
	})

	usr, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENT)
	assert.Nil(t, err)

	regionRef := &metav1.ObjectReference{
		Name: utilrand.GetRandomStringCanonical(8),
		Uid:  vutils.UUIDv4(),
	}

	otherRegionRef := &metav1.ObjectReference{
		Name: utilrand.GetRandomStringCanonical(8),
		Uid:  vutils.UUIDv4(),
	}

	ctl := newTestController(ctx, t, fakeC, regionRef)

	createWorkspace := func(state cordiumv1.Workspace_Status_State,
		regionRef *metav1.ObjectReference) *cordiumv1.Workspace {
		ws, err := fakeC.OcteliumC.CordiumC().CreateWorkspace(ctx, &cordiumv1.Workspace{
			Metadata: &metav1.Metadata{
				Name: wsutils.GenWorkspaceName(),
			},
			Spec: &cordiumv1.Workspace_Spec{},
			Status: &cordiumv1.Workspace_Status{
				State:      state,
				UserRef:    umetav1.GetObjectReference(usr.Usr),
				SessionRef: umetav1.GetObjectReference(usr.Session),
				RegionRef:  regionRef,
			},
		})
		assert.Nil(t, err)
		return ws
	}

	t.Run("a Workspace past the init request is resumed", func(t *testing.T) {
		ws := createWorkspace(cordiumv1.Workspace_Status_RUNNING, regionRef)

		err := ctl.ResumeWorkspace(ctx, ws)
		assert.Nil(t, err)

		wtchr := ctl.getWatcher(ws.Metadata.Uid)
		assert.NotNil(t, wtchr)
		assert.True(t, wtchr.isResumed)

		err = ctl.ResumeWorkspace(ctx, ws)
		assert.Nil(t, err)
		assert.Equal(t, wtchr, ctl.getWatcher(ws.Metadata.Uid))

		err = wtchr.detach()
		assert.Nil(t, err)
		assert.Nil(t, ctl.getWatcher(ws.Metadata.Uid))
	})

	t.Run("a stopped Workspace is not resumed", func(t *testing.T) {
		ws := createWorkspace(cordiumv1.Workspace_Status_STOPPED, regionRef)

		err := ctl.ResumeWorkspace(ctx, ws)
		assert.Nil(t, err)
		assert.Nil(t, ctl.getWatcher(ws.Metadata.Uid))
	})

	t.Run("an init request Workspace is not resumed", func(t *testing.T) {
		ws := createWorkspace(cordiumv1.Workspace_Status_INIT_REQUEST, regionRef)

		err := ctl.ResumeWorkspace(ctx, ws)
		assert.Nil(t, err)
		assert.Nil(t, ctl.getWatcher(ws.Metadata.Uid))
	})

	t.Run("a Workspace in another Region is not resumed", func(t *testing.T) {
		ws := createWorkspace(cordiumv1.Workspace_Status_RUNNING, otherRegionRef)

		err := ctl.ResumeWorkspace(ctx, ws)
		assert.Nil(t, err)
		assert.Nil(t, ctl.getWatcher(ws.Metadata.Uid))
	})

	t.Run("a stale Workspace is resumed by onAdd", func(t *testing.T) {
		ws := createWorkspace(cordiumv1.Workspace_Status_PREPARING, regionRef)
		ws.Metadata.CreatedAt = pbutils.Timestamp(time.Now().Add(-1 * time.Hour))

		err := ctl.OnAdd(ctx, ws)
		assert.Nil(t, err)

		wtchr := ctl.getWatcher(ws.Metadata.Uid)
		assert.NotNil(t, wtchr)

		err = wtchr.detach()
		assert.Nil(t, err)
	})

	ctl.WaitUntilAllWatchersClosed()
}

func startTestSupervisor(t *testing.T, srv ccordiumv1.WorkspaceSupervisorServiceServer) {
	lis, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", suputils.GetWorkspaceSupPort()))
	assert.Nil(t, err)

	grpcSrv := grpc.NewServer()
	ccordiumv1.RegisterWorkspaceSupervisorServiceServer(grpcSrv, srv)
	go grpcSrv.Serve(lis)
	t.Cleanup(grpcSrv.Stop)
}

func TestStopWorkspaceStaleObject(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tst, err := otests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})
	fakeC := tst.C

	startTestSupervisor(t, &ccordiumv1.UnimplementedWorkspaceSupervisorServiceServer{})

	regionRef := &metav1.ObjectReference{
		Name: utilrand.GetRandomStringCanonical(8),
		Uid:  vutils.UUIDv4(),
	}

	ctl := newTestController(ctx, t, fakeC, regionRef)

	createWorkspace := func() *cordiumv1.Workspace {
		ws, err := fakeC.OcteliumC.CordiumC().CreateWorkspace(ctx, &cordiumv1.Workspace{
			Metadata: &metav1.Metadata{
				Name: wsutils.GenWorkspaceName(),
			},
			Spec: &cordiumv1.Workspace_Spec{},
			Status: &cordiumv1.Workspace_Status{
				State:             cordiumv1.Workspace_Status_STOPPING_REQUEST,
				CurrentStateSetAt: pbutils.Timestamp(time.Now().Add(-time.Hour)),
				RegionRef:         regionRef,
				Hostname:          "ws.example.com",
				Run: &cordiumv1.Workspace_Status_Run{
					Id: utilrand.GetRandomStringCanonical(8),
				},
			},
		})
		assert.Nil(t, err)
		return ws
	}

	t.Run("a concurrently changed Workspace is stopped", func(t *testing.T) {
		ws := createWorkspace()
		evt := pbutils.Clone(ws).(*cordiumv1.Workspace)

		ws.Status.LastActivityAt = pbutils.Now()
		_, err := fakeC.OcteliumC.CordiumC().UpdateWorkspace(ctx, ws)
		assert.Nil(t, err)

		evtOrig := pbutils.Clone(evt).(*cordiumv1.Workspace)
		err = ctl.stopWorkspace(ctx, evt)
		assert.Nil(t, err, "%+v", err)
		assert.True(t, pbutils.IsEqual(evtOrig, evt))

		cur, err := fakeC.OcteliumC.CordiumC().GetWorkspace(ctx, &rmetav1.GetOptions{Uid: ws.Metadata.Uid})
		assert.Nil(t, err)
		assert.Equal(t, cordiumv1.Workspace_Status_STOPPED, cur.Status.State)
		assert.Equal(t, cordiumv1.Workspace_Status_STOPPING_REQUEST, cur.Status.LastState)
		assert.Nil(t, cur.Status.RegionRef)
		assert.Equal(t, regionRef.Uid, cur.Status.LastRegionRef.Uid)
		assert.Empty(t, cur.Status.Hostname)
		assert.True(t, cur.Status.LastStoppedAt.IsValid())
		assert.True(t, pbutils.IsEqual(cur.Status.LastStoppedAt, cur.Status.CurrentStateSetAt))
		assert.True(t, pbutils.IsEqual(cur.Status.LastStoppedAt, cur.Status.Run.StoppedAt))
		assert.True(t, pbutils.IsEqual(evt.Status.CurrentStateSetAt, cur.Status.LastStateSetAt))
	})

	t.Run("a newer run is not stopped", func(t *testing.T) {
		ws := createWorkspace()
		evt := pbutils.Clone(ws).(*cordiumv1.Workspace)

		ws.Status.State = cordiumv1.Workspace_Status_INIT_REQUEST
		ws.Status.Run = &cordiumv1.Workspace_Status_Run{
			Id: utilrand.GetRandomStringCanonical(8),
		}
		ws, err := fakeC.OcteliumC.CordiumC().UpdateWorkspace(ctx, ws)
		assert.Nil(t, err)

		wtchr, err := ctl.setWatcher(ws, false)
		assert.Nil(t, err)

		err = ctl.stopWorkspace(ctx, evt)
		assert.Nil(t, err, "%+v", err)
		assert.Equal(t, wtchr, ctl.getWatcher(ws.Metadata.Uid))

		time.Sleep(1 * time.Second)

		cur, err := fakeC.OcteliumC.CordiumC().GetWorkspace(ctx, &rmetav1.GetOptions{Uid: ws.Metadata.Uid})
		assert.Nil(t, err)
		assert.Equal(t, ws.Metadata.ResourceVersion, cur.Metadata.ResourceVersion)

		err = wtchr.detach()
		assert.Nil(t, err)
	})

	ctl.WaitUntilAllWatchersClosed()
}
