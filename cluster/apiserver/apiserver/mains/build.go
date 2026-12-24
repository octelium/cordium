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

package mains

import (
	"context"
	"fmt"

	"github.com/octelium/cordium/cluster/apiserver/apiserver/commonw"
	"github.com/octelium/cordium/pkg/apiutils/ucordiumv1"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/apis/main/metav1"
	"github.com/octelium/octelium/apis/rsc/rmetav1"
	"github.com/octelium/octelium/cluster/apiserver/apiserver/serr"
	"github.com/octelium/octelium/cluster/common/apivalidation"
	"github.com/octelium/octelium/cluster/common/grpcutils"
	"github.com/octelium/octelium/pkg/apiutils/umetav1"
	"github.com/octelium/octelium/pkg/common/pbutils"
	"github.com/octelium/octelium/pkg/grpcerr"
	"github.com/octelium/octelium/pkg/utils/utilrand"
	"go.uber.org/zap"
)

func (s *Server) BuildTemplate(ctx context.Context, req *cordiumv1.BuildTemplateRequest) (*cordiumv1.Template, error) {

	if req.TemplateRef == nil {
		return nil, grpcutils.InvalidArg("TemplateRef not defined")
	}

	if err := apivalidation.CheckGetOptions(
		getFullGetOptionsSpaceChild(ctx, apivalidation.ObjectReferenceToGetOptions(req.TemplateRef)),
		&apivalidation.CheckGetOptionsOpts{
			ParentsMust: 2,
		}); err != nil {
		return nil, err
	}

	if len(req.Tags) == 0 {
		req.Tags = []string{"latest"}
	} else {
		if len(req.Tags) > 10 {
			return nil, grpcutils.InvalidArg("Too many tags")
		}
		for _, tag := range req.Tags {
			if err := apivalidation.ValidateGenASCII(tag); err != nil {
				return nil, grpcutils.InvalidArg("Invalid Tag")
			}
			if len(tag) < 2 || len(tag) > 16 {
				return nil, grpcutils.InvalidArg("Invalid Tag")
			}
		}
	}

	tmpl, err := s.octeliumC.CordiumC().GetTemplate(ctx, apivalidation.ObjectReferenceToRGetOptions(req.TemplateRef))
	if err != nil {
		return nil, serr.K8sNotFoundOrInternalWithErr(err)
	}

	if err := commonw.CheckIsMemberAdmin(ctx, s.octeliumC, tmpl.Status.SpaceRef); err != nil {
		return nil, err
	}

	var ret *cordiumv1.Template
	if err := retryOnResourceChanged(ctx, func() error {
		tmpl, err := s.octeliumC.CordiumC().GetTemplate(ctx, &rmetav1.GetOptions{Uid: tmpl.Metadata.Uid})
		if err != nil {
			return serr.K8sNotFoundOrInternalWithErr(err)
		}

		ret, err = s.getOrCreateBuild(ctx, req, tmpl)
		return err
	}); err != nil {
		return nil, err
	}

	return ret, nil
}

func (s *Server) CancelBuildTemplate(ctx context.Context, req *cordiumv1.CancelBuildTemplateRequest) (*cordiumv1.Template, error) {
	if req.TemplateRef == nil {
		return nil, grpcutils.InvalidArg("TemplateRef not defined")
	}

	if err := apivalidation.CheckGetOptions(
		getFullGetOptionsSpaceChild(ctx, apivalidation.ObjectReferenceToGetOptions(req.TemplateRef)),
		&apivalidation.CheckGetOptionsOpts{
			ParentsMust: 2,
		}); err != nil {
		return nil, err
	}

	tmpl, err := s.GetTemplate(ctx, apivalidation.ObjectReferenceToGetOptions(req.TemplateRef))
	if err != nil {
		return nil, err
	}

	if err := commonw.CheckIsMemberAdmin(ctx, s.octeliumC, tmpl.Status.SpaceRef); err != nil {
		return nil, err
	}

	var ret *cordiumv1.Template
	if err := retryOnResourceChanged(ctx, func() error {
		tmpl, err := s.octeliumC.CordiumC().GetTemplate(ctx, &rmetav1.GetOptions{Uid: tmpl.Metadata.Uid})
		if err != nil {
			return serr.K8sNotFoundOrInternalWithErr(err)
		}

		runID := tmpl.Status.GetBuildInfo().GetCurrentRunningBuildID()
		if runID == "" {
			ret = tmpl
			return nil
		}

		if err := s.doCancelBuild(ctx, tmpl, runID); err != nil {
			return err
		}

		ret, err = s.octeliumC.CordiumC().UpdateTemplate(ctx, tmpl)
		if err != nil {
			return serr.InternalWithErr(err)
		}

		return nil
	}); err != nil {
		return nil, err
	}

	return ret, nil
}

func (s *Server) doCancelBuild(ctx context.Context, tmpl *cordiumv1.Template, runID string) error {
	if runID == "" {
		return nil
	}

	if err := s.doStopBuildWorkspace(ctx, tmpl, runID); err != nil {
		return err
	}

	if bld := getBuildByID(tmpl, runID); bld != nil {
		bld.IsCanceled = true
	}

	setBuildFailed(tmpl, runID)

	return nil
}

func (s *Server) doStopBuildWorkspace(ctx context.Context, tmpl *cordiumv1.Template, runID string) error {
	return retryOnResourceChanged(ctx, func() error {
		ws, err := s.octeliumC.CordiumC().GetWorkspace(ctx, &rmetav1.GetOptions{
			Name: getBuildWorkspaceName(tmpl, runID),
		})
		if err != nil {
			if grpcerr.IsNotFound(err) {
				return nil
			}
			return grpcutils.InternalWithErr(err)
		}

		if ucordiumv1.ToWorkspace(ws).IsStoppingOrStopped() {
			return nil
		}

		ucordiumv1.ToWorkspace(ws).SetState(cordiumv1.Workspace_Status_STOPPING_REQUEST)
		ws.Status.StoppingReason = cordiumv1.Workspace_Status_STOPPING_REASON_API

		if _, err := s.octeliumC.CordiumC().UpdateWorkspace(ctx, ws); err != nil {
			return serr.InternalWithErr(err)
		}

		return nil
	})
}

func getBuildWorkspaceName(tmpl *cordiumv1.Template, runID string) string {
	return fmt.Sprintf("build-%s-%s", tmpl.Metadata.Uid, runID)
}

func getBuildByID(tmpl *cordiumv1.Template, runID string) *cordiumv1.Template_Status_BuildInfo_Build {
	for _, bld := range tmpl.Status.GetBuildInfo().GetBuilds() {
		if bld.Id == runID {
			return bld
		}
	}

	return nil
}

func setBuildFailed(tmpl *cordiumv1.Template, runID string) {
	if bld := getBuildByID(tmpl, runID); bld != nil {
		bld.State = cordiumv1.Template_Status_BuildInfo_Build_STATE_FAILED
		bld.DoneAt = pbutils.Now()
	}

	if tmpl.Status.GetBuildInfo().GetCurrentRunningBuildID() == runID {
		tmpl.Status.BuildInfo.CurrentRunningBuildID = ""
	}
}

func (s *Server) getOrCreateBuild(ctx context.Context, req *cordiumv1.BuildTemplateRequest, tmpl *cordiumv1.Template) (*cordiumv1.Template, error) {

	prevRunID := tmpl.Status.GetBuildInfo().GetCurrentRunningBuildID()

	ws, err := s.newBuildRun(ctx, req, tmpl)
	if err != nil {
		return nil, err
	}

	if err := s.doCancelBuild(ctx, tmpl, prevRunID); err != nil {
		return nil, err
	}

	tmpl, err = s.octeliumC.CordiumC().UpdateTemplate(ctx, tmpl)
	if err != nil {
		return nil, serr.InternalWithErr(err)
	}

	if _, err := s.octeliumC.CordiumC().CreateWorkspace(ctx, ws); err != nil {
		if err := s.undoBuildRun(context.WithoutCancel(ctx), tmpl); err != nil {
			zap.L().Error("Could not undo the build run",
				zap.String("template", tmpl.Metadata.Name), zap.Error(err))
		}
		return nil, serr.InternalWithErr(err)
	}

	return tmpl, nil
}

func (s *Server) undoBuildRun(ctx context.Context, tmpl *cordiumv1.Template) error {
	runID := tmpl.Status.BuildInfo.CurrentRunningBuildID

	return retryOnResourceChanged(ctx, func() error {
		cur, err := s.octeliumC.CordiumC().GetTemplate(ctx, &rmetav1.GetOptions{Uid: tmpl.Metadata.Uid})
		if err != nil {
			return err
		}

		setBuildFailed(cur, runID)

		_, err = s.octeliumC.CordiumC().UpdateTemplate(ctx, cur)
		return err
	})
}

func (s *Server) newBuildRun(ctx context.Context, req *cordiumv1.BuildTemplateRequest, tmpl *cordiumv1.Template) (*cordiumv1.Workspace, error) {

	maxLen := 1000
	runID := utilrand.GetRandomStringCanonical(6)

	if tmpl.Status.BuildInfo == nil {
		tmpl.Status.BuildInfo = &cordiumv1.Template_Status_BuildInfo{}
	}

	if len(tmpl.Status.BuildInfo.Builds) >= maxLen {
		tmpl.Status.BuildInfo.Builds = tmpl.Status.BuildInfo.Builds[:maxLen-2]
	}

	tmpl.Status.BuildInfo.Builds = append([]*cordiumv1.Template_Status_BuildInfo_Build{{
		StartedAt: pbutils.Now(),
		Id:        runID,
		State:     cordiumv1.Template_Status_BuildInfo_Build_STATE_RUNNING,
		Tags:      req.Tags,
	}}, tmpl.Status.BuildInfo.Builds...)

	tmpl.Status.BuildInfo.CurrentRunningBuildID = runID

	cco, err := s.octeliumC.CordiumV1Utils().GetClusterConfig(ctx)
	if err != nil {
		return nil, err
	}

	i, err := commonw.GetUserCtx(ctx)
	if err != nil {
		return nil, err
	}

	if err := s.checkIfCanStartWorkspace(ctx, i, cco); err != nil {
		return nil, err
	}

	now := pbutils.Now()

	wsReq := &cordiumv1.Workspace{
		Metadata: &metav1.Metadata{
			Name:           getBuildWorkspaceName(tmpl, runID),
			IsSystemHidden: true,
			IsUserHidden:   true,
			SystemLabels: map[string]string{
				"build-id": runID,
			},
		},
		Spec: &cordiumv1.Workspace_Spec{},
		Status: &cordiumv1.Workspace_Status{
			State:             cordiumv1.Workspace_Status_INIT_REQUEST,
			CurrentStateSetAt: now,
			LastInitializedAt: now,
			IsBuild:           true,

			TemplateRef: umetav1.GetObjectReference(tmpl),
			SpaceRef:    tmpl.Status.SpaceRef,
			Run: &cordiumv1.Workspace_Status_Run{
				Id:            utilrand.GetRandomStringCanonical(6),
				InitializedAt: now,
			},
		},
	}

	org, err := s.octeliumC.CordiumC().GetSpace(ctx, apivalidation.ObjectReferenceToRGetOptions(tmpl.Status.SpaceRef))
	if err != nil {
		return nil, err
	}

	if err := s.setWorkspaceLimit(ctx, wsReq, org, cco); err != nil {
		return nil, grpcutils.InternalWithErr(err)
	}

	region, err := s.chooseRegion(ctx, wsReq, nil)
	if err != nil {
		return nil, err
	}
	cc, err := s.octeliumC.CoreV1Utils().GetClusterConfig(ctx)
	if err != nil {
		return nil, serr.InternalWithErr(err)
	}

	wsReq.Status.RegionRef = umetav1.GetObjectReference(region)
	wsReq.Status.Hostname = commonw.GetWorkspaceHostname(wsReq.Metadata.Name, region, cc)

	return wsReq, nil
}
