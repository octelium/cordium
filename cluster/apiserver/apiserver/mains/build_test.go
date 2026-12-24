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
	"testing"

	"github.com/octelium/cordium/cluster/common/octeliumc"
	otests "github.com/octelium/cordium/cluster/common/tests"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/apis/main/corev1"
	"github.com/octelium/octelium/apis/main/metav1"
	"github.com/octelium/octelium/apis/rsc/rcordiumv1"
	"github.com/octelium/octelium/apis/rsc/rmetav1"
	"github.com/octelium/octelium/cluster/apiserver/apiserver/admin"
	"github.com/octelium/octelium/cluster/common/grpcutils"
	"github.com/octelium/octelium/cluster/common/tests/tstuser"
	"github.com/octelium/octelium/pkg/apiutils/umetav1"
	"github.com/octelium/octelium/pkg/grpcerr"
	"github.com/octelium/octelium/pkg/utils/utilrand"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc"
)

func TestBuild(t *testing.T) {

	ctx := context.Background()
	tst, err := otests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})
	fakeC := tst.C
	tstAllowAllOwnSpace(t, fakeC.OcteliumC)
	srv, err := NewServer(context.Background(), fakeC.OcteliumC)
	assert.Nil(t, err)
	adminSrv := admin.NewServer(&admin.Opts{
		OcteliumC:  fakeC.OcteliumC,
		IsEmbedded: true,
	})

	{
		usr, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENTLESS)
		assert.Nil(t, err)

		org, err := srv.CreateSpace(usr.Ctx(), &cordiumv1.Space{
			Metadata: &metav1.Metadata{
				Name: fmt.Sprintf("%s.cordium", utilrand.GetRandomStringCanonical(8)),
			},
			Spec: &cordiumv1.Space_Spec{},
			Status: &cordiumv1.Space_Status{
				Type: cordiumv1.Space_Status_ORGANIZATION,
			},
		})
		assert.Nil(t, err)

		tmplReq := &cordiumv1.Template{
			Metadata: &metav1.Metadata{
				Name: fmt.Sprintf("%s.%s", utilrand.GetRandomStringCanonical(8), org.Metadata.Name),
			},
			Spec:   &cordiumv1.Template_Spec{},
			Status: &cordiumv1.Template_Status{},
		}

		tmpl, err := srv.CreateTemplate(usr.Ctx(), tmplReq)
		assert.Nil(t, err, "%+v", err)

		{

			prebuild, err := srv.BuildTemplate(usr.Ctx(), &cordiumv1.BuildTemplateRequest{
				TemplateRef: umetav1.GetObjectReference(tmpl),
			})
			assert.Nil(t, err, "%+v", err)

			assert.Equal(t, tmpl.Status.SpaceRef.Uid, prebuild.Status.SpaceRef.Uid)
			assert.Equal(t, 1, len(prebuild.Status.BuildInfo.Builds))
			assert.Equal(t, prebuild.Status.BuildInfo.CurrentRunningBuildID, prebuild.Status.BuildInfo.Builds[0].Id)

			ws, err := srv.octeliumC.CordiumC().GetWorkspace(ctx, &rmetav1.GetOptions{
				Name: fmt.Sprintf("build-%s-%s", prebuild.Metadata.Uid, prebuild.Status.BuildInfo.Builds[0].Id),
			})
			assert.Nil(t, err)

			assert.True(t, ws.Status.IsBuild)
			assert.Equal(t, ws.Metadata.SystemLabels["build-id"], prebuild.Status.BuildInfo.Builds[0].Id)
			assert.Equal(t, ws.Status.State, cordiumv1.Workspace_Status_INIT_REQUEST)
		}

		{

			prebuild, err := srv.BuildTemplate(usr.Ctx(), &cordiumv1.BuildTemplateRequest{
				TemplateRef: umetav1.GetObjectReference(tmpl),
			})
			assert.Nil(t, err, "%+v", err)

			assert.Equal(t, tmpl.Status.SpaceRef.Uid, prebuild.Status.SpaceRef.Uid)
			assert.Equal(t, 2, len(prebuild.Status.BuildInfo.Builds))
			assert.Equal(t, prebuild.Status.BuildInfo.CurrentRunningBuildID, prebuild.Status.BuildInfo.Builds[0].Id)

			{
				ws, err := srv.octeliumC.CordiumC().GetWorkspace(ctx, &rmetav1.GetOptions{
					Name: fmt.Sprintf("build-%s-%s", prebuild.Metadata.Uid, prebuild.Status.BuildInfo.Builds[0].Id),
				})
				assert.Nil(t, err)

				assert.True(t, ws.Status.IsBuild)
				assert.Equal(t, ws.Metadata.SystemLabels["build-id"], prebuild.Status.BuildInfo.Builds[0].Id)
				assert.Equal(t, ws.Status.State, cordiumv1.Workspace_Status_INIT_REQUEST)
			}

			{
				ws, err := srv.octeliumC.CordiumC().GetWorkspace(ctx, &rmetav1.GetOptions{
					Name: fmt.Sprintf("build-%s-%s", prebuild.Metadata.Uid, prebuild.Status.BuildInfo.Builds[1].Id),
				})
				assert.Nil(t, err)

				assert.True(t, ws.Status.IsBuild)
				assert.Equal(t, ws.Metadata.SystemLabels["build-id"], prebuild.Status.BuildInfo.Builds[1].Id)
				assert.Equal(t, ws.Status.State, cordiumv1.Workspace_Status_STOPPING_REQUEST)
			}
		}

	}

}

func TestCancelBuildTemplate(t *testing.T) {

	tst, err := otests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})
	fakeC := tst.C
	tstAllowAllOwnSpace(t, fakeC.OcteliumC)
	srv, err := NewServer(context.Background(), fakeC.OcteliumC)
	assert.Nil(t, err)
	adminSrv := admin.NewServer(&admin.Opts{
		OcteliumC:  fakeC.OcteliumC,
		IsEmbedded: true,
	})

	usr, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENTLESS)
	assert.Nil(t, err)

	org, err := srv.CreateSpace(usr.Ctx(), &cordiumv1.Space{
		Metadata: &metav1.Metadata{
			Name: fmt.Sprintf("%s.cordium", utilrand.GetRandomStringCanonical(8)),
		},
		Spec: &cordiumv1.Space_Spec{},
		Status: &cordiumv1.Space_Status{
			Type: cordiumv1.Space_Status_ORGANIZATION,
		},
	})
	assert.Nil(t, err, "%+v", err)

	tmpl, err := srv.CreateTemplate(usr.Ctx(), &cordiumv1.Template{
		Metadata: &metav1.Metadata{
			Name: fmt.Sprintf("%s.%s", utilrand.GetRandomStringCanonical(8), org.Metadata.Name),
		},
		Spec:   &cordiumv1.Template_Spec{},
		Status: &cordiumv1.Template_Status{},
	})
	assert.Nil(t, err, "%+v", err)

	t.Run("a Template with no BuildInfo is a no-op", func(t *testing.T) {
		tmpl.Status.BuildInfo = nil
		tmpl, err = srv.octeliumC.CordiumC().UpdateTemplate(context.Background(), tmpl)
		assert.Nil(t, err, "%+v", err)
		assert.Nil(t, tmpl.Status.BuildInfo)

		ret, err := srv.CancelBuildTemplate(usr.Ctx(), &cordiumv1.CancelBuildTemplateRequest{
			TemplateRef: umetav1.GetObjectReference(tmpl),
		})
		assert.Nil(t, err, "%+v", err)
		assert.Equal(t, tmpl.Metadata.Uid, ret.Metadata.Uid)
	})

	t.Run("a non-admin Member cannot cancel a build", func(t *testing.T) {
		usr2, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENTLESS)
		assert.Nil(t, err)

		_, err = srv.CreateMembership(usr.Ctx(), &cordiumv1.CreateMembershipRequest{
			SpaceRef: umetav1.GetObjectReference(org),
			UserType: &cordiumv1.CreateMembershipRequest_UserRef{
				UserRef: umetav1.GetObjectReference(usr2.Usr),
			},
		})
		assert.Nil(t, err, "%+v", err)

		_, err = srv.CancelBuildTemplate(usr2.Ctx(), &cordiumv1.CancelBuildTemplateRequest{
			TemplateRef: umetav1.GetObjectReference(tmpl),
		})
		assert.NotNil(t, err)
		assert.True(t, grpcerr.IsUnauthorized(err), "%+v", err)

		_, err = srv.BuildTemplate(usr2.Ctx(), &cordiumv1.BuildTemplateRequest{
			TemplateRef: umetav1.GetObjectReference(tmpl),
		})
		assert.NotNil(t, err)
		assert.True(t, grpcerr.IsUnauthorized(err), "%+v", err)
	})
}

type tstBuildCordiumC struct {
	rcordiumv1.ResourceServiceClient
	createWorkspaceErr error
}

func (c *tstBuildCordiumC) CreateWorkspace(ctx context.Context,
	ws *cordiumv1.Workspace, opts ...grpc.CallOption) (*cordiumv1.Workspace, error) {
	if c.createWorkspaceErr != nil {
		return nil, c.createWorkspaceErr
	}

	return c.ResourceServiceClient.CreateWorkspace(ctx, ws, opts...)
}

type tstBuildOcteliumC struct {
	octeliumc.ClientInterface
	cordiumC *tstBuildCordiumC
}

func (c *tstBuildOcteliumC) CordiumC() rcordiumv1.ResourceServiceClient {
	return c.cordiumC
}

func TestBuildRecovery(t *testing.T) {
	ctx := context.Background()

	tst, err := otests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})
	fakeC := tst.C
	tstAllowAllOwnSpace(t, fakeC.OcteliumC)

	cordiumC := &tstBuildCordiumC{
		ResourceServiceClient: fakeC.OcteliumC.CordiumC(),
	}
	srv, err := NewServer(ctx, &tstBuildOcteliumC{
		ClientInterface: fakeC.OcteliumC,
		cordiumC:        cordiumC,
	})
	assert.Nil(t, err)
	adminSrv := admin.NewServer(&admin.Opts{
		OcteliumC:  fakeC.OcteliumC,
		IsEmbedded: true,
	})

	usr, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENTLESS)
	assert.Nil(t, err)

	org, err := srv.CreateSpace(usr.Ctx(), &cordiumv1.Space{
		Metadata: &metav1.Metadata{
			Name: fmt.Sprintf("%s.cordium", utilrand.GetRandomStringCanonical(8)),
		},
		Spec: &cordiumv1.Space_Spec{},
	})
	assert.Nil(t, err, "%+v", err)

	tmpl, err := srv.CreateTemplate(usr.Ctx(), &cordiumv1.Template{
		Metadata: &metav1.Metadata{
			Name: fmt.Sprintf("%s.%s", utilrand.GetRandomStringCanonical(8), org.Metadata.Name),
		},
		Spec:   &cordiumv1.Template_Spec{},
		Status: &cordiumv1.Template_Status{},
	})
	assert.Nil(t, err, "%+v", err)

	build := func() (*cordiumv1.Template, error) {
		return srv.BuildTemplate(usr.Ctx(), &cordiumv1.BuildTemplateRequest{
			TemplateRef: umetav1.GetObjectReference(tmpl),
		})
	}

	cancel := func() (*cordiumv1.Template, error) {
		return srv.CancelBuildTemplate(usr.Ctx(), &cordiumv1.CancelBuildTemplateRequest{
			TemplateRef: umetav1.GetObjectReference(tmpl),
		})
	}

	deleteBuildWorkspace := func(tmpl *cordiumv1.Template) {
		_, err := fakeC.OcteliumC.CordiumC().DeleteWorkspace(ctx, &rmetav1.DeleteOptions{
			Name: fmt.Sprintf("build-%s-%s", tmpl.Metadata.Uid, tmpl.Status.BuildInfo.CurrentRunningBuildID),
		})
		assert.Nil(t, err, "%+v", err)
	}

	{
		ret, err := build()
		assert.Nil(t, err, "%+v", err)
		assert.NotEmpty(t, ret.Status.BuildInfo.CurrentRunningBuildID)
		deleteBuildWorkspace(ret)

		ret, err = cancel()
		assert.Nil(t, err, "%+v", err)
		assert.Empty(t, ret.Status.BuildInfo.CurrentRunningBuildID)
		assert.True(t, ret.Status.BuildInfo.Builds[0].IsCanceled)
		assert.Equal(t, cordiumv1.Template_Status_BuildInfo_Build_STATE_FAILED, ret.Status.BuildInfo.Builds[0].State)
		assert.True(t, ret.Status.BuildInfo.Builds[0].DoneAt.IsValid())
	}

	{
		ret, err := build()
		assert.Nil(t, err, "%+v", err)
		runID := ret.Status.BuildInfo.CurrentRunningBuildID
		deleteBuildWorkspace(ret)

		ret, err = build()
		assert.Nil(t, err, "%+v", err)
		assert.NotEqual(t, runID, ret.Status.BuildInfo.CurrentRunningBuildID)
		assert.Equal(t, runID, ret.Status.BuildInfo.Builds[1].Id)
		assert.True(t, ret.Status.BuildInfo.Builds[1].IsCanceled)
		assert.Equal(t, cordiumv1.Template_Status_BuildInfo_Build_STATE_FAILED, ret.Status.BuildInfo.Builds[1].State)
		assert.Equal(t, cordiumv1.Template_Status_BuildInfo_Build_STATE_RUNNING, ret.Status.BuildInfo.Builds[0].State)

		_, err = cancel()
		assert.Nil(t, err, "%+v", err)
	}

	{
		cordiumC.createWorkspaceErr = grpcutils.Internal("create error")
		_, err := build()
		assert.NotNil(t, err)
		cordiumC.createWorkspaceErr = nil

		ret, err := srv.GetTemplate(usr.Ctx(), &metav1.GetOptions{Uid: tmpl.Metadata.Uid})
		assert.Nil(t, err)
		assert.Empty(t, ret.Status.BuildInfo.CurrentRunningBuildID)
		assert.Equal(t, cordiumv1.Template_Status_BuildInfo_Build_STATE_FAILED, ret.Status.BuildInfo.Builds[0].State)

		ret, err = build()
		assert.Nil(t, err, "%+v", err)
		assert.NotEmpty(t, ret.Status.BuildInfo.CurrentRunningBuildID)
	}
}
