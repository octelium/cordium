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
)

func TestSpace(t *testing.T) {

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
		assert.Equal(t, org.Status.Type, cordiumv1.Space_Status_ORGANIZATION)

		{
			org.Spec.Runtime = &cordiumv1.Space_Spec_Runtime{
				EnvVars: []*cordiumv1.Workspace_Spec_Runtime_EnvVar{
					{
						Key: "key1",
						Type: &cordiumv1.Workspace_Spec_Runtime_EnvVar_Value{
							Value: "val1",
						},
					},
				},
			}

			org2, err := srv.UpdateSpace(usr.Ctx(), org)
			assert.Nil(t, err, "%+v", err)
			assert.True(t, pbutils.IsEqual(org.Spec, org2.Spec))
		}
		{
			_, err := srv.LeaveSpace(usr.Ctx(), &cordiumv1.LeaveSpaceRequest{
				SpaceRef: umetav1.GetObjectReference(org),
			})

			assert.NotNil(t, err)
			assert.True(t, grpcerr.IsUnauthorized(err), "%+v", err)
		}

		{
			_, err := srv.CreateSpace(usr.Ctx(), &cordiumv1.Space{
				Metadata: &metav1.Metadata{
					Name: (org.Metadata.Name),
				},
				Spec: &cordiumv1.Space_Spec{},
				Status: &cordiumv1.Space_Status{
					Type: cordiumv1.Space_Status_ORGANIZATION,
				},
			})
			assert.NotNil(t, err)
			assert.True(t, grpcerr.AlreadyExists(err))
		}

		memList, err := srv.ListMembership(usr.Ctx(), &cordiumv1.ListMembershipOptions{
			SpaceRef: umetav1.GetObjectReference(org),
		})
		assert.Nil(t, err, "%+v", err)
		assert.Equal(t, 1, len(memList.Items))
		assert.Equal(t, org.Metadata.Uid, memList.Items[0].Status.SpaceRef.Uid)
		assert.Equal(t, usr.Usr.Metadata.Uid, memList.Items[0].Status.UserRef.Uid)
		assert.Equal(t, cordiumv1.Membership_Spec_OWNER, memList.Items[0].Spec.Role)

		usr2, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENTLESS)
		assert.Nil(t, err)

		_, err = srv.GetSpace(usr2.Ctx(), &metav1.GetOptions{
			Uid: org.Metadata.Uid,
		})
		assert.NotNil(t, err)
		assert.True(t, grpcerr.IsUnauthorized(err))

		_, err = srv.DeleteSpace(usr2.Ctx(), &metav1.DeleteOptions{
			Uid: org.Metadata.Uid,
		})
		assert.NotNil(t, err)
		assert.True(t, grpcerr.IsUnauthorized(err))

		_, err = srv.GetSpace(usr.Ctx(), &metav1.GetOptions{
			Uid: org.Metadata.Uid,
		})
		assert.Nil(t, err)

		_, err = srv.DeleteSpace(usr.Ctx(), &metav1.DeleteOptions{
			Uid: org.Metadata.Uid,
		})
		assert.Nil(t, err, "%+v", err)
	}

	t.Run("short name", func(t *testing.T) {
		usr, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENTLESS)
		assert.Nil(t, err)

		name := utilrand.GetRandomStringCanonical(8)
		org, err := srv.CreateSpace(usr.Ctx(), &cordiumv1.Space{
			Metadata: &metav1.Metadata{
				Name: name,
			},
			Spec: &cordiumv1.Space_Spec{},
			Status: &cordiumv1.Space_Status{
				Type: cordiumv1.Space_Status_USER,
			},
		})
		assert.Nil(t, err)
		assert.Equal(t, org.Status.Type, cordiumv1.Space_Status_USER)

		assert.Equal(t, fmt.Sprintf("%s.%s", name, usr.Usr.Metadata.Name), org.Metadata.Name)

		_, err = srv.GetTemplate(usr.Ctx(), &metav1.GetOptions{
			Name: fmt.Sprintf("default.%s", org.Metadata.Name),
		})
		assert.Nil(t, err)
	})
}

func TestDoCanOwnSpaceDenyRules(t *testing.T) {
	ctx := context.Background()

	tst, err := otests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})
	srv, err := NewServer(ctx, tst.C.OcteliumC)
	assert.Nil(t, err)

	const allow = cordiumv1.ClusterConfig_Spec_Space_Ownership_Rule_ALLOW
	const deny = cordiumv1.ClusterConfig_Spec_Space_Ownership_Rule_DENY

	allowAll := &cordiumv1.ClusterConfig_Spec_Space_Ownership_Rule{
		Effect: allow,
		Condition: &cordiumv1.Condition{
			Type: &cordiumv1.Condition_MatchAny{
				MatchAny: true,
			},
		},
	}

	usr := &corev1.User{
		Metadata: &metav1.Metadata{
			Name: "usr1",
		},
		Spec: &corev1.User_Spec{},
	}

	for _, tc := range []struct {
		name  string
		rules []*cordiumv1.ClusterConfig_Spec_Space_Ownership_Rule
		res   bool
	}{
		{"no rules", nil, false},
		{"allowed", []*cordiumv1.ClusterConfig_Spec_Space_Ownership_Rule{allowAll}, true},
		{"unmatched deny", []*cordiumv1.ClusterConfig_Spec_Space_Ownership_Rule{
			allowAll, tstOwnSpaceRule(deny, `ctx.user.metadata.name == "usr2"`)}, true},
		{"matched deny", []*cordiumv1.ClusterConfig_Spec_Space_Ownership_Rule{
			allowAll, tstOwnSpaceRule(deny, `ctx.user.metadata.name == "usr1"`)}, false},
		{"invalid deny", []*cordiumv1.ClusterConfig_Spec_Space_Ownership_Rule{
			allowAll, tstOwnSpaceRule(deny, `ctx.user.metadata.name ==`)}, false},
		{"invalid allow", []*cordiumv1.ClusterConfig_Spec_Space_Ownership_Rule{
			tstOwnSpaceRule(allow, `ctx.user.metadata.name ==`)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.res, srv.doCanOwnSpace(ctx, &cordiumv1.Space{
				Metadata: &metav1.Metadata{},
			}, usr, &cordiumv1.ClusterConfig{
				Spec: &cordiumv1.ClusterConfig_Spec{
					Space: &cordiumv1.ClusterConfig_Spec_Space{
						Ownership: &cordiumv1.ClusterConfig_Spec_Space_Ownership{
							Rules: tc.rules,
						},
					},
				},
			}))
		})
	}
}

func TestMemberSpaceFromSpaceRef(t *testing.T) {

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
	usrOther, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENTLESS)
	assert.Nil(t, err)

	spcName := utilrand.GetRandomStringCanonical(8)
	spc, err := srv.CreateSpace(usr.Ctx(), &cordiumv1.Space{
		Metadata: &metav1.Metadata{
			Name: spcName,
		},
		Spec: &cordiumv1.Space_Spec{},
	})
	assert.Nil(t, err, "%+v", err)
	assert.Equal(t, cordiumv1.Space_Status_USER, spc.Status.Type)

	for _, ref := range []*metav1.ObjectReference{
		{Uid: spc.Metadata.Uid},
		{Name: spc.Metadata.Name},
		{Name: spcName},
		umetav1.GetObjectReference(spc),
	} {
		res, err := srv.getMemberSpaceFromSpaceRef(usr.Ctx(), ref)
		assert.Nil(t, err, "%+v", err)
		assert.Equal(t, spc.Metadata.Uid, res.Metadata.Uid)
	}

	tmplList, err := srv.ListTemplate(usr.Ctx(), &cordiumv1.ListTemplateOptions{
		SpaceRef: &metav1.ObjectReference{Uid: spc.Metadata.Uid},
	})
	assert.Nil(t, err, "%+v", err)
	assert.Equal(t, 1, len(tmplList.Items))

	for _, ref := range []*metav1.ObjectReference{
		{Uid: spc.Metadata.Uid},
		{Name: spc.Metadata.Name},
	} {
		_, err := srv.getMemberSpaceFromSpaceRef(usrOther.Ctx(), ref)
		assert.NotNil(t, err)
		assert.True(t, grpcerr.IsUnauthorized(err), "%+v", err)
	}

	for _, ref := range []*metav1.ObjectReference{
		nil,
		{},
		{Uid: "invalid"},
		{Name: spc.Metadata.Name, Uid: vutils.UUIDv4()},
	} {
		_, err := srv.getMemberSpaceFromSpaceRef(usr.Ctx(), ref)
		assert.NotNil(t, err)
		assert.True(t, grpcerr.IsInvalidArg(err), "%+v", err)
	}
}

func TestListSpaceMember(t *testing.T) {

	ctx := context.Background()

	tst, err := otests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})
	fakeC := tst.C
	tstAllowAllOwnSpace(t, fakeC.OcteliumC)
	srv, err := NewServer(ctx, fakeC.OcteliumC)
	assert.Nil(t, err)
	adminSrv := admin.NewServer(&admin.Opts{
		OcteliumC:  fakeC.OcteliumC,
		IsEmbedded: true,
	})

	owner, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENTLESS)
	assert.Nil(t, err)
	usr, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENTLESS)
	assert.Nil(t, err)

	var orgs []*cordiumv1.Space
	for range 3 {
		org, err := srv.CreateSpace(owner.Ctx(), &cordiumv1.Space{
			Metadata: &metav1.Metadata{
				Name: fmt.Sprintf("%s.cordium", utilrand.GetRandomStringCanonical(8)),
			},
			Spec: &cordiumv1.Space_Spec{},
		})
		assert.Nil(t, err)

		_, err = srv.CreateMembership(owner.Ctx(), &cordiumv1.CreateMembershipRequest{
			SpaceRef: umetav1.GetObjectReference(org),
			UserType: &cordiumv1.CreateMembershipRequest_UserRef{
				UserRef: umetav1.GetObjectReference(usr.Usr),
			},
		})
		assert.Nil(t, err, "%+v", err)
		orgs = append(orgs, org)
	}

	usrSpc, err := srv.CreateSpace(usr.Ctx(), &cordiumv1.Space{
		Metadata: &metav1.Metadata{
			Name: utilrand.GetRandomStringCanonical(8),
		},
		Spec: &cordiumv1.Space_Spec{},
	})
	assert.Nil(t, err)

	list := func(typ cordiumv1.Space_Status_Type, common *metav1.CommonListOptions) *cordiumv1.SpaceList {
		ret, err := srv.ListSpace(usr.Ctx(), &cordiumv1.ListSpaceOptions{
			Mode:   cordiumv1.ListSpaceOptions_MODE_MEMBER,
			Type:   typ,
			Common: common,
		})
		assert.Nil(t, err, "%+v", err)
		return ret
	}

	assert.Equal(t, 4, len(list(cordiumv1.Space_Status_SPACE_TYPE_UNSET, nil).Items))
	assert.Equal(t, 3, len(list(cordiumv1.Space_Status_ORGANIZATION, nil).Items))

	usrSpcList := list(cordiumv1.Space_Status_USER, nil)
	assert.Equal(t, 1, len(usrSpcList.Items))
	assert.Equal(t, usrSpc.Metadata.Uid, usrSpcList.Items[0].Metadata.Uid)

	{
		ret := list(cordiumv1.Space_Status_ORGANIZATION, &metav1.CommonListOptions{ItemsPerPage: 2})
		assert.Equal(t, 2, len(ret.Items))
		assert.Equal(t, uint32(3), ret.ListResponseMeta.TotalCount)
		assert.True(t, ret.ListResponseMeta.HasMore)

		ret = list(cordiumv1.Space_Status_ORGANIZATION, &metav1.CommonListOptions{ItemsPerPage: 2, Page: 1})
		assert.Equal(t, 1, len(ret.Items))
		assert.False(t, ret.ListResponseMeta.HasMore)

		_, err := srv.ListSpace(usr.Ctx(), &cordiumv1.ListSpaceOptions{
			Mode:   cordiumv1.ListSpaceOptions_MODE_MEMBER,
			Type:   cordiumv1.Space_Status_ORGANIZATION,
			Common: &metav1.CommonListOptions{ItemsPerPage: 2, Page: 2},
		})
		assert.NotNil(t, err)
		assert.True(t, grpcerr.IsNotFound(err), "%+v", err)
	}

	_, err = fakeC.OcteliumC.CordiumC().DeleteSpace(ctx, &rmetav1.DeleteOptions{Uid: orgs[0].Metadata.Uid})
	assert.Nil(t, err)

	assert.Equal(t, 3, len(list(cordiumv1.Space_Status_SPACE_TYPE_UNSET, nil).Items))
	assert.Equal(t, 2, len(list(cordiumv1.Space_Status_ORGANIZATION, nil).Items))
}
