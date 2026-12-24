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

package portal

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type tstTerminalStream struct {
	grpc.ClientStream
	ctx  context.Context
	msgs []*ccordiumv1.ListenTerminalResponse
	err  error
}

func (s *tstTerminalStream) Recv() (*ccordiumv1.ListenTerminalResponse, error) {
	if len(s.msgs) > 0 {
		msg := s.msgs[0]
		s.msgs = s.msgs[1:]
		return msg, nil
	}
	if s.err != nil {
		return nil, s.err
	}
	<-s.ctx.Done()
	return nil, status.FromContextError(s.ctx.Err()).Err()
}

type tstTerminalC struct {
	ccordiumv1.TerminalServiceClient
	streams []*tstTerminalStream
}

func (c *tstTerminalC) ListenTerminal(ctx context.Context, in *ccordiumv1.ListenTerminalRequest,
	opts ...grpc.CallOption) (grpc.ServerStreamingClient[ccordiumv1.ListenTerminalResponse], error) {
	if len(c.streams) == 0 {
		return nil, status.Error(codes.InvalidArgument, "Terminal not found")
	}
	ret := c.streams[0]
	ret.ctx = ctx
	c.streams = c.streams[1:]
	return ret, nil
}

func TestTerminalListener(t *testing.T) {
	windowSize := &ccordiumv1.ListenTerminalResponse{
		Type: &ccordiumv1.ListenTerminalResponse_WindowSize_{
			WindowSize: &ccordiumv1.ListenTerminalResponse_WindowSize{},
		},
	}
	closeMsg := &ccordiumv1.ListenTerminalResponse{
		Type: &ccordiumv1.ListenTerminalResponse_Close_{
			Close: &ccordiumv1.ListenTerminalResponse_Close{},
		},
	}
	stdout := func(arg string) *ccordiumv1.ListenTerminalResponse {
		return &ccordiumv1.ListenTerminalResponse{
			Type: &ccordiumv1.ListenTerminalResponse_Stdout_{
				Stdout: &ccordiumv1.ListenTerminalResponse_Stdout{
					Data: []byte(arg),
				},
			},
		}
	}
	unavailable := status.Error(codes.Unavailable, "connection reset")

	for _, tc := range []struct {
		name      string
		streams   []*tstTerminalStream
		expected  []string
		isRunning bool
	}{
		{
			name: "a closed terminal",
			streams: []*tstTerminalStream{
				{msgs: []*ccordiumv1.ListenTerminalResponse{windowSize, stdout("a"), closeMsg}, err: io.EOF},
			},
			expected: []string{"size", "a", "close"},
		},
		{
			name: "a stream that ended without a close message",
			streams: []*tstTerminalStream{
				{msgs: []*ccordiumv1.ListenTerminalResponse{windowSize, stdout("a")}, err: io.EOF},
			},
			expected: []string{"size", "a", "close"},
		},
		{
			name: "a broken stream is attached again",
			streams: []*tstTerminalStream{
				{msgs: []*ccordiumv1.ListenTerminalResponse{windowSize, stdout("a")}, err: unavailable},
				{msgs: []*ccordiumv1.ListenTerminalResponse{windowSize, stdout("ab")}},
			},
			expected:  []string{"size", "a", terminalReset, "size", "ab"},
			isRunning: true,
		},
		{
			name: "a broken stream of a removed terminal",
			streams: []*tstTerminalStream{
				{msgs: []*ccordiumv1.ListenTerminalResponse{windowSize, stdout("a")}, err: unavailable},
			},
			expected: []string{"size", "a", "close"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			msgSrvCh := make(chan *cordiumv1.ServerMessage, 100)
			termMap := &terminalMap{
				terminalMap: make(map[string]*terminal),
			}
			termCtx, cancelFn := context.WithCancel(ctx)
			defer cancelFn()
			term := &terminal{
				id:       "tst-abcd",
				termC:    &tstTerminalC{streams: tc.streams},
				msgSrvCh: msgSrvCh,
				cancelFn: cancelFn,
				onDone:   termMap.removeTerminal,
			}
			termMap.terminalMap[term.id] = term

			err := term.run(termCtx)
			assert.Nil(t, err)

			var got []string
			for range tc.expected {
				select {
				case msg := <-msgSrvCh:
					resp := msg.GetListenTerminalEvent().GetListenTerminalResponse()
					switch resp.Type.(type) {
					case *cordiumv1.ListenTerminalResponse_WindowSize_:
						got = append(got, "size")
					case *cordiumv1.ListenTerminalResponse_Stdout_:
						got = append(got, string(resp.GetStdout().Data))
					case *cordiumv1.ListenTerminalResponse_Close_:
						got = append(got, "close")
					}
				case <-time.After(3 * time.Second):
				}
			}
			assert.Equal(t, tc.expected, got)

			hasTerminal := func() bool {
				termMap.mu.Lock()
				defer termMap.mu.Unlock()
				return len(termMap.terminalMap) > 0
			}
			if tc.isRunning {
				time.Sleep(200 * time.Millisecond)
				assert.True(t, hasTerminal())
				cancel()
			}
			assert.Eventually(t, func() bool { return !hasTerminal() }, 3*time.Second, 10*time.Millisecond)
			assert.Equal(t, 0, len(msgSrvCh))
		})
	}
}
