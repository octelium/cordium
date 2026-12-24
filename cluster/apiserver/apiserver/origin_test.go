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
	"net"
	"path"
	"testing"

	otests "github.com/octelium/cordium/cluster/common/tests"
	"github.com/octelium/octelium/apis/main/corev1"
	"github.com/octelium/octelium/apis/main/metav1"
	"github.com/octelium/octelium/pkg/grpcerr"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
)

func TestOriginMiddleware(t *testing.T) {
	ctx := context.Background()

	tst, err := otests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})
	octeliumC := tst.C.OcteliumC

	cc, err := octeliumC.CoreV1Utils().GetClusterConfig(ctx)
	assert.Nil(t, err)
	domain := cc.Status.Domain

	for _, svc := range []struct {
		name     string
		isSystem bool
		isPublic bool
		mode     corev1.Service_Spec_Mode
	}{
		{"default.cordium", true, true, corev1.Service_Spec_WEB},
		{"us.cordium", true, true, corev1.Service_Spec_WEB},
		{"default-ssh.cordium", true, false, corev1.Service_Spec_SSH},
		{"user.cordium", false, true, corev1.Service_Spec_WEB},
	} {
		_, err := octeliumC.CoreC().CreateService(ctx, &corev1.Service{
			Metadata: &metav1.Metadata{
				Name:     svc.name,
				IsSystem: svc.isSystem,
			},
			Spec: &corev1.Service_Spec{
				IsPublic: svc.isPublic,
				Mode:     svc.mode,
			},
			Status: &corev1.Service_Status{},
		})
		assert.Nil(t, err, "%+v", err)
	}

	mdlwr := &originMiddleware{
		octeliumC: octeliumC,
	}

	sockPath := path.Join(t.TempDir(), "apiserver.sock")
	lis, err := net.Listen("unix", sockPath)
	assert.Nil(t, err)

	grpcSrv := grpc.NewServer(
		grpc.ChainStreamInterceptor(mdlwr.StreamServerInterceptor()),
		grpc.ChainUnaryInterceptor(mdlwr.UnaryServerInterceptor()))
	grpc_health_v1.RegisterHealthServer(grpcSrv, health.NewServer())
	go grpcSrv.Serve(lis)
	t.Cleanup(grpcSrv.Stop)

	conn, err := grpc.NewClient(fmt.Sprintf("unix://%s", sockPath),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	assert.Nil(t, err)
	t.Cleanup(func() {
		conn.Close()
	})
	c := grpc_health_v1.NewHealthClient(conn)

	for _, tc := range []struct {
		name      string
		origins   []string
		isAllowed bool
	}{
		{"no origin", nil, true},
		{"portal", []string{"https://cordium." + domain}, true},
		{"portal with another case", []string{"https://CORDIUM." + domain}, true},
		{"portal with a port", []string{"https://cordium." + domain + ":8443"}, true},
		{"portal Service", []string{"https://default.cordium." + domain}, true},
		{"portal of another Region", []string{"https://us.cordium." + domain}, true},
		{"console", []string{"https://console.octelium." + domain}, true},
		{"Cluster domain", []string{"https://" + domain}, true},
		{"app", []string{"https://abcd.cordium." + domain}, false},
		{"app with another case", []string{"https://ABCD.Cordium." + domain}, false},
		{"app with a port", []string{"https://abcd.cordium." + domain + ":8443"}, false},
		{"app with a trailing dot", []string{"https://abcd.cordium." + domain + "."}, false},
		{"app of a port", []string{"https://port_8080_abcd.cordium." + domain}, false},
		{"app of another Region", []string{"https://abcd.us.cordium." + domain}, false},
		{"host of an SSH Service", []string{"https://default-ssh.cordium." + domain}, false},
		{"host of a non-system Service", []string{"https://user.cordium." + domain}, false},
		{"app after a portal", []string{"https://cordium." + domain, "https://abcd.cordium." + domain}, false},
		{"opaque", []string{"null"}, false},
		{"invalid", []string{"https://%"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			for _, origin := range tc.origins {
				ctx = metadata.AppendToOutgoingContext(ctx, originHeader, origin)
			}

			_, unaryErr := c.Check(ctx, &grpc_health_v1.HealthCheckRequest{})
			strm, err := c.Watch(ctx, &grpc_health_v1.HealthCheckRequest{})
			assert.Nil(t, err)
			_, streamErr := strm.Recv()

			if tc.isAllowed {
				assert.Nil(t, unaryErr, "%+v", unaryErr)
				assert.Nil(t, streamErr, "%+v", streamErr)
			} else {
				assert.True(t, grpcerr.IsPermissionDenied(unaryErr), "%+v", unaryErr)
				assert.True(t, grpcerr.IsPermissionDenied(streamErr), "%+v", streamErr)
			}
		})
	}
}
