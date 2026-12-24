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
	"github.com/octelium/octelium/cluster/apiserver/apiserver/admin"
	"github.com/octelium/octelium/cluster/common/tests/tstuser"
	"github.com/octelium/octelium/pkg/apiutils/umetav1"
	"github.com/octelium/octelium/pkg/common/pbutils"
	"github.com/octelium/octelium/pkg/grpcerr"
	"github.com/octelium/octelium/pkg/utils/utilrand"
	"github.com/stretchr/testify/assert"
)

func TestMembership(t *testing.T) {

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

		memList, err := srv.ListMembership(usr.Ctx(), &cordiumv1.ListMembershipOptions{
			SpaceRef: umetav1.GetObjectReference(org),
		})
		assert.Nil(t, err)
		assert.Equal(t, 1, len(memList.Items))
		assert.Equal(t, org.Metadata.Uid, memList.Items[0].Status.SpaceRef.Uid)
		assert.Equal(t, usr.Usr.Metadata.Uid, memList.Items[0].Status.UserRef.Uid)
		assert.Equal(t, cordiumv1.Membership_Spec_OWNER, memList.Items[0].Spec.Role)
		memOwner := memList.Items[0]

		usr2, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENTLESS)
		assert.Nil(t, err)

		mem, err := srv.CreateMembership(usr.Ctx(), &cordiumv1.CreateMembershipRequest{
			SpaceRef: umetav1.GetObjectReference(org),
			UserType: &cordiumv1.CreateMembershipRequest_UserRef{
				UserRef: umetav1.GetObjectReference(usr2.Usr),
			},
		})
		assert.Nil(t, err)

		assert.Equal(t, cordiumv1.Membership_Spec_USER, mem.Spec.Role)

		_, err = srv.DeleteMembership(usr2.Ctx(), &metav1.DeleteOptions{
			Uid: mem.Metadata.Uid,
		})
		assert.NotNil(t, err)
		assert.True(t, grpcerr.IsUnauthorized(err))

		{
			memClone := pbutils.Clone(mem).(*cordiumv1.Membership)
			memClone.Spec.Role = cordiumv1.Membership_Spec_ADMIN
			_, err = srv.UpdateMembership(usr2.Ctx(), memClone)
			assert.NotNil(t, err)
			assert.True(t, grpcerr.IsUnauthorized(err))
		}

		{
			memClone := pbutils.Clone(mem).(*cordiumv1.Membership)
			memClone.Spec.Role = cordiumv1.Membership_Spec_OWNER
			_, err = srv.UpdateMembership(usr2.Ctx(), memClone)
			assert.NotNil(t, err)
			assert.True(t, grpcerr.IsUnauthorized(err))
		}

		{
			mem.Spec.Role = cordiumv1.Membership_Spec_ADMIN
			mem, err = srv.UpdateMembership(usr.Ctx(), mem)
			assert.Nil(t, err, "%+v", err)
		}

		usr3, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENTLESS)
		assert.Nil(t, err)

		mem2, err := srv.CreateMembership(usr.Ctx(), &cordiumv1.CreateMembershipRequest{
			SpaceRef: umetav1.GetObjectReference(org),
			UserType: &cordiumv1.CreateMembershipRequest_UserRef{
				UserRef: umetav1.GetObjectReference(usr3.Usr),
			},
		})
		assert.Nil(t, err)

		_, err = srv.DeleteMembership(usr2.Ctx(), &metav1.DeleteOptions{
			Uid: mem2.Metadata.Uid,
		})
		assert.Nil(t, err, "%+v", err)

		_, err = srv.DeleteMembership(usr2.Ctx(), &metav1.DeleteOptions{
			Uid: memOwner.Metadata.Uid,
		})
		assert.NotNil(t, err)
		assert.True(t, grpcerr.IsUnauthorized(err))

		mem.Spec.Role = cordiumv1.Membership_Spec_OWNER
		mem, err = srv.UpdateMembership(usr.Ctx(), mem)
		assert.Nil(t, err)

		/*
			_, err = srv.DeleteMembership(usr2.Ctx(), &rmetav1.DeleteOptions{
				Uid: memOwner.Metadata.Uid,
			})
			assert.Nil(t, err)
		*/

		/*
			_, err = srv.DeleteSpace(usr.Ctx(), &rmetav1.DeleteOptions{
				Uid: org.Metadata.Uid,
			})
			assert.NotNil(t, err, "%+v", err)
			assert.True(t, grpcerr.IsUnauthorized(err), "%+v", err)

		*/

		_, err = srv.DeleteSpace(usr2.Ctx(), &metav1.DeleteOptions{
			Uid: org.Metadata.Uid,
		})
		assert.Nil(t, err, "%+v", err)
	}
}

func TestCreateMembershipSpaceRef(t *testing.T) {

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

	newUser := func() *tstuser.User {
		usr, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENTLESS)
		assert.Nil(t, err)
		return usr
	}

	newSpace := func(usr *tstuser.User) *cordiumv1.Space {
		org, err := srv.CreateSpace(usr.Ctx(), &cordiumv1.Space{
			Metadata: &metav1.Metadata{
				Name: fmt.Sprintf("%s.cordium", utilrand.GetRandomStringCanonical(8)),
			},
			Spec: &cordiumv1.Space_Spec{},
		})
		assert.Nil(t, err)
		return org
	}

	usr := newUser()
	victim := newUser()
	target := newUser()

	org := newSpace(usr)
	orgVictim := newSpace(victim)

	create := func(spaceRef *metav1.ObjectReference, target *tstuser.User) (*cordiumv1.Membership, error) {
		return srv.CreateMembership(usr.Ctx(), &cordiumv1.CreateMembershipRequest{
			SpaceRef: spaceRef,
			UserType: &cordiumv1.CreateMembershipRequest_UserRef{
				UserRef: umetav1.GetObjectReference(target.Usr),
			},
			Role: cordiumv1.CreateMembershipRequest_ADMIN,
		})
	}

	_, err = create(&metav1.ObjectReference{
		Name: org.Metadata.Name,
		Uid:  orgVictim.Metadata.Uid,
	}, target)
	assert.NotNil(t, err)
	assert.True(t, grpcerr.IsInvalidArg(err), "%+v", err)

	_, err = create(&metav1.ObjectReference{
		Name: orgVictim.Metadata.Name,
		Uid:  org.Metadata.Uid,
	}, target)
	assert.NotNil(t, err)

	for _, spaceRef := range []*metav1.ObjectReference{
		{Name: orgVictim.Metadata.Name},
		{Uid: orgVictim.Metadata.Uid},
	} {
		_, err = create(spaceRef, target)
		assert.NotNil(t, err)
		assert.True(t, grpcerr.IsUnauthorized(err), "%+v", err)
	}

	memList, err := srv.ListMembership(victim.Ctx(), &cordiumv1.ListMembershipOptions{
		SpaceRef: umetav1.GetObjectReference(orgVictim),
	})
	assert.Nil(t, err)
	assert.Equal(t, 1, len(memList.Items))

	for _, spaceRef := range []*metav1.ObjectReference{
		{Name: org.Metadata.Name},
		{Uid: org.Metadata.Uid},
		umetav1.GetObjectReference(org),
	} {
		mem, err := create(spaceRef, newUser())
		assert.Nil(t, err, "%+v", err)
		assert.Equal(t, org.Metadata.Uid, mem.Status.SpaceRef.Uid)
	}
}

func TestUpdateMembershipOwner(t *testing.T) {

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

	newUser := func() *tstuser.User {
		usr, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENTLESS)
		assert.Nil(t, err)
		return usr
	}

	creator := newUser()
	owner := newUser()
	mbrAdmin := newUser()

	org, err := srv.CreateSpace(creator.Ctx(), &cordiumv1.Space{
		Metadata: &metav1.Metadata{
			Name: fmt.Sprintf("%s.cordium", utilrand.GetRandomStringCanonical(8)),
		},
		Spec: &cordiumv1.Space_Spec{},
	})
	assert.Nil(t, err)

	create := func(usr *tstuser.User, role cordiumv1.CreateMembershipRequest_Role) *cordiumv1.Membership {
		mem, err := srv.CreateMembership(creator.Ctx(), &cordiumv1.CreateMembershipRequest{
			SpaceRef: umetav1.GetObjectReference(org),
			UserType: &cordiumv1.CreateMembershipRequest_UserRef{
				UserRef: umetav1.GetObjectReference(usr.Usr),
			},
			Role: role,
		})
		assert.Nil(t, err, "%+v", err)
		return mem
	}

	update := func(usr *tstuser.User, mem *cordiumv1.Membership,
		role cordiumv1.Membership_Spec_Role) (*cordiumv1.Membership, error) {
		mem = pbutils.Clone(mem).(*cordiumv1.Membership)
		mem.Spec.Role = role
		return srv.UpdateMembership(usr.Ctx(), mem)
	}

	memOwner := create(owner, cordiumv1.CreateMembershipRequest_OWNER)
	memAdmin := create(mbrAdmin, cordiumv1.CreateMembershipRequest_ADMIN)

	for _, role := range []cordiumv1.Membership_Spec_Role{
		cordiumv1.Membership_Spec_USER,
		cordiumv1.Membership_Spec_ADMIN,
	} {
		_, err = update(mbrAdmin, memOwner, role)
		assert.NotNil(t, err)
		assert.True(t, grpcerr.IsUnauthorized(err), "%+v", err)
	}

	_, err = update(mbrAdmin, memAdmin, cordiumv1.Membership_Spec_OWNER)
	assert.NotNil(t, err)
	assert.True(t, grpcerr.IsUnauthorized(err), "%+v", err)

	memOwner, err = srv.GetMembership(creator.Ctx(), &metav1.GetOptions{Uid: memOwner.Metadata.Uid})
	assert.Nil(t, err)
	assert.Equal(t, cordiumv1.Membership_Spec_OWNER, memOwner.Spec.Role)

	memOwner, err = update(creator, memOwner, cordiumv1.Membership_Spec_USER)
	assert.Nil(t, err, "%+v", err)
	assert.Equal(t, cordiumv1.Membership_Spec_USER, memOwner.Spec.Role)

	memOwner, err = update(mbrAdmin, memOwner, cordiumv1.Membership_Spec_ADMIN)
	assert.Nil(t, err, "%+v", err)
	assert.Equal(t, cordiumv1.Membership_Spec_ADMIN, memOwner.Spec.Role)
}

func tstSetOwnSpaceRules(t *testing.T, octeliumC octeliumc.ClientInterface,
	rules ...*cordiumv1.ClusterConfig_Spec_Space_Ownership_Rule) {
	ctx := context.Background()
	cc, err := octeliumC.CordiumV1Utils().GetClusterConfig(ctx)
	assert.Nil(t, err)

	cc.Spec.Space = &cordiumv1.ClusterConfig_Spec_Space{
		Ownership: &cordiumv1.ClusterConfig_Spec_Space_Ownership{
			Rules: rules,
		},
	}

	_, err = octeliumC.CordiumC().UpdateClusterConfig(ctx, cc)
	assert.Nil(t, err)
}

func tstOwnSpaceRule(effect cordiumv1.ClusterConfig_Spec_Space_Ownership_Rule_Effect,
	match string) *cordiumv1.ClusterConfig_Spec_Space_Ownership_Rule {
	return &cordiumv1.ClusterConfig_Spec_Space_Ownership_Rule{
		Effect: effect,
		Condition: &cordiumv1.Condition{
			Type: &cordiumv1.Condition_Match{
				Match: match,
			},
		},
	}
}

func TestMembershipOwnershipEligibility(t *testing.T) {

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

	newUser := func() *tstuser.User {
		usr, err := tstuser.NewUserWithType(fakeC.OcteliumC, adminSrv, nil, nil, corev1.User_Spec_HUMAN, corev1.Session_Status_CLIENTLESS)
		assert.Nil(t, err)
		return usr
	}

	owner := newUser()
	eligible := newUser()
	excluded := newUser()

	org, err := srv.CreateSpace(owner.Ctx(), &cordiumv1.Space{
		Metadata: &metav1.Metadata{
			Name: fmt.Sprintf("%s.cordium", utilrand.GetRandomStringCanonical(8)),
		},
		Spec: &cordiumv1.Space_Spec{},
	})
	assert.Nil(t, err)

	create := func(usr *tstuser.User, role cordiumv1.CreateMembershipRequest_Role) (*cordiumv1.Membership, error) {
		return srv.CreateMembership(owner.Ctx(), &cordiumv1.CreateMembershipRequest{
			SpaceRef: umetav1.GetObjectReference(org),
			UserType: &cordiumv1.CreateMembershipRequest_UserRef{
				UserRef: umetav1.GetObjectReference(usr.Usr),
			},
			Role: role,
		})
	}

	tstSetOwnSpaceRules(t, fakeC.OcteliumC,
		tstOwnSpaceRule(cordiumv1.ClusterConfig_Spec_Space_Ownership_Rule_ALLOW,
			fmt.Sprintf(`ctx.user.metadata.name == "%s"`, eligible.Usr.Metadata.Name)))

	_, err = create(excluded, cordiumv1.CreateMembershipRequest_OWNER)
	assert.NotNil(t, err)
	assert.True(t, grpcerr.IsUnauthorized(err), "%+v", err)

	mem, err := create(eligible, cordiumv1.CreateMembershipRequest_OWNER)
	assert.Nil(t, err, "%+v", err)
	assert.Equal(t, cordiumv1.Membership_Spec_OWNER, mem.Spec.Role)

	mem, err = create(excluded, cordiumv1.CreateMembershipRequest_USER)
	assert.Nil(t, err, "%+v", err)

	mem.Spec.Role = cordiumv1.Membership_Spec_OWNER
	_, err = srv.UpdateMembership(owner.Ctx(), mem)
	assert.NotNil(t, err)
	assert.True(t, grpcerr.IsUnauthorized(err), "%+v", err)
}
