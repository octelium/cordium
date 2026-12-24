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
	"context"
	"time"

	"github.com/octelium/cordium/cluster/common/octeliumc"
	wscontroller "github.com/octelium/cordium/cluster/nocturne/nocturne/controllers/workspaces"
	"github.com/octelium/cordium/pkg/apiutils/ucordiumv1"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/apis/main/metav1"
	"github.com/octelium/octelium/apis/rsc/rmetav1"
	"github.com/octelium/octelium/pkg/apiutils/umetav1"
	"github.com/octelium/octelium/pkg/grpcerr"
	"go.uber.org/zap"
	"k8s.io/client-go/kubernetes"
)

type watcher struct {
	octeliumC octeliumc.ClientInterface
	regionRef *metav1.ObjectReference
	k8sC      kubernetes.Interface
	ctl       *wscontroller.Controller
	startedAt time.Time
}

func newWatcher(octeliumC octeliumc.ClientInterface, k8sC kubernetes.Interface,
	regionRef *metav1.ObjectReference, ctl *wscontroller.Controller) *watcher {
	return &watcher{
		octeliumC: octeliumC,
		regionRef: regionRef,
		k8sC:      k8sC,
		ctl:       ctl,
	}
}

func (c *watcher) run(ctx context.Context) error {
	c.startedAt = time.Now()
	go c.startWSLoop(ctx)
	go c.startStorageLoop(ctx)
	return nil
}

func (c *watcher) startStorageLoop(ctx context.Context) {
	tickerCh := time.NewTicker(20 * time.Second)
	defer tickerCh.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-tickerCh.C:
			if err := c.handleWorkspaceSnapshots(ctx); err != nil {
				zap.L().Error("Could not handle WorkspaceSnapshots by watcher", zap.Error(err))
			}

			if err := c.handleBuilds(ctx); err != nil {
				zap.L().Error("Could not handle builds by watcher", zap.Error(err))
			}

			if err := c.handleVolumes(ctx); err != nil {
				zap.L().Error("Could not handle Volumes by watcher", zap.Error(err))
			}
		}
	}
}

func (c *watcher) handleWorkspaceSnapshots(ctx context.Context) error {
	if c.ctl == nil {
		return nil
	}

	return c.ctl.ReconcileWorkspaceSnapshots(ctx)
}

func (c *watcher) handleBuilds(ctx context.Context) error {
	if c.ctl == nil {
		return nil
	}

	return c.ctl.ReconcileBuilds(ctx)
}

func (c *watcher) handleVolumes(ctx context.Context) error {
	if c.ctl == nil {
		return nil
	}

	return c.ctl.ReconcileVolumes(ctx)
}

func (c *watcher) startWSLoop(ctx context.Context) {
	tickerCh := time.NewTicker(5 * time.Minute)
	defer tickerCh.Stop()

	if err := c.handleWorkspaces(ctx); err != nil {
		zap.L().Error("Could not handle Workspace by watcher", zap.Error(err))
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-tickerCh.C:
			if err := c.handleWorkspaces(ctx); err != nil {
				zap.L().Error("Could not handle Workspace by watcher", zap.Error(err))
			}
		}
	}
}

func (c *watcher) handleWorkspaces(ctx context.Context) error {

	wsList, err := func() ([]*cordiumv1.Workspace, error) {
		var ret []*cordiumv1.Workspace
		var page uint32
		for {
			itmList, err := c.octeliumC.CordiumC().ListWorkspace(ctx, &rmetav1.ListOptions{
				Paginate:     true,
				ItemsPerPage: 500,
				Page:         page,
			})
			if err != nil {
				return nil, err
			}

			ret = append(ret, itmList.Items...)
			if itmList.ListResponseMeta == nil || !itmList.ListResponseMeta.HasMore {
				return ret, nil
			}

			page = page + 1
		}
	}()
	if err != nil {
		return err
	}

	cc, err := c.octeliumC.CordiumV1Utils().GetClusterConfig(ctx)
	if err != nil {
		return err
	}

	for _, ws := range wsList {
		if !c.isMyRegion(ws) {
			continue
		}
		if ws.Status.State == cordiumv1.Workspace_Status_STOPPED {
			continue
		}

		if err := c.doResumeWorkspace(ctx, ws); err != nil {
			zap.L().Warn("Could not doResumeWorkspace", zap.String("name", ws.Metadata.Name), zap.Error(err))
		}

		if err := c.doHandleStalledState(ctx, ws, cc); err != nil {
			zap.L().Warn("Could not doHandleStalledState", zap.Any("ws", ws), zap.Error(err))
		}
	}

	return nil
}

func (c *watcher) doResumeWorkspace(ctx context.Context, ws *cordiumv1.Workspace) error {
	if c.ctl == nil {
		return nil
	}

	return c.ctl.ResumeWorkspace(ctx, ws)
}

func (c *watcher) isMyRegion(ws *cordiumv1.Workspace) bool {
	if ws.Status.RegionRef == nil {
		return false
	}

	return c.regionRef.Uid == ws.Status.RegionRef.Uid
}

func (c *watcher) getTimeout(ws *cordiumv1.Workspace, cc *cordiumv1.ClusterConfig) time.Duration {

	var ret time.Duration

	if cc.Spec.Workspace != nil && cc.Spec.Workspace.Timeout != nil {

		switch ws.Status.SpaceType {
		case cordiumv1.Space_Status_ORGANIZATION:
			if cc.Spec.Workspace.Timeout.OrganizationSpaceDuration != nil {
				ret = umetav1.ToDuration(cc.Spec.Workspace.Timeout.OrganizationSpaceDuration).ToGo()
			}
		case cordiumv1.Space_Status_USER:
			if cc.Spec.Workspace.Timeout.UserSpaceDuration != nil {
				ret = umetav1.ToDuration(cc.Spec.Workspace.Timeout.UserSpaceDuration).ToGo()
			}
		}

		if ret == 0 && cc.Spec.Workspace.Timeout.DefaultDuration != nil {
			ret = umetav1.ToDuration(cc.Spec.Workspace.Timeout.DefaultDuration).ToGo()
		}

	}

	if ret == 0 {
		ret = 30 * time.Hour
	}

	return ret
}

func (c *watcher) doHandleStalledState(ctx context.Context, ws *cordiumv1.Workspace, cc *cordiumv1.ClusterConfig) error {

	if !ws.Status.CurrentStateSetAt.IsValid() {
		return nil
	}

	currentStateAt := ws.Status.CurrentStateSetAt.AsTime()

	switch {
	case ws.Status.State == cordiumv1.Workspace_Status_INIT_REQUEST:
		if c.startedAt.After(currentStateAt) {
			currentStateAt = c.startedAt
		}
		if time.Now().After(currentStateAt.Add(5 * time.Minute)) {
			zap.L().Debug("Stale INITIALIZING_REQUEST state. Setting it to stopped",
				zap.String("name", ws.Metadata.Name),
				zap.String("uid", ws.Metadata.Uid))
			return c.doHandleStalledStateInitializingOrStopping(ctx, ws)
		}
	case ucordiumv1.ToWorkspace(ws).IsStopping():
		if time.Now().After(currentStateAt.Add(120 * time.Minute)) {
			zap.L().Debug("Stale STOPPING state. Setting it to stopped",
				zap.String("name", ws.Metadata.Name),
				zap.String("uid", ws.Metadata.Uid))
			return c.doHandleStalledStateInitializingOrStopping(ctx, ws)
		}
	case ws.Status.State == cordiumv1.Workspace_Status_RUNNING:
		if isMaxActiveDurationExceeded(ws, cc) {
			zap.L().Debug("Workspace max active duration exceeded. Stopping Workspace...",
				zap.String("name", ws.Metadata.Name), zap.String("uid", ws.Metadata.Uid))
			return c.doSetStateToStopping(ctx, ws)
		}

		if err := c.doHandleInactiveRunning(ctx, ws, cc, c.getTimeout(ws, cc)); err != nil {
			return err
		}
	case ucordiumv1.ToWorkspace(ws).IsPreRunning():
		if time.Now().After(currentStateAt.Add(180 * time.Minute)) {
			zap.L().Debug("Workspace pre-running state is stalled and timeout exceeded. Stopping Workspace...",
				zap.String("name", ws.Metadata.Name),
				zap.String("uid", ws.Metadata.Uid),
				zap.String("state", ws.Status.State.String()))
			if err := c.doSetStateToStopping(ctx, ws); err != nil {
				return err
			}
			return nil
		}
	}

	return nil
}

func (c *watcher) doHandleStalledStateInitializingOrStopping(ctx context.Context, ws *cordiumv1.Workspace) error {

	cur, err := c.octeliumC.CordiumC().GetWorkspace(ctx, &rmetav1.GetOptions{
		Uid: ws.Metadata.Uid,
	})
	if err != nil {
		if grpcerr.IsNotFound(err) {
			return nil
		}
		return err
	}

	if !isSameState(cur, ws) {
		return nil
	}

	if ws.Status.SessionRef != nil {
		if _, err := c.octeliumC.CoreC().DeleteSession(ctx, &rmetav1.DeleteOptions{
			Uid: ws.Status.SessionRef.Uid,
		}); err != nil {
			if !grpcerr.IsNotFound(err) {
				return err
			}
		}
	}
	if err := wscontroller.DoDeleteWorkspaceOwner(ctx, ws, c.k8sC); err != nil {
		return err
	}
	if cur.Spec.IsEphemeral {
		if err := wscontroller.DeletePVC(ctx, ws, c.k8sC); err != nil {
			return err
		}
	}

	return c.doSetState(ctx, ws, cordiumv1.Workspace_Status_STOPPED)
}

func isMaxActiveDurationExceeded(ws *cordiumv1.Workspace, cc *cordiumv1.ClusterConfig) bool {
	if ws.Status.IsBuild || !ws.Status.LastRunningAt.IsValid() {
		return false
	}

	maxDuration := cc.Spec.GetWorkspace().GetTimeout().GetMaxActiveDuration()
	if maxDuration == nil {
		return false
	}

	duration := umetav1.ToDuration(maxDuration).ToGo()

	return duration > 0 && time.Now().After(ws.Status.LastRunningAt.AsTime().Add(duration))
}

func (c *watcher) doHandleInactiveRunning(ctx context.Context,
	ws *cordiumv1.Workspace, cc *cordiumv1.ClusterConfig, timeout time.Duration) error {

	if ws.Status.State != cordiumv1.Workspace_Status_RUNNING {
		return nil
	}

	if ws.Status.IsBuild {
		return nil
	}

	if !ws.Status.LastActivityAt.IsValid() {
		return nil
	}

	if ws.Spec.Runtime != nil && ws.Spec.Runtime.Timeout != nil {
		switch ws.Spec.Runtime.Timeout.Mode {
		case cordiumv1.Workspace_Spec_Runtime_Timeout_DISABLED:
			if cc.Spec.Workspace != nil &&
				cc.Spec.Workspace.Timeout != nil &&
				cc.Spec.Workspace.Timeout.AllowNoTimeout {
				return nil
			}
		}
	}

	lastActivity := ws.Status.LastActivityAt.AsTime()

	if time.Now().After(lastActivity.Add(timeout)) {
		zap.L().Debug("Workspace timeout exceeded. Stopping Workspace...",
			zap.String("name", ws.Metadata.Name), zap.String("uid", ws.Metadata.Uid))
		if err := c.doSetStateToStopping(ctx, ws); err != nil {
			return err
		}
	}

	return nil
}

func (c *watcher) doSetStateToStopping(ctx context.Context, ws *cordiumv1.Workspace) error {
	return c.doSetState(ctx, ws, cordiumv1.Workspace_Status_STOPPING_REQUEST)
}

func (c *watcher) doSetState(ctx context.Context, ws *cordiumv1.Workspace, state cordiumv1.Workspace_Status_State) error {

	zap.L().Debug("Setting the state of the Workspace",
		zap.String("name", ws.Metadata.Name),
		zap.String("state", state.String()))

	return wscontroller.UpdateWorkspace(ctx, c.octeliumC, ws.Metadata.Uid, func(cur *cordiumv1.Workspace) bool {
		if !isSameState(cur, ws) {
			return false
		}

		wscontroller.SetWorkspaceState(cur, state)

		switch state {
		case cordiumv1.Workspace_Status_STOPPING_REQUEST:
			cur.Status.StoppingReason = cordiumv1.Workspace_Status_STOPPING_REASON_CLUSTER
		case cordiumv1.Workspace_Status_STOPPED:
			cur.Status.Failure = getStalledStateFailure(ws)
			if cur.Status.StoppingReason == cordiumv1.Workspace_Status_STOPPING_REASON_UNSET {
				cur.Status.StoppingReason = cordiumv1.Workspace_Status_STOPPING_REASON_ERROR
			}

			if run := ucordiumv1.ToWorkspace(cur).GetCurrentRun(); run != nil {
				run.Failure = cur.Status.Failure
			}
		}

		return true
	})
}

func isSameState(a, b *cordiumv1.Workspace) bool {
	return a.Status.State == b.Status.State &&
		a.Status.GetRun().GetId() == b.Status.GetRun().GetId()
}

func getStalledStateFailure(ws *cordiumv1.Workspace) *cordiumv1.Workspace_Status_Failure {
	if ucordiumv1.ToWorkspace(ws).IsStopping() {
		return &cordiumv1.Workspace_Status_Failure{
			Type: &cordiumv1.Workspace_Status_Failure_StoppageTimeoutExceeded_{
				StoppageTimeoutExceeded: &cordiumv1.Workspace_Status_Failure_StoppageTimeoutExceeded{},
			},
		}
	}

	return &cordiumv1.Workspace_Status_Failure{
		Type: &cordiumv1.Workspace_Status_Failure_StartupTimeoutExceeded_{
			StartupTimeoutExceeded: &cordiumv1.Workspace_Status_Failure_StartupTimeoutExceeded{},
		},
	}
}
