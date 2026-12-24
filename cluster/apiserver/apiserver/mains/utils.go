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
	"slices"
	"strings"
	"time"

	"github.com/octelium/cordium/cluster/apiserver/apiserver/commonw"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/apis/main/metav1"
	"github.com/octelium/octelium/cluster/apiserver/apiserver/serr"
	"github.com/octelium/octelium/cluster/common/apivalidation"
	"github.com/octelium/octelium/cluster/common/grpcutils"
	"github.com/octelium/octelium/cluster/common/userctx"
	"github.com/octelium/octelium/pkg/apiutils/umetav1"
	"github.com/octelium/octelium/pkg/grpcerr"
	"go.uber.org/zap"
)

func (s *Server) getSpaceFromSpaceRef(ctx context.Context, spaceRef *metav1.ObjectReference) (*cordiumv1.Space, error) {
	if spaceRef == nil {
		return nil, grpcutils.InvalidArg("SpaceRef is not provided")
	}

	spaceRef = getFullResourceRefSpace(ctx, spaceRef)

	if err := apivalidation.CheckGetOptions(
		apivalidation.ObjectReferenceToGetOptions(spaceRef),
		&apivalidation.CheckGetOptionsOpts{
			ParentsMust: 1,
		}); err != nil {
		return nil, err
	}

	org, err := s.octeliumC.CordiumC().GetSpace(ctx, apivalidation.ObjectReferenceToRGetOptions(spaceRef))
	if err != nil {
		return nil, serr.K8sNotFoundOrInternalWithErr(err)
	}

	if spaceRef.Uid != "" && spaceRef.Uid != org.Metadata.Uid {
		return nil, grpcutils.InvalidArg("The name and UID of the SpaceRef do not match")
	}

	return org, nil
}

func (s *Server) getMemberSpaceFromSpaceRef(ctx context.Context, spaceRef *metav1.ObjectReference) (*cordiumv1.Space, error) {
	org, err := s.getSpaceFromSpaceRef(ctx, spaceRef)
	if err != nil {
		return nil, err
	}

	if err := commonw.CheckIsMember(ctx, s.octeliumC, umetav1.GetObjectReference(org)); err != nil {
		return nil, err
	}

	return org, nil
}

const maxResourceChangedAttempts = 6

func retryOnResourceChanged(ctx context.Context, fn func() error) error {
	var err error
	for i := range maxResourceChangedAttempts {
		if err = fn(); err == nil || !grpcerr.IsResourceChanged(err) {
			return err
		}

		zap.L().Debug("The resource has been concurrently changed. Trying again...",
			zap.Int("attempt", i+1), zap.Error(err))

		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(i+1) * 50 * time.Millisecond):
		}
	}

	return err
}

func (s *Server) checkIsResourceOwnerOrSpaceOwner(ctx context.Context, resourceUserRef *metav1.ObjectReference, spaceRef *metav1.ObjectReference) error {
	i, err := commonw.GetUserCtx(ctx)
	if err != nil {
		return err
	}

	// get the membership since the resource owner could have been removed from the Space
	if _, err := commonw.GetMembershipBySpace(ctx, s.octeliumC, spaceRef); err != nil {
		if grpcerr.IsNotFound(err) {
			return serr.Unauthorized("The User is not a Member in this Space")
		}
		return err
	}

	if resourceUserRef != nil && resourceUserRef.Uid == i.User.Metadata.Uid {
		return nil
	}

	zap.L().Debug("checking if member is owner of Space")

	return commonw.CheckIsMemberOwner(ctx, s.octeliumC, spaceRef)
}

func (s *Server) checkResourceDefault(rsc umetav1.ResourceObjectI) error {
	if rsc == nil || rsc.GetMetadata() == nil || rsc.GetMetadata().Name == "" {
		return grpcutils.InvalidArg("Resource name is not set")
	}

	if !strings.HasPrefix(rsc.GetMetadata().Name, "default.") {
		return grpcutils.InvalidArg("This resource is not a default resource")
	}

	return nil
}

func getFullGetOptionsSpaceChild(ctx context.Context, req *metav1.GetOptions) *metav1.GetOptions {
	if req == nil || req.Name == "" {
		return req
	}

	if isNameFQDN(req.Name, 2) {
		return req
	}
	if isNameFQDN(req.Name, 0) {
		req.Name = fmt.Sprintf("%s.default", req.Name)
	}

	i, err := commonw.GetUserCtx(ctx)
	if err != nil {
		return req
	}

	req.Name = getFullGetOptionsUserCtx(i, req.Name, 2)
	return req
}

func getFullDeleteOptionsSpaceChild(ctx context.Context, req *metav1.DeleteOptions) *metav1.DeleteOptions {
	if req == nil || req.Name == "" {
		return req
	}

	if isNameFQDN(req.Name, 2) {
		return req
	}
	if isNameFQDN(req.Name, 0) {
		req.Name = fmt.Sprintf("%s.default", req.Name)
	}

	i, err := commonw.GetUserCtx(ctx)
	if err != nil {
		return req
	}

	req.Name = getFullGetOptionsUserCtx(i, req.Name, 2)
	return req
}

func getFullNamResourceSpaceChild(ctx context.Context, req umetav1.ResourceObjectI) umetav1.ResourceObjectI {
	if req == nil || req.GetMetadata() == nil || req.GetMetadata().Name == "" {
		return req
	}

	if isNameFQDN(req.GetMetadata().Name, 2) {
		return req
	}
	if isNameFQDN(req.GetMetadata().Name, 0) {
		req.GetMetadata().Name = fmt.Sprintf("%s.default", req.GetMetadata().Name)
	}

	i, err := commonw.GetUserCtx(ctx)
	if err != nil {
		return req
	}

	req.GetMetadata().Name = getFullGetOptionsUserCtx(i, req.GetMetadata().Name, 2)
	return req
}

func getFullNamResourceRefSpaceChild(ctx context.Context, req *metav1.ObjectReference) *metav1.ObjectReference {
	if req == nil || req.Name == "" {
		return req
	}

	if isNameFQDN(req.Name, 2) {
		return req
	}
	if isNameFQDN(req.Name, 0) {
		req.Name = fmt.Sprintf("%s.default", req.Name)
	}

	i, err := commonw.GetUserCtx(ctx)
	if err != nil {
		return req
	}

	req.Name = getFullGetOptionsUserCtx(i, req.Name, 2)
	return req
}

func getFullGetOptionsUserCtx(i *userctx.UserCtx, name string, parents int) string {
	args := strings.Split(name, ".")

	switch {
	case len(args) == parents:
		return fmt.Sprintf("%s.%s", name, i.User.Metadata.Name)
	default:
		return name
	}
}

func isNameFQDN(name string, parents int) bool {
	args := strings.Split(name, ".")

	return len(args) == parents+1
}

type reqSpaceResource struct {
	name  string
	space string
}

func parseSpaceResource(arg string) (*reqSpaceResource, error) {
	args := strings.Split(arg, ".")
	if len(args) != 3 || slices.Contains(args, "") {
		return nil, serr.InvalidArg("Invalid requested name: %s", arg)
	}
	return &reqSpaceResource{
		name:  args[0],
		space: fmt.Sprintf("%s.%s", args[1], args[2]),
	}, nil
}

func getFullNameGetOptionsUserChild(ctx context.Context, req *metav1.GetOptions) *metav1.GetOptions {
	if req == nil || req.Name == "" {
		return req
	}

	if isNameFQDN(req.Name, 1) {
		return req
	}

	i, err := commonw.GetUserCtx(ctx)
	if err != nil {
		return req
	}

	req.Name = getFullGetOptionsUserCtx(i, req.Name, 1)
	return req
}

func getFullNameDeleteOptionsUserChild(ctx context.Context, req *metav1.DeleteOptions) *metav1.DeleteOptions {
	if req == nil || req.Name == "" {
		return req
	}

	if isNameFQDN(req.Name, 1) {
		return req
	}

	i, err := commonw.GetUserCtx(ctx)
	if err != nil {
		return req
	}

	req.Name = getFullGetOptionsUserCtx(i, req.Name, 1)
	return req
}

func getFullNamResourceUserChild(ctx context.Context, req umetav1.ResourceObjectI) umetav1.ResourceObjectI {
	if req == nil || req.GetMetadata() == nil || req.GetMetadata().Name == "" {
		return req
	}

	if isNameFQDN(req.GetMetadata().Name, 1) {
		return req
	}

	i, err := commonw.GetUserCtx(ctx)
	if err != nil {
		return req
	}

	req.GetMetadata().Name = getFullGetOptionsUserCtx(i, req.GetMetadata().Name, 1)
	return req
}

func getFullNamResourceUserChildWithUserCtx(i *userctx.UserCtx, req umetav1.ResourceObjectI) umetav1.ResourceObjectI {
	if req == nil || req.GetMetadata() == nil || req.GetMetadata().Name == "" {
		return req
	}

	if isNameFQDN(req.GetMetadata().Name, 1) {
		return req
	}

	req.GetMetadata().Name = getFullGetOptionsUserCtx(i, req.GetMetadata().Name, 1)
	return req
}

func getFullNamResourceSpace(ctx context.Context, req *cordiumv1.Space) *cordiumv1.Space {
	if req == nil || req.GetMetadata() == nil || req.GetMetadata().Name == "" {
		return req
	}

	if isNameFQDN(req.GetMetadata().Name, 1) {
		return req
	}

	i, err := commonw.GetUserCtx(ctx)
	if err != nil {
		return req
	}

	req.GetMetadata().Name = getFullGetOptionsUserCtx(i, req.GetMetadata().Name, 1)
	return req
}

func getFullGetOptionsSpace(ctx context.Context, req *metav1.GetOptions) *metav1.GetOptions {
	if req == nil || req.Name == "" {
		return req
	}

	if isNameFQDN(req.Name, 1) {
		return req
	}

	i, err := commonw.GetUserCtx(ctx)
	if err != nil {
		return req
	}

	req.Name = getFullGetOptionsUserCtx(i, req.Name, 1)
	return req
}

func getFullResourceRefSpace(ctx context.Context, req *metav1.ObjectReference) *metav1.ObjectReference {
	if req == nil || req.Name == "" {
		return req
	}

	if isNameFQDN(req.Name, 1) {
		return req
	}

	i, err := commonw.GetUserCtx(ctx)
	if err != nil {
		return req
	}

	req.Name = getFullGetOptionsUserCtx(i, req.Name, 1)
	return req
}
