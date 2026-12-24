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
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/octelium/cordium/cluster/common/suputils"
	"github.com/octelium/cordium/cluster/portal/portal/middlewares"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/apis/main/corev1"
	"github.com/octelium/octelium/apis/main/metav1"
	"github.com/octelium/octelium/cluster/common/vutils"
	"github.com/octelium/octelium/pkg/common/pbutils"
	"github.com/octelium/octelium/pkg/utils/ldflags"
	"github.com/octelium/octelium/pkg/utils/utilrand"
	"github.com/stretchr/testify/assert"
)

func TestHandleClientMsgListenTerminal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	regionRef := &metav1.ObjectReference{
		Name: utilrand.GetRandomStringCanonical(8),
		Uid:  vutils.UUIDv4(),
	}

	c := &dctx{
		id: utilrand.GetRandomStringCanonical(8),
		usrRef: &metav1.ObjectReference{
			Name: utilrand.GetRandomStringCanonical(8),
			Uid:  vutils.UUIDv4(),
		},
		supClientMap: suputils.NewSupervisorCtxMap(regionRef),
		msgSrvCh:     make(chan *cordiumv1.ServerMessage, 16),
		terminalMap: terminalMap{
			terminalMap: make(map[string]*terminal),
		},
	}

	msg := &cordiumv1.ClientMessage{
		Type: &cordiumv1.ClientMessage_ListenTerminalRequest{
			ListenTerminalRequest: &cordiumv1.ListenTerminalRequest{
				Id: "unknown-a1b2",
			},
		},
	}

	err := c.handleClientMsg(ctx, msg)
	assert.NotNil(t, err)

	doneCh := make(chan struct{})
	go func() {
		c.terminalMap.mu.Lock()
		c.terminalMap.mu.Unlock()
		close(doneCh)
	}()

	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("The terminalMap mutex is still held after a failed ListenTerminal request")
	}

	assert.Equal(t, 0, len(c.terminalMap.terminalMap))
}

type testConnectSrv struct {
	srv     *Server
	httpSrv *httptest.Server
	usrRef  *metav1.ObjectReference
}

func newTestConnectSrv(t *testing.T) *testConnectSrv {
	newRef := func() *metav1.ObjectReference {
		return &metav1.ObjectReference{
			Name: utilrand.GetRandomStringCanonical(8),
			Uid:  vutils.UUIDv4(),
		}
	}

	ret := &testConnectSrv{
		srv: &Server{
			clusterDomain: "example.com",
			origins:       []string{"https://cordium.example.com"},
			supClientMap:  suputils.NewSupervisorCtxMap(newRef()),
			tunnelSrv:     &tunnelSrv{},
		},
		usrRef: newRef(),
	}
	ret.srv.dctxMap.dctxMap = make(map[string]*dctx)

	ret.httpSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ret.srv.handleConnect(w, r.WithContext(context.WithValue(r.Context(), middlewares.CtxRequestContext,
			&middlewares.RequestContext{
				Session: &corev1.Session{
					Metadata: &metav1.Metadata{
						Name: utilrand.GetRandomStringCanonical(8),
						Uid:  vutils.UUIDv4(),
					},
					Status: &corev1.Session_Status{
						UserRef: ret.usrRef,
					},
				},
			})))
	}))
	t.Cleanup(ret.httpSrv.Close)

	return ret
}

func (s *testConnectSrv) len() int {
	s.srv.dctxMap.mu.RLock()
	defer s.srv.dctxMap.mu.RUnlock()
	return len(s.srv.dctxMap.dctxMap)
}

func (s *testConnectSrv) dial(origin string) (*websocket.Conn, *http.Response, error) {
	return websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(s.httpSrv.URL, "http"), http.Header{
		"X-Octelium-Origin": []string{origin},
	})
}

func (s *testConnectSrv) connect(t *testing.T, readBufferSize int) *websocket.Conn {
	count := s.len()

	dialer := &websocket.Dialer{
		NetDial: func(network, addr string) (net.Conn, error) {
			conn, err := net.Dial(network, addr)
			if err != nil {
				return nil, err
			}
			if readBufferSize > 0 {
				err = conn.(*net.TCPConn).SetReadBuffer(readBufferSize)
			}
			return conn, err
		},
	}
	ret, _, err := dialer.Dial("ws"+strings.TrimPrefix(s.httpSrv.URL, "http"), http.Header{
		"X-Octelium-Origin": []string{"https://cordium.example.com"},
	})
	assert.Nil(t, err)
	t.Cleanup(func() {
		ret.Close()
	})

	assert.Eventually(t, func() bool {
		return s.len() == count+1
	}, 5*time.Second, 10*time.Millisecond)

	return ret
}

func TestWorkspaceUpdateStalledClient(t *testing.T) {
	for name, count := range map[string]int{
		"the write times out":        maxPendingUpdates / 2,
		"there are too many updates": 2 * maxPendingUpdates,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := newTestConnectSrv(t)
			s.connect(t, 4096)
			conn := s.connect(t, 0)

			ws := &cordiumv1.Workspace{
				Metadata: &metav1.Metadata{
					Name:        utilrand.GetRandomStringCanonical(8),
					Uid:         vutils.UUIDv4(),
					Description: strings.Repeat("a", 32*1024),
				},
				Spec: &cordiumv1.Workspace_Spec{},
				Status: &cordiumv1.Workspace_Status{
					State:   cordiumv1.Workspace_Status_RUNNING,
					UserRef: s.usrRef,
				},
			}

			doneCh := make(chan struct{})
			go func() {
				defer close(doneCh)
				for range count {
					startedAt := time.Now()
					if err := s.srv.OnWorkspaceUpdate(context.Background(), ws, ws); err != nil {
						t.Errorf("Could not send the update: %+v", err)
						return
					}
					if time.Since(startedAt) > time.Second {
						t.Errorf("The update was blocked for %s", time.Since(startedAt))
						return
					}

					_, data, err := conn.ReadMessage()
					if err != nil {
						t.Errorf("Could not receive the update: %+v", err)
						return
					}

					msg := &cordiumv1.ServerMessage{}
					if err := pbutils.Unmarshal(data, msg); err != nil {
						t.Errorf("Could not decode the update: %+v", err)
						return
					}
					if msg.GetWorkspaceUpdate().GetWorkspace().GetMetadata().GetUid() != ws.Metadata.Uid {
						t.Errorf("Unexpected update: %+v", msg)
						return
					}
				}
			}()

			select {
			case <-doneCh:
			case <-time.After(wsWriteTimeout - 2*time.Second):
				t.Fatal("The updates are blocked by the stalled client")
			}

			assert.Eventually(t, func() bool {
				return s.len() == 1
			}, 2*wsWriteTimeout, 50*time.Millisecond)

			assert.Nil(t, s.srv.OnWorkspaceUpdate(context.Background(), ws, ws))
			_, _, err := conn.ReadMessage()
			assert.Nil(t, err)
		})
	}
}

func TestClientMessageLimit(t *testing.T) {
	s := newTestConnectSrv(t)
	conn := s.connect(t, 0)

	send := func(size int) {
		data, err := pbutils.Marshal(&cordiumv1.ClientMessage{
			Type: &cordiumv1.ClientMessage_WriteTerminalDataRequest{
				WriteTerminalDataRequest: &cordiumv1.WriteTerminalDataRequest{
					Id:   "unknown-a1b2",
					Data: make([]byte, size),
				},
			},
		})
		assert.Nil(t, err)
		assert.Nil(t, conn.WriteMessage(websocket.BinaryMessage, data))
	}

	send(10000)
	time.Sleep(500 * time.Millisecond)
	assert.Equal(t, 1, s.len())

	send(maxClientMessageBytes)
	_, _, err := conn.ReadMessage()
	assert.True(t, websocket.IsCloseError(err, websocket.CloseMessageTooBig), "%+v", err)
	assert.Eventually(t, func() bool {
		return s.len() == 0
	}, 10*time.Second, 50*time.Millisecond)
}

func TestReceiveLoopEnd(t *testing.T) {
	dctxCh := make(chan *dctx, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wsConn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if !assert.Nil(t, err) {
			return
		}
		defer wsConn.Close()

		c, err := newDctx(ctx, &corev1.Session{
			Metadata: &metav1.Metadata{},
			Status:   &corev1.Session_Status{},
		}, wsConn, nil, nil)
		if !assert.Nil(t, err) {
			return
		}
		dctxCh <- c
		c.startReceiveLoop(ctx)
	}))
	defer httpSrv.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(httpSrv.URL, "http"), nil)
	assert.Nil(t, err)
	defer conn.Close()

	c := <-dctxCh
	for range cap(c.recvCh) + 10 {
		assert.Nil(t, conn.WriteMessage(websocket.BinaryMessage, nil))
	}
	assert.Eventually(t, func() bool {
		return len(c.recvCh) == cap(c.recvCh)
	}, 5*time.Second, 10*time.Millisecond)

	cancel()
	select {
	case <-c.recvDoneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("The receive loop is still running")
	}
}

func TestListenTerminalUnreachableWorkspace(t *testing.T) {
	oldTestMode := ldflags.TestMode
	t.Cleanup(func() { ldflags.TestMode = oldTestMode })
	ldflags.TestMode = "false"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	regionRef := &metav1.ObjectReference{
		Name: utilrand.GetRandomStringCanonical(8),
		Uid:  vutils.UUIDv4(),
	}
	ws := &cordiumv1.Workspace{
		Metadata: &metav1.Metadata{
			Name: "tst",
			Uid:  vutils.UUIDv4(),
		},
		Status: &cordiumv1.Workspace_Status{
			State:     cordiumv1.Workspace_Status_RUNNING,
			RegionRef: regionRef,
			UserRef: &metav1.ObjectReference{
				Name: utilrand.GetRandomStringCanonical(8),
				Uid:  vutils.UUIDv4(),
			},
		},
	}

	c := &dctx{
		usrRef:       ws.Status.UserRef,
		supClientMap: suputils.NewSupervisorCtxMap(regionRef),
		msgSrvCh:     make(chan *cordiumv1.ServerMessage, 16),
		terminalMap: terminalMap{
			terminalMap: make(map[string]*terminal),
		},
	}
	assert.Nil(t, c.supClientMap.Set(ws))

	errCh := make(chan error, 1)
	go func() {
		errCh <- c.handleClientMsg(ctx, &cordiumv1.ClientMessage{
			Type: &cordiumv1.ClientMessage_ListenTerminalRequest{
				ListenTerminalRequest: &cordiumv1.ListenTerminalRequest{
					Id: fmt.Sprintf("%s-a1b2", ws.Metadata.Name),
				},
			},
		})
	}()
	time.Sleep(time.Second)
	assert.Equal(t, 0, len(errCh))

	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		assert.Nil(t, c.removeTerminalsByWorkspaceUID(vutils.UUIDv4()))
		assert.Equal(t, 1, len(c.terminalMap.terminalMap))
		assert.Nil(t, c.removeTerminalsByWorkspaceUID(ws.Metadata.Uid))
		assert.Equal(t, 0, len(c.terminalMap.terminalMap))
	}()

	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("The terminal listeners are blocked by the unreachable Workspace")
	}

	select {
	case err := <-errCh:
		assert.NotNil(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("The terminal listener was not canceled")
	}
}
