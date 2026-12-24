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
	"sync"
	"time"

	snapshotset "github.com/kubernetes-csi/external-snapshotter/client/v8/clientset/versioned"
	"github.com/octelium/cordium/cluster/common/octeliumc"
	"github.com/octelium/cordium/cluster/common/suputils"
	"github.com/octelium/cordium/cluster/common/wsutils"
	"github.com/octelium/cordium/pkg/apiutils/ucordiumv1"
	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/apis/main/metav1"
	"github.com/octelium/octelium/apis/rsc/rmetav1"
	"github.com/octelium/octelium/cluster/common/celengine"
	"github.com/octelium/octelium/cluster/common/jwkctl"
	"github.com/octelium/octelium/cluster/common/k8sutils"
	"github.com/octelium/octelium/pkg/grpcerr"
	"github.com/octelium/octelium/pkg/utils/ldflags"
	"github.com/pkg/errors"
	"go.uber.org/zap"
	"google.golang.org/grpc/status"
	k8serr "k8s.io/apimachinery/pkg/api/errors"
	k8smetav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

type Controller struct {
	octeliumC octeliumc.ClientInterface
	k8sC      kubernetes.Interface
	domain    string
	jwkCtl    *jwkctl.Controller
	regionRef *metav1.ObjectReference

	wg      sync.WaitGroup
	ctxMain context.Context

	watcherMap struct {
		mp map[string]*statusWatcher
		mu sync.RWMutex
	}

	celEngine *celengine.CELEngine
	snapshotC snapshotset.Interface
}

func NewController(
	ctx context.Context,
	ctxMain context.Context,
	octeliumC octeliumc.ClientInterface,
	k8sC kubernetes.Interface,
	jwkCtl *jwkctl.Controller,
	regionRef *metav1.ObjectReference,
) (*Controller, error) {

	cc, err := octeliumC.CoreV1Utils().GetClusterConfig(ctx)
	if err != nil {
		return nil, err
	}

	celEngine, err := celengine.New(ctx, &celengine.Opts{})
	if err != nil {
		return nil, err
	}

	ret := &Controller{
		ctxMain:   ctxMain,
		octeliumC: octeliumC,
		k8sC:      k8sC,
		domain:    cc.Status.Domain,
		jwkCtl:    jwkCtl,
		regionRef: regionRef,
		celEngine: celEngine,
		watcherMap: struct {
			mp map[string]*statusWatcher
			mu sync.RWMutex
		}{
			mp: make(map[string]*statusWatcher),
		},
	}

	if !ldflags.IsTest() {
		cfg, err := k8sutils.GetInClusterConfig()
		if err != nil {
			return nil, err
		}

		ret.snapshotC, err = snapshotset.NewForConfig(cfg)
		if err != nil {
			return nil, err
		}
	}

	return ret, nil
}

func (c *Controller) isMyRegion(ws *cordiumv1.Workspace) bool {
	if ws.Status.RegionRef == nil {
		return false
	}
	return ws.Status.RegionRef.Uid == c.regionRef.Uid
}

func (c *Controller) OnAdd(ctx context.Context, ws *cordiumv1.Workspace) error {
	if ws.Metadata.CreatedAt.AsTime().Add(1 * time.Minute).Before(time.Now()) {
		zap.L().Debug("Most probably a stale Workspace. No need to start it")
		return c.ResumeWorkspace(ctx, ws)
	}

	if !c.isMyRegion(ws) {
		zap.L().Debug("Workspace is not in my region. No onAdd needed", zap.String("uid", ws.Metadata.Uid))
		return nil
	}

	if ws.Status.State == cordiumv1.Workspace_Status_INIT_REQUEST {
		return c.startWorkspace(ctx, ws)
	}

	if err := c.setPersistentVolumeClaim(ctx, ws); err != nil {
		return errors.Errorf("Could not set persistentVolumeClaim: %+v", err)
	}

	zap.S().Debugf("Workspace: %s is not in init mode. Nothing to be done....", ws.Metadata.Name)
	return c.ResumeWorkspace(ctx, ws)
}

func (c *Controller) setWatcher(ws *cordiumv1.Workspace, isResumed bool) (*statusWatcher, error) {
	if c.ctxMain.Err() != nil {
		return nil, nil
	}

	c.watcherMap.mu.Lock()
	defer c.watcherMap.mu.Unlock()

	if _, ok := c.watcherMap.mp[ws.Metadata.Uid]; ok {
		return nil, nil
	}

	watcher, err := newStatusWatcher(c, ws, isResumed)
	if err != nil {
		return nil, err
	}

	c.watcherMap.mp[ws.Metadata.Uid] = watcher

	return watcher, nil
}

func (c *Controller) removeWatcher(watcher *statusWatcher) {
	c.watcherMap.mu.Lock()
	defer c.watcherMap.mu.Unlock()

	if cur, ok := c.watcherMap.mp[watcher.uid]; ok && cur == watcher {
		delete(c.watcherMap.mp, watcher.uid)
	}
}

func (c *Controller) getWatcher(wsUID string) *statusWatcher {
	c.watcherMap.mu.RLock()
	defer c.watcherMap.mu.RUnlock()

	return c.watcherMap.mp[wsUID]
}

func (c *Controller) ResumeWorkspace(ctx context.Context, ws *cordiumv1.Workspace) error {

	if !c.isMyRegion(ws) {
		return nil
	}

	switch ws.Status.State {
	case cordiumv1.Workspace_Status_UNKNOWN,
		cordiumv1.Workspace_Status_INIT_REQUEST,
		cordiumv1.Workspace_Status_STOPPED:
		return nil
	}

	watcher, err := c.setWatcher(ws, true)
	if err != nil {
		return err
	}

	if watcher == nil {
		return nil
	}

	zap.L().Debug("Resuming the control of the Workspace",
		zap.String("uid", ws.Metadata.Uid), zap.String("name", ws.Metadata.Name),
		zap.String("state", ws.Status.State.String()))

	watcher.run()

	return nil
}

func isPermanentStartErr(err error) bool {
	return isPermanentErr(err) ||
		k8serr.IsForbidden(err) || k8serr.IsInvalid(err) ||
		k8serr.IsBadRequest(err) || k8serr.IsMethodNotSupported(err)
}

func (c *Controller) startWorkspace(ctx context.Context, ws *cordiumv1.Workspace) error {
	backoff := minRetryBackoff
	deadline := time.Now().Add(startTimeout)

	var err error
	for {
		if err = c.doStartWorkspace(ctx, ws); err == nil ||
			isPermanentStartErr(err) || time.Now().After(deadline) {
			break
		}

		zap.L().Warn("Could not start the Workspace. Trying again...",
			zap.String("name", ws.Metadata.Name), zap.Error(err))

		select {
		case <-ctx.Done():
			return err
		case <-time.After(backoff):
		}

		backoff = min(backoff*2, maxRetryBackoff)

		if isRequested, err := c.isStartRequested(ctx, ws); err == nil && !isRequested {
			zap.L().Debug("The Workspace start is not requested anymore",
				zap.String("name", ws.Metadata.Name))
			return c.doOnDeleteK8s(ctx, ws)
		}
	}
	if err == nil {
		return nil
	}

	if err := c.doOnDeleteK8s(ctx, ws); err != nil {
		zap.L().Warn("Could not delete k8s resources after a start failure",
			zap.String("name", ws.Metadata.Name), zap.Error(err))
	}

	return c.setWorkspaceStartFailure(ctx, ws, getStartFailure(err))
}

func (c *Controller) isStartRequested(ctx context.Context, ws *cordiumv1.Workspace) (bool, error) {
	cur, err := c.octeliumC.CordiumC().GetWorkspace(ctx, &rmetav1.GetOptions{Uid: ws.Metadata.Uid})
	if err != nil {
		if grpcerr.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}

	return cur.Status.State == cordiumv1.Workspace_Status_INIT_REQUEST &&
		cur.Status.GetRun().GetId() == ws.Status.GetRun().GetId(), nil
}

func (c *Controller) doStartWorkspace(ctx context.Context, ws *cordiumv1.Workspace) error {

	{
		if err := c.setPersistentVolumeClaim(ctx, ws); err != nil {
			return errors.Wrap(err, "Could not set persistentVolumeClaim")
		}
	}

	if _, err := c.resolveVolumeMounts(ctx, ws); err != nil {
		return err
	}

	zap.L().Debug("Starting Workspace",
		zap.String("uid", ws.Metadata.Uid), zap.String("name", ws.Metadata.Name))

	watcher, err := c.setWatcher(ws, false)
	if err != nil {
		return err
	}

	if watcher == nil {
		if cur := c.getWatcher(ws.Metadata.Uid); cur != nil &&
			cur.ws.Status.GetRun().GetId() != ws.Status.GetRun().GetId() {
			return errors.Errorf("The previous run of the Workspace is still being stopped")
		}

		zap.L().Debug("A watcher already exists for the Workspace. No need to start it again",
			zap.String("uid", ws.Metadata.Uid), zap.String("name", ws.Metadata.Name))
		return nil
	}

	if err := c.doOnAdd(ctx, ws); err != nil {
		watcher.detach()
		return err
	}

	watcher.run()

	return nil
}

func (c *Controller) OnUpdate(ctx context.Context, new, old *cordiumv1.Workspace) error {

	if !c.isMyRegion(new) {
		return nil
	}

	switch {
	case new.Status.State == cordiumv1.Workspace_Status_INIT_REQUEST &&
		old.Status.State == cordiumv1.Workspace_Status_STOPPED:
		{
			return c.startWorkspace(ctx, new)
		}
	case new.Status.State == cordiumv1.Workspace_Status_STOPPING_REQUEST &&
		old.Status.State != cordiumv1.Workspace_Status_STOPPING_REQUEST:
		{
			if err := c.stopWorkspace(ctx, new); err != nil {
				return err
			}

		}
	}

	return nil
}

func (c *Controller) OnDelete(ctx context.Context, ws *cordiumv1.Workspace) error {

	if c.isMyRegion(ws) {

		if err := c.stopWorkspace(ctx, ws); err != nil {
			zap.L().Warn("Could not stopWorkspace on delete", zap.Error(err))
		}
	}

	if err := c.removePersistentClaim(ctx, ws); err != nil {
		return err
	}

	return nil
}

func (c *Controller) stopWorkspace(ctx context.Context, ws *cordiumv1.Workspace) error {
	zap.L().Debug("Starting to send a shutdown call to Workspace",
		zap.String("uid", ws.Metadata.Uid), zap.String("name", ws.Metadata.Name))

	switch ws.Status.State {
	case cordiumv1.Workspace_Status_STOPPED, cordiumv1.Workspace_Status_UNKNOWN:
		zap.L().Debug("No need to close the Workspace",
			zap.String("wsUID", ws.Metadata.Uid), zap.String("state", ws.Status.State.String()))
		return nil
	}

	wssupC, err := suputils.GetWorkspaceSupClient(ws, nil)
	if err != nil {
		return err
	}
	defer wssupC.Close()

	zap.L().Debug("Sending a shutdown call",
		zap.String("uid", ws.Metadata.Uid), zap.String("name", ws.Metadata.Name))
	if _, err := wssupC.C().Shutdown(ctx, &ccordiumv1.ShutdownRequest{
		Workspace: ws,
	}); err != nil {

		zap.L().Warn("Could not shutdown Workspace. It could have been already closed from within",
			zap.String("uid", ws.Metadata.Uid), zap.Error(err))

		if err := c.doOnDeleteK8s(ctx, ws); err != nil {
			zap.L().Warn("Could not delete k8s resources after shutdown call fail", zap.Error(err))
		}

		var isNewRun bool
		if err := c.updateWorkspace(ctx, ws.Metadata.Uid, func(cur *cordiumv1.Workspace) bool {
			isNewRun = cur.Status.GetRun().GetId() != ws.Status.GetRun().GetId()
			if isNewRun || ucordiumv1.ToWorkspace(cur).IsStopped() {
				return false
			}

			SetWorkspaceState(cur, cordiumv1.Workspace_Status_STOPPED)
			return true
		}); err != nil {
			return err
		}

		if isNewRun {
			zap.L().Debug("The Workspace has already started a new run. Nothing to be done",
				zap.String("uid", ws.Metadata.Uid), zap.String("name", ws.Metadata.Name))
			return nil
		}

		if watcher := c.getWatcher(ws.Metadata.Uid); watcher != nil {
			go func() {
				defer watcher.doRecover()
				if err := watcher.forceOnStop(context.Background()); err != nil {
					zap.L().Error("Could not force Stop", zap.Error(err))
				}
				watcher.close()
			}()
		}

	} else {
		zap.L().Debug("Workspace successfully shutdown",
			zap.String("uid", ws.Metadata.Uid), zap.String("name", ws.Metadata.Name))
	}

	if ws.Spec.IsEphemeral {
		if err := c.removePersistentClaim(ctx, ws); err != nil {
			return err
		}
	}

	return nil
}

func getStartFailure(err error) *cordiumv1.Workspace_Status_Failure {
	var volErr *wsutils.VolumeMountError
	if errors.As(err, &volErr) {
		return &cordiumv1.Workspace_Status_Failure{
			Message: volErr.Error(),
			Type: &cordiumv1.Workspace_Status_Failure_Volume_{
				Volume: &cordiumv1.Workspace_Status_Failure_Volume{
					Name: volErr.Volume,
				},
			},
		}
	}

	return &cordiumv1.Workspace_Status_Failure{
		Message: fmt.Sprintf("Could not start the Workspace: %s", status.Convert(err).Message()),
		Type: &cordiumv1.Workspace_Status_Failure_StartupUnknown_{
			StartupUnknown: &cordiumv1.Workspace_Status_Failure_StartupUnknown{},
		},
	}
}

func SetWorkspaceState(ws *cordiumv1.Workspace, state cordiumv1.Workspace_Status_State) {
	ucordiumv1.ToWorkspace(ws).SetState(state)

	if state != cordiumv1.Workspace_Status_STOPPED {
		return
	}

	ws.Status.SessionRef = nil
	if ws.Status.RegionRef != nil {
		ws.Status.LastRegionRef = ws.Status.RegionRef
	}
	ws.Status.RegionRef = nil
	ws.Status.LastStoppedAt = ws.Status.CurrentStateSetAt
	ws.Status.Hostname = ""

	if run := ucordiumv1.ToWorkspace(ws).GetCurrentRun(); run != nil {
		run.StoppedAt = ws.Status.LastStoppedAt
	}
}

func (c *Controller) updateWorkspace(ctx context.Context,
	uid string, fn func(ws *cordiumv1.Workspace) bool) error {
	return UpdateWorkspace(ctx, c.octeliumC, uid, fn)
}

func UpdateWorkspace(ctx context.Context, octeliumC octeliumc.ClientInterface,
	uid string, fn func(ws *cordiumv1.Workspace) bool) error {

	for i := 0; i < maxUpdateStatusAttempts; i++ {
		ws, err := octeliumC.CordiumC().GetWorkspace(ctx, &rmetav1.GetOptions{Uid: uid})
		if err != nil {
			if grpcerr.IsNotFound(err) {
				return nil
			}
			return err
		}

		if !fn(ws) {
			return nil
		}

		_, err = octeliumC.CordiumC().UpdateWorkspace(ctx, ws)
		if err == nil || grpcerr.IsNotFound(err) {
			return nil
		}

		if !grpcerr.IsResourceChanged(err) {
			return err
		}

		zap.L().Debug("Could not update the Workspace due to resource change. Trying again...",
			zap.String("name", ws.Metadata.Name))

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}

	return errors.Errorf("Could not update the Workspace after too many attempts")
}

func (c *Controller) setWorkspaceStartFailure(ctx context.Context,
	ws *cordiumv1.Workspace, failure *cordiumv1.Workspace_Status_Failure) error {

	zap.L().Warn("The Workspace cannot be started",
		zap.String("name", ws.Metadata.Name), zap.Any("failure", failure))

	var sessionRef *metav1.ObjectReference

	if err := c.updateWorkspace(ctx, ws.Metadata.Uid, func(cur *cordiumv1.Workspace) bool {
		if cur.Status.GetRun().GetId() != ws.Status.GetRun().GetId() ||
			ucordiumv1.ToWorkspace(cur).IsStopped() {
			return false
		}

		if cur.Status.SessionRef != nil {
			sessionRef = cur.Status.SessionRef
		}

		SetWorkspaceState(cur, cordiumv1.Workspace_Status_STOPPED)
		cur.Status.Failure = failure
		cur.Status.StoppingReason = cordiumv1.Workspace_Status_STOPPING_REASON_ERROR

		if run := ucordiumv1.ToWorkspace(cur).GetCurrentRun(); run != nil {
			run.Failure = failure
		}

		return true
	}); err != nil {
		return err
	}

	if sessionRef != nil {
		if _, err := c.octeliumC.CoreC().DeleteSession(ctx, &rmetav1.DeleteOptions{
			Uid: sessionRef.Uid,
		}); err != nil && !grpcerr.IsNotFound(err) {
			return err
		}
	}

	return nil
}

func (c *Controller) WaitUntilAllWatchersClosed() {
	zap.L().Info("Starting to wait for all Workspace watchers to close")
	c.wg.Wait()
	zap.L().Info("All Workspace watchers successfully closed")
}

func (c *Controller) removePersistentClaim(ctx context.Context, ws *cordiumv1.Workspace) error {

	zap.L().Debug("Removing PVC", zap.String("ws", ws.Metadata.Name))
	if err := c.k8sC.CoreV1().PersistentVolumeClaims(ns).Delete(ctx,
		c.getPVCName(ws), k8smetav1.DeleteOptions{}); err != nil {
		if !k8serr.IsNotFound(err) {
			zap.L().Warn("Could not delete pvc: %+v", zap.Error(err), zap.String("wsName", ws.Metadata.Name))
		}
	}

	return nil
}
