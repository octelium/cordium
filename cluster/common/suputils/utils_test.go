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

package suputils

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/octelium/octelium/pkg/grpcerr"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type tstTerminalSrv struct {
	ccordiumv1.UnimplementedTerminalServiceServer
	count atomic.Int32
	doFn  func(count int32) error
}

func (s *tstTerminalSrv) do() error {
	return s.doFn(s.count.Add(1))
}

func (s *tstTerminalSrv) CreateTerminal(ctx context.Context, req *ccordiumv1.CreateTerminalRequest) (*ccordiumv1.CreateTerminalResponse, error) {
	return &ccordiumv1.CreateTerminalResponse{}, s.do()
}

func (s *tstTerminalSrv) WriteDataTerminal(ctx context.Context, req *ccordiumv1.WriteDataTerminalRequest) (*ccordiumv1.WriteDataTerminalResponse, error) {
	return &ccordiumv1.WriteDataTerminalResponse{}, s.do()
}

func (s *tstTerminalSrv) ListTerminal(ctx context.Context, req *ccordiumv1.ListTerminalRequest) (*ccordiumv1.ListTerminalResponse, error) {
	return &ccordiumv1.ListTerminalResponse{}, s.do()
}

func TestRetries(t *testing.T) {
	type call func(ctx context.Context, c ccordiumv1.TerminalServiceClient) error

	create := func(ctx context.Context, c ccordiumv1.TerminalServiceClient) error {
		_, err := c.CreateTerminal(ctx, &ccordiumv1.CreateTerminalRequest{})
		return err
	}
	write := func(ctx context.Context, c ccordiumv1.TerminalServiceClient) error {
		_, err := c.WriteDataTerminal(ctx, &ccordiumv1.WriteDataTerminalRequest{})
		return err
	}
	list := func(ctx context.Context, c ccordiumv1.TerminalServiceClient) error {
		_, err := c.ListTerminal(ctx, &ccordiumv1.ListTerminalRequest{})
		return err
	}

	slowFirst := func(count int32) error {
		if count == 1 {
			time.Sleep(2500 * time.Millisecond)
		}
		return nil
	}
	refuseFirst := func(count int32) error {
		if count == 1 {
			return errors.Errorf("not ready")
		}
		return nil
	}

	for _, tc := range []struct {
		name        string
		call        call
		doFn        func(count int32) error
		timeout     time.Duration
		listenDelay time.Duration
		count       int32
		isErr       bool
	}{
		{name: "a slow CreateTerminal runs once", call: create, doFn: slowFirst, count: 1},
		{name: "a slow WriteDataTerminal runs once", call: write, doFn: slowFirst, count: 1},
		{name: "a slow ListTerminal is retried", call: list, doFn: slowFirst, count: 2},
		{name: "a refused CreateTerminal is retried", call: create, doFn: refuseFirst, count: 2},
		{name: "a CreateTerminal waits for the connection", call: create,
			doFn: func(count int32) error { return nil }, listenDelay: 700 * time.Millisecond, count: 1},
		{name: "a CreateTerminal honors the context", call: create, doFn: slowFirst,
			timeout: 500 * time.Millisecond, count: 1, isErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			if tc.timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tc.timeout)
				defer cancel()
			}

			lis, err := net.Listen("tcp", "127.0.0.1:0")
			assert.Nil(t, err)
			addr := lis.Addr().String()

			tstSrv := &tstTerminalSrv{doFn: tc.doFn}
			grpcSrv := grpc.NewServer()
			ccordiumv1.RegisterTerminalServiceServer(grpcSrv, tstSrv)
			t.Cleanup(grpcSrv.Stop)

			if tc.listenDelay > 0 {
				lis.Close()
				time.AfterFunc(tc.listenDelay, func() {
					lis, err := net.Listen("tcp", addr)
					assert.Nil(t, err)
					grpcSrv.Serve(lis)
				})
			} else {
				go grpcSrv.Serve(lis)
			}

			conn, err := grpc.NewClient(addr, append(getInterceptorOptions(),
				grpc.WithTransportCredentials(insecure.NewCredentials()))...)
			assert.Nil(t, err)
			defer conn.Close()

			err = tc.call(ctx, ccordiumv1.NewTerminalServiceClient(conn))
			if tc.isErr {
				assert.True(t, grpcerr.IsDeadlineExceeded(err), "%+v", err)
			} else {
				assert.Nil(t, err, "%+v", err)
			}
			assert.Equal(t, tc.count, tstSrv.count.Load())
		})
	}
}
