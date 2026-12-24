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
	"context"
	"fmt"
	"testing"
	"time"

	snapshotclientfake "github.com/kubernetes-csi/external-snapshotter/client/v8/clientset/versioned/fake"
	otests "github.com/octelium/cordium/cluster/common/tests"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/apis/main/metav1"
	"github.com/octelium/octelium/apis/rsc/rmetav1"
	"github.com/octelium/octelium/cluster/common/vutils"
	"github.com/octelium/octelium/pkg/apiutils/umetav1"
	"github.com/octelium/octelium/pkg/common/pbutils"
	"github.com/octelium/octelium/pkg/grpcerr"
	"github.com/octelium/octelium/pkg/utils/utilrand"
	"github.com/stretchr/testify/assert"
	k8serr "k8s.io/apimachinery/pkg/api/errors"
	k8smetav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"
)

const testPrevBuildID = "prev"

func (c *snapshotTest) createBuild(ctx context.Context, t *testing.T) (*cordiumv1.Template, *cordiumv1.Workspace) {
	buildID := utilrand.GetRandomStringCanonical(8)

	tmpl, err := c.fakeC.OcteliumC.CordiumC().CreateTemplate(ctx, &cordiumv1.Template{
		Metadata: &metav1.Metadata{
			Name: utilrand.GetRandomStringCanonical(8),
		},
		Spec: &cordiumv1.Template_Spec{},
		Status: &cordiumv1.Template_Status{
			BuildInfo: &cordiumv1.Template_Status_BuildInfo{
				Builds: []*cordiumv1.Template_Status_BuildInfo_Build{
					{
						Id:    buildID,
						State: cordiumv1.Template_Status_BuildInfo_Build_STATE_RUNNING,
					},
					{
						Id:    testPrevBuildID,
						State: cordiumv1.Template_Status_BuildInfo_Build_STATE_READY,
					},
				},
				CurrentRunningBuildID: buildID,
				CurrentReadyBuildID:   testPrevBuildID,
			},
		},
	})
	assert.Nil(t, err, "%+v", err)

	ws, err := c.fakeC.OcteliumC.CordiumC().CreateWorkspace(ctx, &cordiumv1.Workspace{
		Metadata: &metav1.Metadata{
			Name: fmt.Sprintf("build-%s-%s", tmpl.Metadata.Uid, buildID),
			SystemLabels: map[string]string{
				"build-id": buildID,
			},
		},
		Spec: &cordiumv1.Workspace_Spec{},
		Status: &cordiumv1.Workspace_Status{
			State:          cordiumv1.Workspace_Status_STOPPED,
			IsBuild:        true,
			SuccessfulRuns: 1,
			LastRegionRef:  c.regionRef,
			LastStoppedAt:  pbutils.Now(),
			TemplateRef:    umetav1.GetObjectReference(tmpl),
		},
	})
	assert.Nil(t, err, "%+v", err)
	c.createPVC(ctx, t, ws)

	return tmpl, ws
}

func (c *snapshotTest) getTemplate(ctx context.Context, t *testing.T, tmpl *cordiumv1.Template) *cordiumv1.Template {
	ret, err := c.fakeC.OcteliumC.CordiumC().GetTemplate(ctx, &rmetav1.GetOptions{Uid: tmpl.Metadata.Uid})
	assert.Nil(t, err, "%+v", err)
	return ret
}

func (c *snapshotTest) hasVolumeSnapshot(ctx context.Context, t *testing.T, name string) bool {
	_, err := c.ctl.snapshotC.SnapshotV1().VolumeSnapshots(ns).Get(ctx, name, k8smetav1.GetOptions{})
	if err != nil {
		assert.True(t, k8serr.IsNotFound(err), "%+v", err)
	}
	return err == nil
}

func (c *snapshotTest) checkBuildRunning(ctx context.Context, t *testing.T,
	tmpl *cordiumv1.Template, ws *cordiumv1.Workspace) {
	info := c.getTemplate(ctx, t, tmpl).Status.BuildInfo
	assert.Equal(t, cordiumv1.Template_Status_BuildInfo_Build_STATE_RUNNING, info.Builds[0].State)
	assert.Equal(t, getBuildID(ws), info.CurrentRunningBuildID)
	assert.Equal(t, testPrevBuildID, info.CurrentReadyBuildID)
	assert.False(t, info.Builds[0].DoneAt.IsValid())
}

func (c *snapshotTest) checkBuildFailed(ctx context.Context, t *testing.T,
	tmpl *cordiumv1.Template) *cordiumv1.Workspace_Status_Failure {
	info := c.getTemplate(ctx, t, tmpl).Status.BuildInfo
	assert.Equal(t, cordiumv1.Template_Status_BuildInfo_Build_STATE_FAILED, info.Builds[0].State)
	assert.Empty(t, info.CurrentRunningBuildID)
	assert.Equal(t, testPrevBuildID, info.CurrentReadyBuildID)
	assert.True(t, info.Builds[0].DoneAt.IsValid())
	return info.Builds[0].Failure
}

func TestReconcileBuild(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tst, err := otests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})

	c := newSnapshotTest(ctx, t, tst.C)

	t.Run("a build is ready once its snapshot is ready", func(t *testing.T) {
		tmpl, ws := c.createBuild(ctx, t)
		name := getBuildSnapshotName(tmpl, getBuildID(ws))

		for range 2 {
			err := c.ctl.ReconcileBuilds(ctx)
			assert.Nil(t, err, "%+v", err)
			assert.True(t, c.hasVolumeSnapshot(ctx, t, name))
			c.checkBuildRunning(ctx, t, tmpl, ws)
		}

		c.setVolumeSnapshotReady(ctx, t, name, 0)

		err := c.ctl.ReconcileBuilds(ctx)
		assert.Nil(t, err, "%+v", err)

		cur := c.getTemplate(ctx, t, tmpl)
		assert.Equal(t, cordiumv1.Template_Status_BuildInfo_Build_STATE_READY, cur.Status.BuildInfo.Builds[0].State)
		assert.True(t, cur.Status.BuildInfo.Builds[0].DoneAt.IsValid())
		assert.Nil(t, cur.Status.BuildInfo.Builds[0].Failure)
		assert.Empty(t, cur.Status.BuildInfo.CurrentRunningBuildID)
		assert.Equal(t, getBuildID(ws), cur.Status.BuildInfo.CurrentReadyBuildID)
		assert.Equal(t, name, c.ctl.getTemplateBuildName(cur))
	})

	t.Run("a build in another Region or that is still controlled is not handled", func(t *testing.T) {
		tmpl, ws := c.createBuild(ctx, t)

		ws.Status.LastRegionRef = &metav1.ObjectReference{
			Name: utilrand.GetRandomStringCanonical(8),
			Uid:  vutils.UUIDv4(),
		}
		ws, err := c.fakeC.OcteliumC.CordiumC().UpdateWorkspace(ctx, ws)
		assert.Nil(t, err)

		err = c.ctl.ReconcileBuilds(ctx)
		assert.Nil(t, err, "%+v", err)
		assert.False(t, c.hasVolumeSnapshot(ctx, t, getBuildSnapshotName(tmpl, getBuildID(ws))))

		wtchr, err := c.ctl.setWatcher(ws, false)
		assert.Nil(t, err)
		err = c.ctl.reconcileBuild(ctx, ws)
		assert.Nil(t, err, "%+v", err)
		assert.False(t, c.hasVolumeSnapshot(ctx, t, getBuildSnapshotName(tmpl, getBuildID(ws))))
		c.checkBuildRunning(ctx, t, tmpl, ws)

		err = wtchr.detach()
		assert.Nil(t, err)
	})

	t.Run("a build that has not run is failed", func(t *testing.T) {
		tmpl, ws := c.createBuild(ctx, t)
		ws.Status.SuccessfulRuns = 0

		err := c.ctl.reconcileBuild(ctx, ws)
		assert.Nil(t, err, "%+v", err)
		assert.NotNil(t, c.checkBuildFailed(ctx, t, tmpl).GetStartupUnknown())
		assert.False(t, c.hasVolumeSnapshot(ctx, t, getBuildSnapshotName(tmpl, getBuildID(ws))))
	})

	t.Run("a stalled build is failed", func(t *testing.T) {
		tmpl, ws := c.createBuild(ctx, t)
		ws.Status.Failure = &cordiumv1.Workspace_Status_Failure{
			Type: &cordiumv1.Workspace_Status_Failure_StoppageTimeoutExceeded_{
				StoppageTimeoutExceeded: &cordiumv1.Workspace_Status_Failure_StoppageTimeoutExceeded{},
			},
		}

		err := c.ctl.reconcileBuild(ctx, ws)
		assert.Nil(t, err, "%+v", err)
		assert.True(t, pbutils.IsEqual(ws.Status.Failure, c.checkBuildFailed(ctx, t, tmpl)))
	})

	t.Run("a canceled build is failed", func(t *testing.T) {
		tmpl, ws := c.createBuild(ctx, t)
		cur := c.getTemplate(ctx, t, tmpl)
		cur.Status.BuildInfo.Builds[0].IsCanceled = true
		_, err := c.fakeC.OcteliumC.CordiumC().UpdateTemplate(ctx, cur)
		assert.Nil(t, err)

		err = c.ctl.reconcileBuild(ctx, ws)
		assert.Nil(t, err, "%+v", err)
		assert.Nil(t, c.checkBuildFailed(ctx, t, tmpl))
		assert.False(t, c.hasVolumeSnapshot(ctx, t, getBuildSnapshotName(tmpl, getBuildID(ws))))
	})

	t.Run("a snapshot that cannot be created fails the build", func(t *testing.T) {
		tmpl, ws := c.createBuild(ctx, t)

		snapshotC := snapshotclientfake.NewSimpleClientset()
		var createErr error
		snapshotC.PrependReactor("create", "volumesnapshots",
			func(action k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, createErr
			})

		ctl := newTestController(ctx, t, c.fakeC, c.regionRef)
		ctl.snapshotC = snapshotC

		createErr = k8serr.NewServiceUnavailable("unavailable")
		err := ctl.reconcileBuild(ctx, ws)
		assert.NotNil(t, err)
		c.checkBuildRunning(ctx, t, tmpl, ws)

		createErr = k8serr.NewMethodNotSupported(k8smetav1.Unversioned.WithResource("volumesnapshots").GroupResource(), "create")
		err = ctl.reconcileBuild(ctx, ws)
		assert.Nil(t, err, "%+v", err)

		failure := c.checkBuildFailed(ctx, t, tmpl)
		assert.NotNil(t, failure.GetSaveStorage())
		assert.Contains(t, failure.Message, "not supported")
	})

	t.Run("a snapshot that is not ready in time fails the build", func(t *testing.T) {
		tmpl, ws := c.createBuild(ctx, t)

		err := c.ctl.reconcileBuild(ctx, ws)
		assert.Nil(t, err, "%+v", err)
		c.checkBuildRunning(ctx, t, tmpl, ws)

		ws.Status.LastStoppedAt = pbutils.Timestamp(time.Now().Add(-snapshotCreationTimeout - time.Minute))
		err = c.ctl.reconcileBuild(ctx, ws)
		assert.Nil(t, err, "%+v", err)
		assert.NotNil(t, c.checkBuildFailed(ctx, t, tmpl).GetSaveStorage())
	})

	t.Run("a build without its storage is failed", func(t *testing.T) {
		tmpl, ws := c.createBuild(ctx, t)
		err := DeletePVC(ctx, ws, c.ctl.k8sC)
		assert.Nil(t, err)

		err = c.ctl.reconcileBuild(ctx, ws)
		assert.Nil(t, err, "%+v", err)
		assert.NotNil(t, c.checkBuildFailed(ctx, t, tmpl).GetSaveStorage())
	})

	t.Run("a build canceled while its snapshot is taken is not used", func(t *testing.T) {
		tmpl, ws := c.createBuild(ctx, t)
		name := getBuildSnapshotName(tmpl, getBuildID(ws))

		err := c.ctl.reconcileBuild(ctx, ws)
		assert.Nil(t, err, "%+v", err)
		c.setVolumeSnapshotReady(ctx, t, name, 0)

		cur := c.getTemplate(ctx, t, tmpl)
		cur.Status.BuildInfo.Builds[0].IsCanceled = true
		cur.Status.BuildInfo.Builds[0].State = cordiumv1.Template_Status_BuildInfo_Build_STATE_FAILED
		cur.Status.BuildInfo.Builds[0].DoneAt = pbutils.Now()
		cur.Status.BuildInfo.CurrentRunningBuildID = ""
		_, err = c.fakeC.OcteliumC.CordiumC().UpdateTemplate(ctx, cur)
		assert.Nil(t, err)

		err = c.ctl.setBuildReady(ctx, ws)
		assert.Nil(t, err)
		assert.Nil(t, c.checkBuildFailed(ctx, t, tmpl))

		err = c.ctl.reconcileBuild(ctx, ws)
		assert.Nil(t, err, "%+v", err)
		assert.False(t, c.hasVolumeSnapshot(ctx, t, name))
		assert.Nil(t, c.checkBuildFailed(ctx, t, tmpl))
	})
}

func TestDeleteBuildWorkspace(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tst, err := otests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})

	c := newSnapshotTest(ctx, t, tst.C)

	isDeleted := func(t *testing.T, ws *cordiumv1.Workspace) bool {
		_, wsErr := c.fakeC.OcteliumC.CordiumC().GetWorkspace(ctx, &rmetav1.GetOptions{Uid: ws.Metadata.Uid})
		_, pvcErr := c.ctl.k8sC.CoreV1().PersistentVolumeClaims(ns).
			Get(ctx, c.ctl.getPVCName(ws), k8smetav1.GetOptions{})
		assert.Equal(t, wsErr == nil, pvcErr == nil)
		if wsErr == nil {
			return false
		}
		assert.True(t, grpcerr.IsNotFound(wsErr), "%+v", wsErr)
		assert.True(t, k8serr.IsNotFound(pvcErr), "%+v", pvcErr)
		return true
	}

	reconcile := func(t *testing.T) {
		err := c.ctl.ReconcileBuilds(ctx)
		assert.Nil(t, err, "%+v", err)
	}

	t.Run("a ready build", func(t *testing.T) {
		tmpl, ws := c.createBuild(ctx, t)
		name := getBuildSnapshotName(tmpl, getBuildID(ws))

		reconcile(t)
		assert.False(t, isDeleted(t, ws))

		cur := c.getTemplate(ctx, t, tmpl)
		cur.Status.BuildInfo.Builds[0].State = cordiumv1.Template_Status_BuildInfo_Build_STATE_READY
		_, err := c.fakeC.OcteliumC.CordiumC().UpdateTemplate(ctx, cur)
		assert.Nil(t, err)

		reconcile(t)
		assert.False(t, isDeleted(t, ws))

		c.setVolumeSnapshotReady(ctx, t, name, 0)
		reconcile(t)
		assert.True(t, isDeleted(t, ws))
		assert.True(t, c.hasVolumeSnapshot(ctx, t, name))
	})

	t.Run("a failed build", func(t *testing.T) {
		tmpl, ws := c.createBuild(ctx, t)
		ws.Status.SuccessfulRuns = 0
		ws, err := c.fakeC.OcteliumC.CordiumC().UpdateWorkspace(ctx, ws)
		assert.Nil(t, err)

		reconcile(t)
		reconcile(t)
		c.checkBuildFailed(ctx, t, tmpl)
		assert.True(t, isDeleted(t, ws))
	})

	t.Run("a build of a deleted Template", func(t *testing.T) {
		tmpl, ws := c.createBuild(ctx, t)
		_, err := c.fakeC.OcteliumC.CordiumC().DeleteTemplate(ctx, &rmetav1.DeleteOptions{Uid: tmpl.Metadata.Uid})
		assert.Nil(t, err)

		reconcile(t)
		assert.True(t, isDeleted(t, ws))
	})

	t.Run("a build that is still running", func(t *testing.T) {
		_, ws := c.createBuild(ctx, t)
		ws.Status.State = cordiumv1.Workspace_Status_PREPARING
		ws, err := c.fakeC.OcteliumC.CordiumC().UpdateWorkspace(ctx, ws)
		assert.Nil(t, err)

		reconcile(t)
		assert.False(t, isDeleted(t, ws))
	})

	t.Run("a Workspace that is not a build", func(t *testing.T) {
		ws := c.createWorkspace(ctx, t)
		c.createPVC(ctx, t, ws)
		ws.Status.LastRegionRef = c.regionRef
		ws, err := c.fakeC.OcteliumC.CordiumC().UpdateWorkspace(ctx, ws)
		assert.Nil(t, err)

		reconcile(t)
		assert.False(t, isDeleted(t, ws))
	})
}
