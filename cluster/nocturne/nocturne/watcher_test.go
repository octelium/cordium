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

package nocturne

import (
	"fmt"
	"testing"
	"time"

	"context"

	workspacecommon "github.com/octelium/cordium/cluster/common"
	otests "github.com/octelium/cordium/cluster/common/tests"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/apis/main/corev1"
	"github.com/octelium/octelium/apis/main/metav1"
	"github.com/octelium/octelium/apis/rsc/rmetav1"
	"github.com/octelium/octelium/cluster/apiserver/apiserver/admin"
	"github.com/octelium/octelium/cluster/common/tests/tstuser"
	"github.com/octelium/octelium/cluster/common/vutils"
	"github.com/octelium/octelium/pkg/apiutils/umetav1"
	"github.com/octelium/octelium/pkg/common/pbutils"
	"github.com/octelium/octelium/pkg/grpcerr"
	"github.com/octelium/octelium/pkg/utils/utilrand"
	"github.com/stretchr/testify/assert"
	k8scorev1 "k8s.io/api/core/v1"
	k8serr "k8s.io/apimachinery/pkg/api/errors"
	k8smetav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestServer(t *testing.T) {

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

	usr, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENTLESS)
	assert.Nil(t, err)

	regionRef := &metav1.ObjectReference{
		Name: utilrand.GetRandomStringCanonical(8),
		Uid:  vutils.UUIDv4(),
	}

	ws := &cordiumv1.Workspace{
		Metadata: &metav1.Metadata{
			Name: fmt.Sprintf("%s-%s", usr.Usr.Metadata.Name, utilrand.GetRandomStringCanonical(6)),
		},
		Spec: &cordiumv1.Workspace_Spec{},
		Status: &cordiumv1.Workspace_Status{
			UserRef:   umetav1.GetObjectReference(usr.Usr),
			State:     cordiumv1.Workspace_Status_RUNNING,
			RegionRef: regionRef,
		},
	}

	ws, err = fakeC.OcteliumC.CordiumC().CreateWorkspace(ctx, ws)
	assert.Nil(t, err)

	watcher := newWatcher(fakeC.OcteliumC, fakeC.K8sC, regionRef, nil)

	cc, err := fakeC.OcteliumC.CordiumV1Utils().GetClusterConfig(ctx)
	assert.Nil(t, err)

	err = watcher.doHandleInactiveRunning(ctx, ws, cc, 0)
	assert.Nil(t, err)

	ws1, err := fakeC.OcteliumC.CordiumC().GetWorkspace(ctx, &rmetav1.GetOptions{Uid: ws.Metadata.Uid})
	assert.Nil(t, err)
	assert.Equal(t, ws.Metadata.ResourceVersion, ws1.Metadata.ResourceVersion)

	ws1.Status.LastActivityAt = pbutils.Timestamp(time.Now().Add(-6 * time.Hour))

	ws1, err = fakeC.OcteliumC.CordiumC().UpdateWorkspace(ctx, ws1)
	assert.Nil(t, err)

	err = watcher.doHandleInactiveRunning(ctx, ws1, cc, 4*time.Hour)
	assert.Nil(t, err)

	ws2, err := fakeC.OcteliumC.CordiumC().GetWorkspace(ctx, &rmetav1.GetOptions{Uid: ws.Metadata.Uid})
	assert.Nil(t, err)

	assert.NotEqual(t, ws2.Metadata.ResourceVersion, ws1.Metadata.ResourceVersion)

	assert.Equal(t, cordiumv1.Workspace_Status_STOPPING_REQUEST, ws2.Status.State)
}

func TestStalledState(t *testing.T) {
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

	regionRef := &metav1.ObjectReference{
		Name: utilrand.GetRandomStringCanonical(8),
		Uid:  vutils.UUIDv4(),
	}

	watcher := newWatcher(fakeC.OcteliumC, fakeC.K8sC, regionRef, nil)

	cc, err := fakeC.OcteliumC.CordiumV1Utils().GetClusterConfig(ctx)
	assert.Nil(t, err)

	for _, tt := range []struct {
		name           string
		state          cordiumv1.Workspace_Status_State
		since          time.Duration
		stoppingReason cordiumv1.Workspace_Status_StoppingReason

		startedSince time.Duration

		isChanged bool
		isStopped bool

		expectedStoppingReason cordiumv1.Workspace_Status_StoppingReason
	}{
		{
			name:                   "a stale init request is stopped",
			state:                  cordiumv1.Workspace_Status_INIT_REQUEST,
			since:                  6 * time.Minute,
			isStopped:              true,
			expectedStoppingReason: cordiumv1.Workspace_Status_STOPPING_REASON_ERROR,
		},
		{
			name:         "a stale init request is retained after a restart",
			state:        cordiumv1.Workspace_Status_INIT_REQUEST,
			since:        6 * time.Minute,
			startedSince: 1 * time.Minute,
		},
		{
			name:                   "a stale init request is stopped long after a restart",
			state:                  cordiumv1.Workspace_Status_INIT_REQUEST,
			since:                  60 * time.Minute,
			startedSince:           6 * time.Minute,
			isStopped:              true,
			expectedStoppingReason: cordiumv1.Workspace_Status_STOPPING_REASON_ERROR,
		},
		{
			name:                   "a stale stopping request is stopped",
			state:                  cordiumv1.Workspace_Status_STOPPING_REQUEST,
			since:                  121 * time.Minute,
			stoppingReason:         cordiumv1.Workspace_Status_STOPPING_REASON_API,
			isStopped:              true,
			expectedStoppingReason: cordiumv1.Workspace_Status_STOPPING_REASON_API,
		},
		{
			name:  "a recent init request is retained",
			state: cordiumv1.Workspace_Status_INIT_REQUEST,
			since: 1 * time.Minute,
		},
		{
			name:      "a Workspace that changed in the meantime is retained",
			state:     cordiumv1.Workspace_Status_INIT_REQUEST,
			since:     6 * time.Minute,
			isChanged: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			usr, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENT)
			assert.Nil(t, err)

			ws, err := fakeC.OcteliumC.CordiumC().CreateWorkspace(ctx, &cordiumv1.Workspace{
				Metadata: &metav1.Metadata{
					Name: fmt.Sprintf("ws-%s", utilrand.GetRandomStringCanonical(6)),
				},
				Spec: &cordiumv1.Workspace_Spec{
					IsEphemeral: true,
				},
				Status: &cordiumv1.Workspace_Status{
					UserRef:           umetav1.GetObjectReference(usr.Usr),
					SessionRef:        umetav1.GetObjectReference(usr.Session),
					State:             tt.state,
					CurrentStateSetAt: pbutils.Timestamp(time.Now().Add(-tt.since)),
					StoppingReason:    tt.stoppingReason,
					RegionRef:         regionRef,
					Hostname:          "ws.example.com",
					Run: &cordiumv1.Workspace_Status_Run{
						Id: utilrand.GetRandomStringCanonical(6),
					},
				},
			})
			assert.Nil(t, err)

			_, err = fakeC.K8sC.CoreV1().PersistentVolumeClaims(workspacecommon.K8sNS).Create(ctx,
				&k8scorev1.PersistentVolumeClaim{
					ObjectMeta: k8smetav1.ObjectMeta{
						Name: fmt.Sprintf("ws-%s", ws.Metadata.Uid),
					},
				}, k8smetav1.CreateOptions{})
			assert.Nil(t, err)

			if tt.isChanged {
				cur := pbutils.Clone(ws).(*cordiumv1.Workspace)
				cur.Status.State = cordiumv1.Workspace_Status_INITIALIZING
				_, err = fakeC.OcteliumC.CordiumC().UpdateWorkspace(ctx, cur)
				assert.Nil(t, err)
			}

			watcher.startedAt = time.Time{}
			if tt.startedSince > 0 {
				watcher.startedAt = time.Now().Add(-tt.startedSince)
			}

			err = watcher.doHandleStalledState(ctx, ws, cc)
			assert.Nil(t, err, "%+v", err)

			cur, err := fakeC.OcteliumC.CordiumC().GetWorkspace(ctx, &rmetav1.GetOptions{Uid: ws.Metadata.Uid})
			assert.Nil(t, err)

			_, pvcErr := fakeC.K8sC.CoreV1().PersistentVolumeClaims(workspacecommon.K8sNS).Get(ctx,
				fmt.Sprintf("ws-%s", ws.Metadata.Uid), k8smetav1.GetOptions{})

			_, sessErr := fakeC.OcteliumC.CoreC().GetSession(ctx, &rmetav1.GetOptions{Uid: usr.Session.Metadata.Uid})

			if !tt.isStopped {
				assert.NotEqual(t, cordiumv1.Workspace_Status_STOPPED, cur.Status.State)
				assert.NotNil(t, cur.Status.SessionRef)
				assert.Nil(t, cur.Status.Failure)
				assert.Nil(t, sessErr)
				assert.Nil(t, pvcErr)
				return
			}

			assert.Equal(t, cordiumv1.Workspace_Status_STOPPED, cur.Status.State)
			assert.Equal(t, tt.state, cur.Status.LastState)
			assert.Equal(t, tt.expectedStoppingReason, cur.Status.StoppingReason)
			assert.Nil(t, cur.Status.RegionRef)
			assert.Equal(t, regionRef.Uid, cur.Status.LastRegionRef.GetUid())
			assert.Nil(t, cur.Status.SessionRef)
			assert.Empty(t, cur.Status.Hostname)
			assert.True(t, cur.Status.LastStoppedAt.IsValid())
			assert.True(t, cur.Status.Run.StoppedAt.IsValid())
			assert.True(t, pbutils.IsEqual(cur.Status.Failure, cur.Status.Run.Failure))
			if tt.state == cordiumv1.Workspace_Status_INIT_REQUEST {
				assert.NotNil(t, cur.Status.Failure.GetStartupTimeoutExceeded())
			} else {
				assert.NotNil(t, cur.Status.Failure.GetStoppageTimeoutExceeded())
			}
			assert.NotNil(t, sessErr)
			assert.True(t, grpcerr.IsNotFound(sessErr))
			assert.True(t, k8serr.IsNotFound(pvcErr))
		})
	}
}

func TestMaxActiveDuration(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tst, err := otests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})
	fakeC := tst.C

	regionRef := &metav1.ObjectReference{
		Name: utilrand.GetRandomStringCanonical(8),
		Uid:  vutils.UUIDv4(),
	}

	watcher := newWatcher(fakeC.OcteliumC, fakeC.K8sC, regionRef, nil)

	hours := func(arg uint32) *metav1.Duration {
		return &metav1.Duration{
			Type: &metav1.Duration_Hours{
				Hours: arg,
			},
		}
	}

	for _, tt := range []struct {
		name        string
		maxDuration *metav1.Duration
		runningFor  time.Duration
		isBuild     bool
		isStopped   bool
	}{
		{name: "exceeded", maxDuration: hours(4), runningFor: 5 * time.Hour, isStopped: true},
		{name: "not exceeded", maxDuration: hours(4), runningFor: 3 * time.Hour},
		{name: "unset", runningFor: 100 * time.Hour},
		{name: "zero", maxDuration: hours(0), runningFor: 5 * time.Hour},
		{name: "a build", maxDuration: hours(4), runningFor: 5 * time.Hour, isBuild: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ws, err := fakeC.OcteliumC.CordiumC().CreateWorkspace(ctx, &cordiumv1.Workspace{
				Metadata: &metav1.Metadata{
					Name: fmt.Sprintf("ws-%s", utilrand.GetRandomStringCanonical(6)),
				},
				Spec: &cordiumv1.Workspace_Spec{
					Runtime: &cordiumv1.Workspace_Spec_Runtime{
						Timeout: &cordiumv1.Workspace_Spec_Runtime_Timeout{
							Mode: cordiumv1.Workspace_Spec_Runtime_Timeout_DISABLED,
						},
					},
				},
				Status: &cordiumv1.Workspace_Status{
					State:             cordiumv1.Workspace_Status_RUNNING,
					CurrentStateSetAt: pbutils.Timestamp(time.Now().Add(-tt.runningFor)),
					LastRunningAt:     pbutils.Timestamp(time.Now().Add(-tt.runningFor)),
					LastActivityAt:    pbutils.Now(),
					RegionRef:         regionRef,
					IsBuild:           tt.isBuild,
				},
			})
			assert.Nil(t, err)

			err = watcher.doHandleStalledState(ctx, ws, &cordiumv1.ClusterConfig{
				Spec: &cordiumv1.ClusterConfig_Spec{
					Workspace: &cordiumv1.ClusterConfig_Spec_Workspace{
						Timeout: &cordiumv1.ClusterConfig_Spec_Workspace_Timeout{
							MaxActiveDuration: tt.maxDuration,
							AllowNoTimeout:    true,
						},
					},
				},
			})
			assert.Nil(t, err, "%+v", err)

			cur, err := fakeC.OcteliumC.CordiumC().GetWorkspace(ctx, &rmetav1.GetOptions{Uid: ws.Metadata.Uid})
			assert.Nil(t, err)
			if tt.isStopped {
				assert.Equal(t, cordiumv1.Workspace_Status_STOPPING_REQUEST, cur.Status.State)
				assert.Equal(t, cordiumv1.Workspace_Status_STOPPING_REASON_CLUSTER, cur.Status.StoppingReason)
			} else {
				assert.Equal(t, cordiumv1.Workspace_Status_RUNNING, cur.Status.State)
			}
		})
	}
}
