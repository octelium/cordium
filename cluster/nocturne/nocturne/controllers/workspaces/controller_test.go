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
	"sync/atomic"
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
	"github.com/octelium/octelium/pkg/grpcerr"
	"github.com/octelium/octelium/pkg/utils/utilrand"
	"github.com/stretchr/testify/assert"
	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	k8scorev1 "k8s.io/api/core/v1"
	k8serr "k8s.io/apimachinery/pkg/api/errors"
	k8smetav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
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
	var lis net.Listener
	var err error
	for range 100 {
		lis, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", suputils.GetWorkspaceSupPort()))
		if err == nil {
			break
		}
		time.Sleep(1 * time.Second)
	}
	if err != nil {
		t.Fatalf("Could not listen: %+v", err)
	}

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

func TestStartWorkspaceErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tst, err := otests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})
	fakeC := tst.C

	startTestSupervisor(t, &tstSupervisor{})

	adminSrv := admin.NewServer(&admin.Opts{
		OcteliumC:  fakeC.OcteliumC,
		IsEmbedded: true,
	})

	regionRef := &metav1.ObjectReference{
		Name: utilrand.GetRandomStringCanonical(8),
		Uid:  vutils.UUIDv4(),
	}

	createWorkspace := func(t *testing.T) (*cordiumv1.Workspace, *tstuser.User) {
		usr, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENT)
		assert.Nil(t, err)

		ws, err := fakeC.OcteliumC.CordiumC().CreateWorkspace(ctx, &cordiumv1.Workspace{
			Metadata: &metav1.Metadata{
				Name: wsutils.GenWorkspaceName(),
			},
			Spec: &cordiumv1.Workspace_Spec{},
			Status: &cordiumv1.Workspace_Status{
				State:      cordiumv1.Workspace_Status_INIT_REQUEST,
				UserRef:    umetav1.GetObjectReference(usr.Usr),
				SessionRef: umetav1.GetObjectReference(usr.Session),
				RegionRef:  regionRef,
				Run: &cordiumv1.Workspace_Status_Run{
					Id: utilrand.GetRandomStringCanonical(8),
				},
			},
		})
		assert.Nil(t, err)
		return ws, usr
	}

	getWorkspace := func(ws *cordiumv1.Workspace) *cordiumv1.Workspace {
		ret, err := fakeC.OcteliumC.CordiumC().GetWorkspace(ctx, &rmetav1.GetOptions{Uid: ws.Metadata.Uid})
		assert.Nil(t, err)
		return ret
	}

	newK8sC := func(resource string, errs ...error) *k8sfake.Clientset {
		ret := k8sfake.NewClientset()
		ret.PrependReactor("create", resource,
			func(action k8stesting.Action) (bool, runtime.Object, error) {
				if len(errs) == 0 {
					return false, nil, nil
				}
				err := errs[0]
				errs = errs[1:]
				return true, nil, err
			})
		return ret
	}

	t.Run("a permanent error stops the Workspace with a failure", func(t *testing.T) {
		for _, resource := range []string{"persistentvolumeclaims", "deployments"} {
			ws, usr := createWorkspace(t)

			ctl := newTestController(ctx, t, fakeC, regionRef)
			ctl.k8sC = newK8sC(resource, k8serr.NewForbidden(
				schema.GroupResource{Resource: resource}, ws.Metadata.Name, fmt.Errorf("exceeded quota")))

			err := ctl.OnAdd(ctx, ws)
			assert.Nil(t, err, "%+v", err)
			assert.Nil(t, ctl.getWatcher(ws.Metadata.Uid))

			cur := getWorkspace(ws)
			assert.Equal(t, cordiumv1.Workspace_Status_STOPPED, cur.Status.State)
			assert.Equal(t, cordiumv1.Workspace_Status_STOPPING_REASON_ERROR, cur.Status.StoppingReason)
			assert.NotNil(t, cur.Status.Failure.GetStartupUnknown())
			assert.Contains(t, cur.Status.Failure.GetMessage(), "exceeded quota")
			assert.True(t, pbutils.IsEqual(cur.Status.Failure, cur.Status.Run.Failure))

			_, err = fakeC.OcteliumC.CoreC().GetSession(ctx, &rmetav1.GetOptions{Uid: usr.Session.Metadata.Uid})
			assert.NotNil(t, err)
			assert.True(t, grpcerr.IsNotFound(err))

			_, err = ctl.k8sC.CoreV1().ConfigMaps(ns).Get(ctx, getK8sRscName(ws), k8smetav1.GetOptions{})
			assert.True(t, k8serr.IsNotFound(err))

			ctl.WaitUntilAllWatchersClosed()
		}
	})

	t.Run("a transient error is retried", func(t *testing.T) {
		ws, _ := createWorkspace(t)

		ctl := newTestController(ctx, t, fakeC, regionRef)
		ctl.k8sC = newK8sC("deployments",
			k8serr.NewServiceUnavailable("unavailable"), k8serr.NewServiceUnavailable("unavailable"))

		err := ctl.OnAdd(ctx, ws)
		assert.Nil(t, err, "%+v", err)

		wtchr := ctl.getWatcher(ws.Metadata.Uid)
		assert.NotNil(t, wtchr)

		cur := getWorkspace(ws)
		assert.Equal(t, cordiumv1.Workspace_Status_INIT_REQUEST, cur.Status.State)
		assert.Nil(t, cur.Status.Failure)

		_, err = ctl.k8sC.AppsV1().Deployments(ns).Get(ctx, getK8sRscName(ws), k8smetav1.GetOptions{})
		assert.Nil(t, err)

		err = wtchr.detach()
		assert.Nil(t, err)
		ctl.WaitUntilAllWatchersClosed()
	})

	t.Run("a start that is not requested anymore is not retried", func(t *testing.T) {
		ws, _ := createWorkspace(t)

		cur := pbutils.Clone(ws).(*cordiumv1.Workspace)
		cur.Status.State = cordiumv1.Workspace_Status_STOPPING_REQUEST
		_, err := fakeC.OcteliumC.CordiumC().UpdateWorkspace(ctx, cur)
		assert.Nil(t, err)

		ctl := newTestController(ctx, t, fakeC, regionRef)
		ctl.k8sC = newK8sC("deployments", k8serr.NewServiceUnavailable("unavailable"))

		err = ctl.OnAdd(ctx, ws)
		assert.Nil(t, err, "%+v", err)
		assert.Nil(t, ctl.getWatcher(ws.Metadata.Uid))
		assert.Equal(t, cordiumv1.Workspace_Status_STOPPING_REQUEST, getWorkspace(ws).Status.State)

		_, err = ctl.k8sC.CoreV1().ConfigMaps(ns).Get(ctx, getK8sRscName(ws), k8smetav1.GetOptions{})
		assert.True(t, k8serr.IsNotFound(err))
		ctl.WaitUntilAllWatchersClosed()
	})

	t.Run("a new run waits for the previous one", func(t *testing.T) {
		ws, _ := createWorkspace(t)

		ctl := newTestController(ctx, t, fakeC, regionRef)
		ctl.k8sC = newK8sC("deployments")

		prev := pbutils.Clone(ws).(*cordiumv1.Workspace)
		prev.Status.Run.Id = utilrand.GetRandomStringCanonical(8)
		prevWtchr, err := ctl.setWatcher(prev, false)
		assert.Nil(t, err)

		go func() {
			time.Sleep(500 * time.Millisecond)
			prevWtchr.detach()
		}()

		err = ctl.OnUpdate(ctx, ws, &cordiumv1.Workspace{
			Status: &cordiumv1.Workspace_Status{
				State: cordiumv1.Workspace_Status_STOPPED,
			},
		})
		assert.Nil(t, err, "%+v", err)

		wtchr := ctl.getWatcher(ws.Metadata.Uid)
		assert.NotNil(t, wtchr)
		assert.NotEqual(t, prevWtchr, wtchr)

		_, err = ctl.k8sC.AppsV1().Deployments(ns).Get(ctx, getK8sRscName(ws), k8smetav1.GetOptions{})
		assert.Nil(t, err)

		err = wtchr.detach()
		assert.Nil(t, err)
		ctl.WaitUntilAllWatchersClosed()
	})
}

type tstShutdownSupervisor struct {
	tstSupervisor
	shutdownN atomic.Int32
}

func (s *tstShutdownSupervisor) Shutdown(ctx context.Context,
	req *ccordiumv1.ShutdownRequest) (*ccordiumv1.ShutdownResponse, error) {
	s.shutdownN.Add(1)
	return &ccordiumv1.ShutdownResponse{}, nil
}

func TestRestartedController(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tst, err := otests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})
	fakeC := tst.C

	sup := &tstShutdownSupervisor{}
	startTestSupervisor(t, sup)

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

	createWorkspace := func(t *testing.T, state cordiumv1.Workspace_Status_State) *cordiumv1.Workspace {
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
				Run: &cordiumv1.Workspace_Status_Run{
					Id: utilrand.GetRandomStringCanonical(8),
				},
			},
		})
		assert.Nil(t, err)
		ws.Metadata.CreatedAt = pbutils.Timestamp(time.Now().Add(-1 * time.Hour))
		return ws
	}

	getCreatedN := func(k8sC *k8sfake.Clientset, resource string) int {
		ret := 0
		for _, action := range k8sC.Actions() {
			if action.Matches("create", resource) {
				ret++
			}
		}
		return ret
	}

	for num, name := range cordiumv1.Workspace_Status_State_name {
		state := cordiumv1.Workspace_Status_State(num)

		t.Run(name, func(t *testing.T) {
			ws := createWorkspace(t, state)
			sup.shutdownN.Store(0)

			k8sC := k8sfake.NewClientset()
			ctl := newTestController(ctx, t, fakeC, regionRef)
			ctl.k8sC = k8sC

			err := ctl.OnAdd(ctx, ws)
			assert.Nil(t, err, "%+v", err)

			wtchr := ctl.getWatcher(ws.Metadata.Uid)

			switch state {
			case cordiumv1.Workspace_Status_UNKNOWN, cordiumv1.Workspace_Status_STOPPED:
				assert.Nil(t, wtchr)
			default:
				assert.NotNil(t, wtchr)
				assert.Equal(t, state != cordiumv1.Workspace_Status_INIT_REQUEST, wtchr.isResumed)
				err = wtchr.detach()
				assert.Nil(t, err)
			}

			if state == cordiumv1.Workspace_Status_INIT_REQUEST {
				assert.Equal(t, 1, getCreatedN(k8sC, "deployments"))
				assert.Equal(t, 1, getCreatedN(k8sC, "services"))
			} else {
				assert.Equal(t, 0, getCreatedN(k8sC, "deployments"))
			}

			if state == cordiumv1.Workspace_Status_STOPPING_REQUEST {
				assert.Equal(t, int32(1), sup.shutdownN.Load())
			} else {
				assert.Equal(t, int32(0), sup.shutdownN.Load())
			}

			ctl.WaitUntilAllWatchersClosed()
		})
	}

	t.Run("the k8s resources of the same run are retained", func(t *testing.T) {
		ws := createWorkspace(t, cordiumv1.Workspace_Status_INIT_REQUEST)
		k8sC := k8sfake.NewClientset()
		for _, resource := range []string{"configmaps", "deployments"} {
			k8sC.PrependReactor("get", resource,
				func(action k8stesting.Action) (bool, runtime.Object, error) {
					return true, nil, k8serr.NewForbidden(
						schema.GroupResource{Resource: resource}, getK8sRscName(ws), fmt.Errorf("not allowed"))
				})
		}

		start := func() {
			ctl := newTestController(ctx, t, fakeC, regionRef)
			ctl.k8sC = k8sC

			err := ctl.OnAdd(ctx, ws)
			assert.Nil(t, err, "%+v", err)

			wtchr := ctl.getWatcher(ws.Metadata.Uid)
			assert.NotNil(t, wtchr)
			err = wtchr.detach()
			assert.Nil(t, err)
			ctl.WaitUntilAllWatchersClosed()
		}

		start()
		start()
		assert.Equal(t, 1, getCreatedN(k8sC, "configmaps"))
		assert.Equal(t, 1, getCreatedN(k8sC, "deployments"))

		err := k8sC.CoreV1().Services(ns).Delete(ctx, getK8sRscName(ws), k8smetav1.DeleteOptions{})
		assert.Nil(t, err)
		err = k8sC.AppsV1().Deployments(ns).Delete(ctx, getK8sRscName(ws), k8smetav1.DeleteOptions{})
		assert.Nil(t, err)

		start()
		assert.Equal(t, 2, getCreatedN(k8sC, "configmaps"))
		assert.Equal(t, 2, getCreatedN(k8sC, "deployments"))

		ws.Status.Run.Id = utilrand.GetRandomStringCanonical(8)
		err = k8sC.CoreV1().Services(ns).Delete(ctx, getK8sRscName(ws), k8smetav1.DeleteOptions{})
		assert.Nil(t, err)
		err = k8sC.AppsV1().Deployments(ns).Delete(ctx, getK8sRscName(ws), k8smetav1.DeleteOptions{})
		assert.Nil(t, err)

		start()
		assert.Equal(t, 3, getCreatedN(k8sC, "configmaps"))
		assert.Equal(t, 3, getCreatedN(k8sC, "deployments"))
	})

	t.Run("a new run is started even if the stopped state is missed", func(t *testing.T) {
		ws := createWorkspace(t, cordiumv1.Workspace_Status_INIT_REQUEST)
		old := pbutils.Clone(ws).(*cordiumv1.Workspace)
		old.Status.State = cordiumv1.Workspace_Status_RUNNING
		old.Status.Run.Id = utilrand.GetRandomStringCanonical(8)

		k8sC := k8sfake.NewClientset()
		ctl := newTestController(ctx, t, fakeC, regionRef)
		ctl.k8sC = k8sC

		err := ctl.OnUpdate(ctx, ws, ws)
		assert.Nil(t, err)
		assert.Nil(t, ctl.getWatcher(ws.Metadata.Uid))

		err = ctl.OnUpdate(ctx, ws, old)
		assert.Nil(t, err)
		assert.Equal(t, 1, getCreatedN(k8sC, "deployments"))

		wtchr := ctl.getWatcher(ws.Metadata.Uid)
		assert.NotNil(t, wtchr)
		err = wtchr.detach()
		assert.Nil(t, err)
		ctl.WaitUntilAllWatchersClosed()
	})
}

func TestEphemeralStorage(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tst, err := otests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})
	fakeC := tst.C

	startTestSupervisor(t, &tstSupervisor{})

	regionRef := &metav1.ObjectReference{
		Name: utilrand.GetRandomStringCanonical(8),
		Uid:  vutils.UUIDv4(),
	}

	ctl := newTestController(ctx, t, fakeC, regionRef)
	ctl.k8sC = k8sfake.NewClientset()

	createWorkspace := func(t *testing.T, state cordiumv1.Workspace_Status_State, isEphemeral bool) *cordiumv1.Workspace {
		ws, err := fakeC.OcteliumC.CordiumC().CreateWorkspace(ctx, &cordiumv1.Workspace{
			Metadata: &metav1.Metadata{
				Name: wsutils.GenWorkspaceName(),
			},
			Spec: &cordiumv1.Workspace_Spec{
				IsEphemeral: isEphemeral,
			},
			Status: &cordiumv1.Workspace_Status{
				State:     state,
				RegionRef: regionRef,
				Run: &cordiumv1.Workspace_Status_Run{
					Id: utilrand.GetRandomStringCanonical(8),
				},
			},
		})
		assert.Nil(t, err)
		return ws
	}

	getPVC := func(ws *cordiumv1.Workspace) (*k8scorev1.PersistentVolumeClaim, error) {
		return ctl.k8sC.CoreV1().PersistentVolumeClaims(ns).Get(ctx, ctl.getPVCName(ws), k8smetav1.GetOptions{})
	}

	createPVC := func(t *testing.T, ws *cordiumv1.Workspace, runID string) {
		_, err := ctl.k8sC.CoreV1().PersistentVolumeClaims(ns).Create(ctx, &k8scorev1.PersistentVolumeClaim{
			ObjectMeta: k8smetav1.ObjectMeta{
				Name:      ctl.getPVCName(ws),
				Namespace: ns,
				Labels: map[string]string{
					"octelium.com/workspace-run-id": runID,
					"tst":                           "previous",
				},
			},
		}, k8smetav1.CreateOptions{})
		assert.Nil(t, err)
	}

	for _, tt := range []struct {
		name        string
		isEphemeral bool
		isSameRun   bool
		isReplaced  bool
	}{
		{name: "the storage of a previous run is replaced", isEphemeral: true, isReplaced: true},
		{name: "the storage of the same run is retained", isEphemeral: true, isSameRun: true},
		{name: "the storage of a persistent Workspace is retained"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ws := createWorkspace(t, cordiumv1.Workspace_Status_INIT_REQUEST, tt.isEphemeral)
			runID := utilrand.GetRandomStringCanonical(8)
			if tt.isSameRun {
				runID = ws.Status.Run.Id
			}
			createPVC(t, ws, runID)

			err := ctl.startWorkspace(ctx, ws)
			assert.Nil(t, err, "%+v", err)

			pvc, err := getPVC(ws)
			assert.Nil(t, err)
			if tt.isReplaced {
				assert.Empty(t, pvc.Labels["tst"])
				assert.Equal(t, ws.Status.Run.Id, pvc.Labels["octelium.com/workspace-run-id"])
			} else {
				assert.Equal(t, "previous", pvc.Labels["tst"])
			}

			err = ctl.getWatcher(ws.Metadata.Uid).detach()
			assert.Nil(t, err)
		})
	}

	for _, isEphemeral := range []bool{true, false} {
		t.Run(fmt.Sprintf("stopping a Workspace with isEphemeral=%t", isEphemeral), func(t *testing.T) {
			ws := createWorkspace(t, cordiumv1.Workspace_Status_RUNNING, isEphemeral)
			createPVC(t, ws, ws.Status.Run.Id)

			wtchr, err := ctl.setWatcher(ws, false)
			assert.Nil(t, err)
			err = wtchr.waitUntilWorkspaceSupInitialized(ctx)
			assert.Nil(t, err)

			err = wtchr.handleStatus(ctx, cordiumv1.Workspace_Status_STOPPING)
			assert.Nil(t, err)
			err = wtchr.handleStatus(ctx, cordiumv1.Workspace_Status_STOPPED)
			assert.Nil(t, err)

			_, err = getPVC(ws)
			if isEphemeral {
				assert.True(t, k8serr.IsNotFound(err))
			} else {
				assert.Nil(t, err)
			}
		})
	}

	ctl.WaitUntilAllWatchersClosed()
}
