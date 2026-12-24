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
	"time"

	v1 "github.com/kubernetes-csi/external-snapshotter/client/v8/apis/volumesnapshot/v1"
	"github.com/octelium/cordium/pkg/apiutils/ucordiumv1"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/apis/rsc/rmetav1"
	"github.com/octelium/octelium/cluster/common/urscsrv"
	"github.com/octelium/octelium/pkg/common/pbutils"
	"github.com/octelium/octelium/pkg/grpcerr"
	"github.com/pkg/errors"
	"go.uber.org/zap"
	"google.golang.org/grpc/status"
	k8serr "k8s.io/apimachinery/pkg/api/errors"
	k8smetav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func (c *Controller) ReconcileBuilds(ctx context.Context) error {

	wsList, err := c.listStoppedBuildWorkspaces(ctx)
	if err != nil {
		return err
	}

	for _, ws := range wsList {
		if err := c.reconcileBuild(ctx, ws); err != nil {
			zap.L().Warn("Could not reconcile the build",
				zap.String("wsName", ws.Metadata.Name), zap.Error(err))
		}
	}

	return nil
}

func (c *Controller) listStoppedBuildWorkspaces(ctx context.Context) ([]*cordiumv1.Workspace, error) {
	var ret []*cordiumv1.Workspace
	var page uint32
	for {
		itmList, err := c.octeliumC.CordiumC().ListWorkspace(ctx, &rmetav1.ListOptions{
			Paginate:     true,
			ItemsPerPage: 500,
			Page:         page,
			Filters: []*rmetav1.ListOptions_Filter{
				urscsrv.FilterFieldBooleanTrue("status.isBuild"),
			},
		})
		if err != nil {
			return nil, err
		}

		for _, ws := range itmList.Items {
			if ws.Status.LastRegionRef.GetUid() == c.regionRef.Uid &&
				ucordiumv1.ToWorkspace(ws).IsStopped() {
				ret = append(ret, ws)
			}
		}

		if itmList.ListResponseMeta == nil || !itmList.ListResponseMeta.HasMore {
			return ret, nil
		}

		page = page + 1
	}
}

func (c *Controller) reconcileBuild(ctx context.Context, ws *cordiumv1.Workspace) error {
	if c.getWatcher(ws.Metadata.Uid) != nil {
		return nil
	}

	buildID := getBuildID(ws)
	if buildID == "" || ws.Status.TemplateRef == nil {
		return c.deleteBuildWorkspace(ctx, ws)
	}

	tmpl, err := c.octeliumC.CordiumC().GetTemplate(ctx, &rmetav1.GetOptions{
		Uid: ws.Status.TemplateRef.Uid,
	})
	if err != nil {
		if grpcerr.IsNotFound(err) {
			return c.deleteBuildWorkspace(ctx, ws)
		}
		return err
	}

	k8sSnapshotName := getBuildSnapshotName(tmpl, buildID)

	bld := getTemplateBuild(tmpl, buildID)
	switch {
	case bld == nil:
		return c.deleteBuildWorkspace(ctx, ws)
	case bld.State == cordiumv1.Template_Status_BuildInfo_Build_STATE_READY:
		k8sSnapshot, err := c.snapshotC.SnapshotV1().VolumeSnapshots(ns).
			Get(ctx, k8sSnapshotName, k8smetav1.GetOptions{})
		if err != nil && !k8serr.IsNotFound(err) {
			return err
		}

		if err == nil && !isVolumeSnapshotReady(k8sSnapshot) && !isBuildSnapshotTimedOut(ws) {
			return nil
		}

		return c.deleteBuildWorkspace(ctx, ws)
	case bld.State == cordiumv1.Template_Status_BuildInfo_Build_STATE_FAILED:
		if err := c.snapshotC.SnapshotV1().VolumeSnapshots(ns).
			Delete(ctx, k8sSnapshotName, k8smetav1.DeleteOptions{}); err != nil && !k8serr.IsNotFound(err) {
			return err
		}

		return c.deleteBuildWorkspace(ctx, ws)
	case bld.IsCanceled || ws.Status.Failure != nil:
		return c.setBuildFailed(ctx, ws, ws.Status.Failure)
	case ws.Status.SuccessfulRuns < 1:
		return c.setBuildFailed(ctx, ws, getBuildIncompleteFailure())
	}

	k8sSnapshot, err := c.getOrCreateBuildSnapshot(ctx, ws, tmpl, k8sSnapshotName)
	if err != nil {
		if !isVolumeSnapshotUnsupportedErr(err) && !isBuildSnapshotTimedOut(ws) {
			return err
		}

		return c.setBuildFailed(ctx, ws, getBuildSnapshotFailure(status.Convert(err).Message()))
	}

	switch {
	case isVolumeSnapshotReady(k8sSnapshot):
		return c.setBuildReady(ctx, ws)
	case isBuildSnapshotTimedOut(ws):
		errMsg := getVolumeSnapshotErrMsg(k8sSnapshot)
		if errMsg == "" {
			errMsg = "The volume snapshot was not ready in time"
		}
		return c.setBuildFailed(ctx, ws, getBuildSnapshotFailure(errMsg))
	default:
		return nil
	}
}

func (c *Controller) getOrCreateBuildSnapshot(ctx context.Context,
	ws *cordiumv1.Workspace, tmpl *cordiumv1.Template, name string) (*v1.VolumeSnapshot, error) {

	k8sSnapshot, err := c.snapshotC.SnapshotV1().VolumeSnapshots(ns).Get(ctx, name, k8smetav1.GetOptions{})
	if err == nil {
		return k8sSnapshot, nil
	}
	if !k8serr.IsNotFound(err) {
		return nil, err
	}

	if _, err := c.k8sC.CoreV1().PersistentVolumeClaims(ns).
		Get(ctx, c.getPVCName(ws), k8smetav1.GetOptions{}); err != nil {
		return nil, err
	}

	zap.L().Debug("Creating the volume snapshot of the build",
		zap.String("wsName", ws.Metadata.Name), zap.String("tmplName", tmpl.Metadata.Name))

	return c.createVolumeSnapshot(ctx, &createVolumeSnapshotReq{
		name:    name,
		pvcName: c.getPVCName(ws),
		labels: map[string]string{
			"octelium.com/template-uid":  tmpl.Metadata.Uid,
			"octelium.com/parent-ws-uid": ws.Metadata.Uid,
		},
		workspace: ws,
		template:  tmpl,
	})
}

func (c *Controller) setBuildReady(ctx context.Context, ws *cordiumv1.Workspace) error {
	zap.L().Debug("The build is now ready", zap.String("wsName", ws.Metadata.Name))

	return c.updateRunningBuild(ctx, ws,
		func(tmpl *cordiumv1.Template, bld *cordiumv1.Template_Status_BuildInfo_Build) {
			bld.State = cordiumv1.Template_Status_BuildInfo_Build_STATE_READY
			tmpl.Status.BuildInfo.CurrentReadyBuildID = bld.Id
		})
}

func (c *Controller) setBuildFailed(ctx context.Context,
	ws *cordiumv1.Workspace, failure *cordiumv1.Workspace_Status_Failure) error {
	zap.L().Warn("Setting the build as failed",
		zap.String("wsName", ws.Metadata.Name), zap.Any("failure", failure))

	return c.updateRunningBuild(ctx, ws,
		func(tmpl *cordiumv1.Template, bld *cordiumv1.Template_Status_BuildInfo_Build) {
			bld.State = cordiumv1.Template_Status_BuildInfo_Build_STATE_FAILED
			if !bld.IsCanceled {
				bld.Failure = failure
			}
		})
}

func (c *Controller) updateRunningBuild(ctx context.Context, ws *cordiumv1.Workspace,
	fn func(tmpl *cordiumv1.Template, bld *cordiumv1.Template_Status_BuildInfo_Build)) error {

	if ws.Status.TemplateRef == nil {
		return nil
	}

	for range maxUpdateStatusAttempts {
		tmpl, err := c.octeliumC.CordiumC().GetTemplate(ctx, &rmetav1.GetOptions{
			Uid: ws.Status.TemplateRef.Uid,
		})
		if err != nil {
			if grpcerr.IsNotFound(err) {
				return nil
			}
			return err
		}

		bld := getTemplateBuild(tmpl, getBuildID(ws))
		if bld == nil {
			return nil
		}

		switch bld.State {
		case cordiumv1.Template_Status_BuildInfo_Build_STATE_READY,
			cordiumv1.Template_Status_BuildInfo_Build_STATE_FAILED:
			return nil
		}

		fn(tmpl, bld)
		bld.DoneAt = pbutils.Now()

		if tmpl.Status.BuildInfo.CurrentRunningBuildID == bld.Id {
			tmpl.Status.BuildInfo.CurrentRunningBuildID = ""
		}

		_, err = c.octeliumC.CordiumC().UpdateTemplate(ctx, tmpl)
		if err == nil || grpcerr.IsNotFound(err) {
			return nil
		}

		if !grpcerr.IsResourceChanged(err) {
			return err
		}

		zap.L().Debug("Could not update the Template due to resource change. Trying again...",
			zap.String("name", tmpl.Metadata.Name))

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}

	return errors.Errorf("Could not update the Template after too many attempts")
}

func (c *Controller) deleteBuildWorkspace(ctx context.Context, ws *cordiumv1.Workspace) error {
	zap.L().Debug("Deleting the build Workspace", zap.String("wsName", ws.Metadata.Name))

	if err := DeletePVC(ctx, ws, c.k8sC); err != nil {
		return err
	}

	if _, err := c.octeliumC.CordiumC().DeleteWorkspace(ctx, &rmetav1.DeleteOptions{
		Uid: ws.Metadata.Uid,
	}); err != nil && !grpcerr.IsNotFound(err) {
		return err
	}

	return nil
}

func isBuildSnapshotTimedOut(ws *cordiumv1.Workspace) bool {
	if !ws.Status.LastStoppedAt.IsValid() {
		return false
	}

	return time.Now().After(ws.Status.LastStoppedAt.AsTime().Add(snapshotCreationTimeout))
}

func getBuildID(ws *cordiumv1.Workspace) string {
	return ws.Metadata.SystemLabels["build-id"]
}

func getTemplateBuild(tmpl *cordiumv1.Template, buildID string) *cordiumv1.Template_Status_BuildInfo_Build {
	if buildID == "" {
		return nil
	}

	for _, bld := range tmpl.Status.GetBuildInfo().GetBuilds() {
		if bld.Id == buildID {
			return bld
		}
	}

	return nil
}

func getBuildSnapshotName(tmpl *cordiumv1.Template, buildID string) string {
	return fmt.Sprintf("%s-%s", tmpl.Metadata.Uid, buildID)
}

func getBuildIncompleteFailure() *cordiumv1.Workspace_Status_Failure {
	return &cordiumv1.Workspace_Status_Failure{
		Message: "The build was stopped before it was completed",
		Type: &cordiumv1.Workspace_Status_Failure_StartupUnknown_{
			StartupUnknown: &cordiumv1.Workspace_Status_Failure_StartupUnknown{},
		},
	}
}

func getBuildSnapshotFailure(message string) *cordiumv1.Workspace_Status_Failure {
	return &cordiumv1.Workspace_Status_Failure{
		Message: fmt.Sprintf("Could not snapshot the storage of the build: %s", message),
		Type: &cordiumv1.Workspace_Status_Failure_SaveStorage_{
			SaveStorage: &cordiumv1.Workspace_Status_Failure_SaveStorage{},
		},
	}
}
