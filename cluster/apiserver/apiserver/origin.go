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

package apiserver

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/octelium/cordium/cluster/common/octeliumc"
	"github.com/octelium/octelium/apis/main/corev1"
	"github.com/octelium/octelium/apis/rsc/rmetav1"
	"github.com/octelium/octelium/cluster/common/grpcutils"
	"github.com/octelium/octelium/pkg/grpcerr"
	"google.golang.org/grpc"
)

const originHeader = "x-octelium-origin"

type originMiddleware struct {
	octeliumC octeliumc.ClientInterface
}

func (m *originMiddleware) UnaryServerInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if err := m.checkOrigin(ctx); err != nil {
			return nil, err
		}

		return handler(ctx, req)
	}
}

func (m *originMiddleware) StreamServerInterceptor() grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if err := m.checkOrigin(stream.Context()); err != nil {
			return err
		}

		return handler(srv, stream)
	}
}

func (m *originMiddleware) checkOrigin(ctx context.Context) error {
	origins := grpcutils.GetHeaderValueAll(ctx, originHeader)
	if len(origins) == 0 {
		return nil
	}

	cc, err := m.octeliumC.CoreV1Utils().GetClusterConfig(ctx)
	if err != nil {
		return grpcutils.InternalWithErr(err)
	}

	for _, origin := range origins {
		isAllowed, err := m.isAllowedOrigin(ctx, origin, cc.Status.Domain)
		if err != nil {
			return grpcutils.InternalWithErr(err)
		}
		if !isAllowed {
			return grpcutils.PermissionDenied("Invalid browser origin")
		}
	}

	return nil
}

func (m *originMiddleware) isAllowedOrigin(ctx context.Context, origin, domain string) (bool, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" {
		return false, nil
	}

	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")

	name, isSubdomain := strings.CutSuffix(host, strings.ToLower(fmt.Sprintf(".cordium.%s", domain)))
	if !isSubdomain {
		return true, nil
	}

	if name == "" || strings.Contains(name, ".") {
		return false, nil
	}

	svc, err := m.octeliumC.CoreC().GetService(ctx, &rmetav1.GetOptions{
		Name: fmt.Sprintf("%s.cordium", name),
	})
	if err != nil {
		if grpcerr.IsNotFound(err) || grpcerr.IsInvalidArg(err) {
			return false, nil
		}
		return false, err
	}

	return svc.Metadata.IsSystem && svc.Spec.IsPublic && svc.Spec.Mode == corev1.Service_Spec_WEB, nil
}
