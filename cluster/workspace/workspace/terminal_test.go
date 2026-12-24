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

package workspace

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"context"

	"github.com/octelium/cordium/cluster/common/tests"
	"github.com/octelium/cordium/cluster/common/wsclient"
	"github.com/octelium/cordium/cluster/common/wsutils"
	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/apis/main/metav1"
	"github.com/octelium/octelium/pkg/grpcerr"
	"github.com/octelium/octelium/pkg/utils/ldflags"
	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"
	"google.golang.org/grpc"
)

func TestTerminal(t *testing.T) {

	ctx := context.Background()

	tst, err := tests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})

	srv, err := NewServer(ctx)
	assert.Nil(t, err)

	defer srv.Close()

	err = srv.Run(ctx)
	assert.Nil(t, err, "%+v", err)

	grpcConn, err := wsclient.GetWorkspaceGRPCClient(&wsclient.GetWorkspaceGRPCClientOpts{})
	assert.Nil(t, err)

	wsC := ccordiumv1.NewWorkspaceServiceClient(grpcConn)

	_, err = wsC.Prepare(ctx, &ccordiumv1.PrepareRequest{
		Workspace: &cordiumv1.Workspace{
			Metadata: &metav1.Metadata{
				Name: wsutils.GenWorkspaceName(),
			},
			Spec:   &cordiumv1.Workspace_Spec{},
			Status: &cordiumv1.Workspace_Status{},
		},
	})
	assert.Nil(t, err, "%+v", err)
	time.Sleep(2 * time.Second)

	termC := ccordiumv1.NewTerminalServiceClient(grpcConn)

	term, err := termC.CreateTerminal(ctx, &ccordiumv1.CreateTerminalRequest{})
	assert.Nil(t, err)

	strm, err := termC.ListenTerminal(ctx, &ccordiumv1.ListenTerminalRequest{
		Id: term.Id,
	})
	assert.Nil(t, err)

	{
		_, err = termC.WriteDataTerminal(ctx, &ccordiumv1.WriteDataTerminalRequest{
			Id:   wsutils.GenWorkspaceName(),
			Data: []byte("ls -la \r\n"),
		})
		assert.NotNil(t, err, "%+v", err)
		assert.True(t, grpcerr.IsInvalidArg(err))
	}

	_, err = termC.WriteDataTerminal(ctx, &ccordiumv1.WriteDataTerminalRequest{
		Id:   term.Id,
		Data: []byte("ls -la \r\n"),
	})
	assert.Nil(t, err, "%+v", err)

	{
		_, err = termC.SetWindowSize(ctx, &ccordiumv1.SetWindowSizeRequest{
			Cols: 100,
			Rows: 100,
		})
		assert.NotNil(t, err)
	}

	{
		_, err = termC.SetWindowSize(ctx, &ccordiumv1.SetWindowSizeRequest{
			Id: term.Id,
		})
		assert.Nil(t, err)
	}

	{
		_, err = termC.SetWindowSize(ctx, &ccordiumv1.SetWindowSizeRequest{
			Id:   term.Id,
			Cols: 100,
			Rows: 100,
		})
		assert.Nil(t, err)
	}

	mctx, cancelFn := context.WithTimeout(ctx, 3*time.Second)
	defer cancelFn()

	go func() {
		for {
			select {
			case <-mctx.Done():
				zap.L().Debug("exiting client test stdout loop")
				return
			default:
				msg, err := strm.Recv()
				if err != nil {
					continue
				}
				zap.L().Debug("New msg", zap.Any("msg", msg))
			}
		}
	}()

	<-mctx.Done()
	err = grpcConn.Close()
	assert.Nil(t, err, "%+v", err)

	zap.S().Debugf("test ended successfully")
}

/*
func TestExec(t *testing.T) {

	ctx := context.Background()

	tst, err := tests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})

	srv, err := NewServer(ctx)
	assert.Nil(t, err)

	defer srv.Close()

	err = srv.Run(ctx)
	assert.Nil(t, err, "%+v", err)

	grpcConn, err := wsclient.GetWorkspaceGRPCClient(&wsclient.GetWorkspaceGRPCClientOpts{})
	assert.Nil(t, err)

	wsC := ccordiumv1.NewWorkspaceServiceClient(grpcConn)

	_, err = wsC.Prepare(ctx, &ccordiumv1.PrepareRequest{
		Workspace: &cordiumv1.Workspace{
			Metadata: &metav1.Metadata{
				Name: wsutils.GenWorkspaceName(),
			},
			Spec:   &cordiumv1.Workspace_Spec{},
			Status: &cordiumv1.Workspace_Status{},
		},
	})
	assert.Nil(t, err, "%+v", err)
	time.Sleep(2 * time.Second)

	termC := ccordiumv1.NewTerminalServiceClient(grpcConn)

	{
		term, err := termC.Exec(ctx, &cordiumv1.ExecRequest{
			Command: "ls -la /",
		})
		assert.Nil(t, err)

		strm, err := termC.ListenExec(ctx, &cordiumv1.ListenExecRequest{
			Id: term.Id,
		})
		assert.Nil(t, err)

		mctx, cancelFn := context.WithTimeout(ctx, 3*time.Second)
		defer cancelFn()

		go func() {
			for {
				select {
				case <-mctx.Done():
					zap.L().Debug("exiting client test stdout loop")
					return
				default:
					msg, err := strm.Recv()
					if err != nil {
						continue
					}

					zap.L().Debug("New msg", zap.Any("msg", msg))
					switch msg.Type.(type) {
					case *cordiumv1.ListenExecResponse_Exit_:
						return
					}

				}
			}
		}()

		<-mctx.Done()
	}

	{
		term, err := termC.Exec(ctx, &cordiumv1.ExecRequest{
			Command: "sleep 20",
		})
		assert.Nil(t, err)

		strm, err := termC.ListenExec(ctx, &cordiumv1.ListenExecRequest{
			Id: term.Id,
		})
		assert.Nil(t, err)

		mctx, cancelFn := context.WithTimeout(ctx, 5*time.Second)
		defer cancelFn()

		go func() {
			for {
				select {
				case <-mctx.Done():
					zap.L().Debug("exiting client test stdout loop")
					return
				default:
					msg, err := strm.Recv()
					if err != nil {
						continue
					}
					zap.L().Debug("New msg", zap.Any("msg", msg))
					switch msg.Type.(type) {
					case *cordiumv1.ListenExecResponse_Exit_:
						return
					}

				}
			}
		}()

		time.Sleep(2 * time.Second)

		_, err = termC.KillExec(ctx, &cordiumv1.KillExecRequest{
			Id: term.Id,
		})
		assert.Nil(t, err)
		<-mctx.Done()

	}

	err = grpcConn.Close()
	assert.Nil(t, err, "%+v", err)

	zap.S().Debugf("test ended successfully")
}
*/

func TestExec(t *testing.T) {

	ctx := context.Background()

	tst, err := tests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})

	srv, err := NewServer(ctx)
	assert.Nil(t, err)

	defer srv.Close()

	err = srv.Run(ctx)
	assert.Nil(t, err, "%+v", err)

	grpcConn, err := wsclient.GetWorkspaceGRPCClient(&wsclient.GetWorkspaceGRPCClientOpts{})
	assert.Nil(t, err)

	wsC := ccordiumv1.NewWorkspaceServiceClient(grpcConn)

	_, err = wsC.Prepare(ctx, &ccordiumv1.PrepareRequest{
		Workspace: &cordiumv1.Workspace{
			Metadata: &metav1.Metadata{
				Name: wsutils.GenWorkspaceName(),
			},
			Spec:   &cordiumv1.Workspace_Spec{},
			Status: &cordiumv1.Workspace_Status{},
		},
	})
	assert.Nil(t, err, "%+v", err)
	time.Sleep(2 * time.Second)

	termC := ccordiumv1.NewTerminalServiceClient(grpcConn)

	{
		strm, err := termC.Exec(ctx)
		assert.Nil(t, err)

		strm.Send(&cordiumv1.ExecRequest{
			Type: &cordiumv1.ExecRequest_Request_{
				Request: &cordiumv1.ExecRequest_Request{
					Command: "ls -la /",
				},
			},
		})

		mctx, cancelFn := context.WithTimeout(ctx, 3*time.Second)
		defer cancelFn()

		go func() {
			for {
				select {
				case <-mctx.Done():
					zap.L().Debug("exiting client test stdout loop")
					return
				default:
					msg, err := strm.Recv()
					if err != nil {
						continue
					}

					zap.L().Debug("New msg", zap.Any("msg", msg))
					switch msg.Type.(type) {
					case *cordiumv1.ExecResponse_Exit_:
						return
					}

				}
			}
		}()

		<-mctx.Done()
	}

	err = grpcConn.Close()
	assert.Nil(t, err, "%+v", err)

	zap.S().Debugf("test ended successfully")
}

func TestTerminalCleanup(t *testing.T) {

	ctx := context.Background()

	tst, err := tests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})

	srv, err := NewServer(ctx)
	assert.Nil(t, err)

	defer srv.Close()

	err = srv.Run(ctx)
	assert.Nil(t, err, "%+v", err)

	grpcConn, err := wsclient.GetWorkspaceGRPCClient(&wsclient.GetWorkspaceGRPCClientOpts{})
	assert.Nil(t, err)
	defer grpcConn.Close()

	wsC := ccordiumv1.NewWorkspaceServiceClient(grpcConn)

	_, err = wsC.Prepare(ctx, &ccordiumv1.PrepareRequest{
		Workspace: &cordiumv1.Workspace{
			Metadata: &metav1.Metadata{
				Name: wsutils.GenWorkspaceName(),
			},
			Spec:   &cordiumv1.Workspace_Spec{},
			Status: &cordiumv1.Workspace_Status{},
		},
	})
	assert.Nil(t, err, "%+v", err)
	time.Sleep(2 * time.Second)

	termC := ccordiumv1.NewTerminalServiceClient(grpcConn)

	term, err := termC.CreateTerminal(ctx, &ccordiumv1.CreateTerminalRequest{})
	assert.Nil(t, err)
	assert.Equal(t, 1, srv.terminalSrv.len())

	_, err = termC.WriteDataTerminal(ctx, &ccordiumv1.WriteDataTerminalRequest{
		Id:   term.Id,
		Data: []byte("exit\r\n"),
	})
	assert.Nil(t, err, "%+v", err)

	for range 50 {
		if srv.terminalSrv.len() == 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	assert.Equal(t, 0, srv.terminalSrv.len())

	termList, err := termC.ListTerminal(ctx, &ccordiumv1.ListTerminalRequest{})
	assert.Nil(t, err)
	assert.Equal(t, 0, len(termList.Items))
}

func TestTerminalPublishMsg(t *testing.T) {

	ctx := context.Background()

	tst, err := tests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})

	srv, err := NewServer(ctx)
	assert.Nil(t, err)

	defer srv.Close()

	err = srv.Run(ctx)
	assert.Nil(t, err, "%+v", err)

	grpcConn, err := wsclient.GetWorkspaceGRPCClient(&wsclient.GetWorkspaceGRPCClientOpts{})
	assert.Nil(t, err)
	defer grpcConn.Close()

	wsC := ccordiumv1.NewWorkspaceServiceClient(grpcConn)

	_, err = wsC.Prepare(ctx, &ccordiumv1.PrepareRequest{
		Workspace: &cordiumv1.Workspace{
			Metadata: &metav1.Metadata{
				Name: wsutils.GenWorkspaceName(),
			},
			Spec:   &cordiumv1.Workspace_Spec{},
			Status: &cordiumv1.Workspace_Status{},
		},
	})
	assert.Nil(t, err, "%+v", err)
	time.Sleep(2 * time.Second)

	msg := &ccordiumv1.ListenTerminalResponse{
		Type: &ccordiumv1.ListenTerminalResponse_Close_{
			Close: &ccordiumv1.ListenTerminalResponse_Close{},
		},
	}

	t.Run("publishing after close is a no-op", func(t *testing.T) {
		term, err := srv.newTerminal(&ccordiumv1.CreateTerminalRequest{})
		assert.Nil(t, err)

		err = term.run(ctx)
		assert.Nil(t, err)

		sub := term.subscribe()

		err = term.close()
		assert.Nil(t, err)

		term.publishMsg(msg)

		assert.Equal(t, 0, len(term.subscribers.subscribersMap))
		assert.Equal(t, 0, len(sub.msgCh))

		isDone := func() bool {
			select {
			case <-term.doneCh:
				return true
			default:
				return false
			}
		}()
		assert.True(t, isDone)
	})

	t.Run("a lagging subscriber does not block the publisher", func(t *testing.T) {
		term, err := srv.newTerminal(&ccordiumv1.CreateTerminalRequest{})
		assert.Nil(t, err)

		err = term.run(ctx)
		assert.Nil(t, err)

		defer term.close()

		sub := term.subscribe()

		for range cap(sub.msgCh) + 10 {
			term.publishMsg(msg)
		}

		assert.Equal(t, cap(sub.msgCh), len(sub.msgCh))
	})
}

func TestExecCleanup(t *testing.T) {

	ctx := context.Background()

	tst, err := tests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})

	srv, err := NewServer(ctx)
	assert.Nil(t, err)

	defer srv.Close()

	err = srv.Run(ctx)
	assert.Nil(t, err, "%+v", err)

	grpcConn, err := wsclient.GetWorkspaceGRPCClient(&wsclient.GetWorkspaceGRPCClientOpts{})
	assert.Nil(t, err)
	defer grpcConn.Close()

	wsC := ccordiumv1.NewWorkspaceServiceClient(grpcConn)

	_, err = wsC.Prepare(ctx, &ccordiumv1.PrepareRequest{
		Workspace: &cordiumv1.Workspace{
			Metadata: &metav1.Metadata{
				Name: wsutils.GenWorkspaceName(),
			},
			Spec:   &cordiumv1.Workspace_Spec{},
			Status: &cordiumv1.Workspace_Status{},
		},
	})
	assert.Nil(t, err, "%+v", err)
	time.Sleep(2 * time.Second)

	termC := ccordiumv1.NewTerminalServiceClient(grpcConn)

	ectx, cancelFn := context.WithCancel(ctx)

	strm, err := termC.Exec(ectx)
	assert.Nil(t, err)

	err = strm.Send(&cordiumv1.ExecRequest{
		Type: &cordiumv1.ExecRequest_Request_{
			Request: &cordiumv1.ExecRequest_Request{
				Command: "sleep 300",
			},
		},
	})
	assert.Nil(t, err)

	for range 50 {
		if srv.taskManager.runningTasksLen() > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	assert.Equal(t, 1, srv.taskManager.runningTasksLen())

	cancelFn()

	for range 50 {
		if srv.taskManager.runningTasksLen() == 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	assert.Equal(t, 0, srv.taskManager.runningTasksLen())
}

type tstListenTerminalSrv struct {
	grpc.ServerStream
	ctx     context.Context
	sendCh  chan struct{}
	recvdCh chan *ccordiumv1.ListenTerminalResponse
}

func (s *tstListenTerminalSrv) Context() context.Context {
	return s.ctx
}

func (s *tstListenTerminalSrv) Send(msg *ccordiumv1.ListenTerminalResponse) error {
	select {
	case <-s.sendCh:
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
	s.recvdCh <- msg
	return nil
}

func newTestTerminalWithoutShell(srv *Server, id string) *terminal {
	ret := &terminal{
		id:            id,
		stdinCh:       make(chan []byte, 2),
		stdoutCh:      make(chan []byte, 1000),
		stdoutCloseCh: make(chan struct{}, 2),
		doneCh:        make(chan struct{}),
		termSrv:       &srv.terminalSrv,
	}
	ret.closeCh.ch = make(chan struct{})
	ret.subscribers.subscribersMap = map[string]*terminalSubscription{}

	srv.terminalSrv.mu.Lock()
	srv.terminalSrv.termMap[id] = ret
	srv.terminalSrv.mu.Unlock()

	return ret
}

func TestListenTerminalSlowClient(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	srv := &Server{}
	srv.terminalSrv.termMap = make(map[string]*terminal)

	term := newTestTerminalWithoutShell(srv, "tst-abcd")
	go term.startSendLoop(ctx)

	listen := func() *tstListenTerminalSrv {
		ret := &tstListenTerminalSrv{
			ctx:     ctx,
			sendCh:  make(chan struct{}),
			recvdCh: make(chan *ccordiumv1.ListenTerminalResponse, 100),
		}
		go srv.ListenTerminal(&ccordiumv1.ListenTerminalRequest{
			Id: term.id,
		}, ret)
		return ret
	}

	getStdout := func(strm *tstListenTerminalSrv, size int) string {
		var ret []byte
		for len(ret) < size {
			select {
			case msg := <-strm.recvdCh:
				ret = append(ret, msg.GetStdout().GetData()...)
			case <-ctx.Done():
				return string(ret)
			}
		}
		return string(ret)
	}

	fast := listen()
	close(fast.sendCh)
	assert.NotNil(t, (<-fast.recvdCh).GetWindowSize())

	term.stdoutCh <- []byte("a")
	assert.Equal(t, "a", getStdout(fast, 1))

	slow := listen()
	time.Sleep(100 * time.Millisecond)

	term.stdoutCh <- []byte("b")
	term.stdoutCh <- []byte("c")
	assert.Equal(t, "bc", getStdout(fast, 2))

	close(slow.sendCh)
	assert.Equal(t, "abc", getStdout(slow, 3))
}

func TestWriteDataTerminalSize(t *testing.T) {
	srv := &Server{}
	srv.terminalSrv.termMap = make(map[string]*terminal)
	term := newTestTerminalWithoutShell(srv, "tst-abcd")

	_, err := srv.WriteDataTerminal(context.Background(), &ccordiumv1.WriteDataTerminalRequest{
		Id:   term.id,
		Data: make([]byte, 10000),
	})
	assert.Nil(t, err, "%+v", err)
	assert.Equal(t, 10000, len(<-term.stdinCh))

	_, err = srv.WriteDataTerminal(context.Background(), &ccordiumv1.WriteDataTerminalRequest{
		Id:   term.id,
		Data: make([]byte, 10001),
	})
	assert.NotNil(t, err)
	assert.True(t, grpcerr.IsInvalidArg(err))
}

func TestWriteDataTerminalBlocked(t *testing.T) {
	srv := &Server{}
	srv.terminalSrv.termMap = make(map[string]*terminal)
	term := newTestTerminalWithoutShell(srv, "tst-abcd")

	for range cap(term.stdinCh) {
		term.stdinCh <- []byte("a")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	req := &ccordiumv1.WriteDataTerminalRequest{
		Id:   term.id,
		Data: []byte("a"),
	}
	_, err := srv.WriteDataTerminal(ctx, req)
	assert.True(t, errors.Is(err, context.DeadlineExceeded))

	close(term.doneCh)
	_, err = srv.WriteDataTerminal(context.Background(), req)
	assert.NotNil(t, err)
	assert.True(t, grpcerr.IsInvalidArg(err))
}

func newTestTerminalServer(t *testing.T) *Server {
	usr, err := user.Current()
	assert.Nil(t, err)

	ret := &Server{
		initReq: &ccordiumv1.PrepareRequest{},
		ws: &cordiumv1.Workspace{
			Metadata: &metav1.Metadata{
				Name: wsutils.GenWorkspaceName(),
			},
		},
		userInfo: &userInfo{
			name:    usr.Username,
			homeDir: usr.HomeDir,
		},
	}
	ret.terminalSrv.termMap = make(map[string]*terminal)

	return ret
}

func setTestMode(t *testing.T) {
	oldTestMode := ldflags.TestMode
	t.Cleanup(func() { ldflags.TestMode = oldTestMode })
	ldflags.TestMode = "true"
}

func countOpenPTYs(t *testing.T) int {
	entries, err := os.ReadDir("/proc/self/fd")
	assert.Nil(t, err)

	ret := 0
	for _, entry := range entries {
		target, err := os.Readlink(path.Join("/proc/self/fd", entry.Name()))
		if err == nil && (strings.HasSuffix(target, "ptmx") || strings.HasPrefix(target, "/dev/pts/")) {
			ret++
		}
	}

	return ret
}

func TestCreateTerminalLimit(t *testing.T) {
	setTestMode(t)
	srv := newTestTerminalServer(t)

	for i := range 148 {
		newTestTerminalWithoutShell(srv, fmt.Sprintf("tst-a%03d", i))
	}

	var wg sync.WaitGroup
	var created atomic.Int32
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := srv.CreateTerminal(context.Background(), &ccordiumv1.CreateTerminalRequest{})
			if err != nil {
				assert.True(t, grpcerr.IsInvalidArg(err))
				return
			}
			created.Add(1)
			term, ok := srv.terminalSrv.get(resp.Id)
			assert.True(t, ok)
			t.Cleanup(func() {
				term.killAndClose()
				<-term.doneCh
			})
		}()
	}
	wg.Wait()

	assert.Equal(t, int32(2), created.Load())
	assert.Equal(t, 150, srv.terminalSrv.len())
}

func TestCreateTerminalFailure(t *testing.T) {
	setTestMode(t)
	srv := newTestTerminalServer(t)
	t.Setenv("HOME", path.Join(t.TempDir(), "invalid"))

	openPTYs := countOpenPTYs(t)
	for range 5 {
		_, err := srv.CreateTerminal(context.Background(), &ccordiumv1.CreateTerminalRequest{})
		assert.NotNil(t, err)
	}

	assert.Equal(t, 0, srv.terminalSrv.len())
	assert.LessOrEqual(t, countOpenPTYs(t), openPTYs)
}

func TestTerminalKillGoroutines(t *testing.T) {
	setTestMode(t)
	srv := newTestTerminalServer(t)

	countWaiters := func() int {
		buf := make([]byte, 4*1024*1024)
		return strings.Count(string(buf[:runtime.Stack(buf, true)]), "(*terminal).waitAndClose.func1()")
	}
	waiters := countWaiters()

	resp, err := srv.CreateTerminal(context.Background(), &ccordiumv1.CreateTerminalRequest{})
	assert.Nil(t, err, "%+v", err)

	term, ok := srv.terminalSrv.get(resp.Id)
	assert.True(t, ok)
	_, err = srv.RemoveTerminal(context.Background(), &ccordiumv1.RemoveTerminalRequest{
		Id: resp.Id,
	})
	assert.Nil(t, err, "%+v", err)
	<-term.doneCh

	for range 50 {
		if countWaiters() <= waiters {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	assert.LessOrEqual(t, countWaiters(), waiters)
}
