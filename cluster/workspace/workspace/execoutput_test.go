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
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/octelium/cordium/cluster/common/wsutils"
	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/apis/main/metav1"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type tstExecResult struct {
	stdout   []byte
	stderr   []byte
	exitCode int32
}

func newTestExecClient(t *testing.T) (*Server, ccordiumv1.TerminalServiceClient) {
	srv, err := NewServer(context.Background())
	assert.Nil(t, err)
	srv.ws = &cordiumv1.Workspace{
		Metadata: &metav1.Metadata{
			Name: wsutils.GenWorkspaceName(),
		},
	}
	srv.taskManager = newTestTaskManager()

	sockPath := path.Join(t.TempDir(), "workspace.sock")
	lis, err := net.Listen("unix", sockPath)
	assert.Nil(t, err)

	grpcSrv := grpc.NewServer()
	ccordiumv1.RegisterTerminalServiceServer(grpcSrv, srv)
	go grpcSrv.Serve(lis)
	t.Cleanup(grpcSrv.Stop)

	conn, err := grpc.NewClient(fmt.Sprintf("unix://%s", sockPath),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	assert.Nil(t, err)
	t.Cleanup(func() {
		conn.Close()
	})

	return srv, ccordiumv1.NewTerminalServiceClient(conn)
}

func doTestExec(t *testing.T, c ccordiumv1.TerminalServiceClient,
	req *cordiumv1.ExecRequest_Request, readDelay time.Duration) *tstExecResult {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	strm, err := c.Exec(ctx)
	assert.Nil(t, err)
	err = strm.Send(&cordiumv1.ExecRequest{
		Type: &cordiumv1.ExecRequest_Request_{
			Request: req,
		},
	})
	assert.Nil(t, err)

	time.Sleep(readDelay)

	ret := &tstExecResult{}
	for {
		msg, err := strm.Recv()
		if err != nil {
			t.Fatalf("Could not receive the exit code: %+v", err)
		}

		switch msg.Type.(type) {
		case *cordiumv1.ExecResponse_Stdout_:
			ret.stdout = append(ret.stdout, msg.GetStdout().Data...)
		case *cordiumv1.ExecResponse_Stderr_:
			ret.stderr = append(ret.stderr, msg.GetStderr().Data...)
		case *cordiumv1.ExecResponse_Exit_:
			ret.exitCode = msg.GetExit().Code

			_, err := strm.Recv()
			assert.ErrorIs(t, err, io.EOF)
			return ret
		}
	}
}

func TestExecOutput(t *testing.T) {
	setTestMode(t)

	run := func(name string, fn func(t *testing.T, srv *Server, c ccordiumv1.TerminalServiceClient)) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			srv, c := newTestExecClient(t)
			fn(t, srv, c)

			assert.Eventually(t, func() bool {
				return srv.taskManager.runningTasksLen() == 0
			}, 10*time.Second, 10*time.Millisecond)
		})
	}

	run("a large output is entirely received", func(t *testing.T, srv *Server, c ccordiumv1.TerminalServiceClient) {
		ret := doTestExec(t, c, &cordiumv1.ExecRequest_Request{
			Command: `head -c 20000000 /dev/zero | tr '\0' o; head -c 5000000 /dev/zero | tr '\0' e >&2; exit 3`,
		}, 0)
		assert.Equal(t, int32(3), ret.exitCode)
		assert.Equal(t, 20000000, bytes.Count(ret.stdout, []byte("o")))
		assert.Equal(t, 5000000, bytes.Count(ret.stderr, []byte("e")))
	})

	run("the output order is retained", func(t *testing.T, srv *Server, c ccordiumv1.TerminalServiceClient) {
		var expected strings.Builder
		for i := range 20000 {
			fmt.Fprintf(&expected, "%d\n", i+1)
		}

		ret := doTestExec(t, c, &cordiumv1.ExecRequest_Request{
			Command: "seq 1 20000",
		}, 0)
		assert.Equal(t, int32(0), ret.exitCode)
		assert.True(t, expected.String() == string(ret.stdout))
	})

	run("a client that is slower than the output delay", func(t *testing.T, srv *Server, c ccordiumv1.TerminalServiceClient) {
		ret := doTestExec(t, c, &cordiumv1.ExecRequest_Request{
			Command: `head -c 180000 /dev/zero | tr '\0' o; printf end; exit 4`,
		}, execOutputDelay+2*time.Second)
		assert.Equal(t, int32(4), ret.exitCode)
		assert.Equal(t, 180003, len(ret.stdout))
		assert.True(t, bytes.HasSuffix(ret.stdout, []byte("end")))
	})

	for name, command := range map[string]string{
		"a silent leftover child":        `sleep 60 & echo done`,
		"a leftover child that writes":   `(for i in $(seq 1 3000); do echo tick; sleep 0.01; done) & echo done`,
		"a leftover child that is quick": `(sleep 1; echo tick) & echo done`,
	} {
		run(name, func(t *testing.T, srv *Server, c ccordiumv1.TerminalServiceClient) {
			startedAt := time.Now()
			ret := doTestExec(t, c, &cordiumv1.ExecRequest_Request{
				Command: command,
			}, 0)
			assert.Equal(t, int32(0), ret.exitCode)
			assert.Contains(t, string(ret.stdout), "done\n")
			assert.Less(t, time.Since(startedAt), 4*execOutputDelay)
		})
	}

	run("a killed command", func(t *testing.T, srv *Server, c ccordiumv1.TerminalServiceClient) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		strm, err := c.Exec(ctx)
		assert.Nil(t, err)
		assert.Nil(t, strm.Send(&cordiumv1.ExecRequest{
			Type: &cordiumv1.ExecRequest_Request_{
				Request: &cordiumv1.ExecRequest_Request{
					Command: "echo started; exec sleep 60",
				},
			},
		}))

		msg, err := strm.Recv()
		assert.Nil(t, err)
		assert.Equal(t, "started\n", string(msg.GetStdout().GetData()))

		assert.Nil(t, strm.Send(&cordiumv1.ExecRequest{
			Type: &cordiumv1.ExecRequest_Kill_{
				Kill: &cordiumv1.ExecRequest_Kill{},
			},
		}))

		msg, err = strm.Recv()
		assert.Nil(t, err)
		assert.Equal(t, int32(-1), msg.GetExit().GetCode())
	})

	run("a client that disconnects", func(t *testing.T, srv *Server, c ccordiumv1.TerminalServiceClient) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		strm, err := c.Exec(ctx)
		assert.Nil(t, err)
		assert.Nil(t, strm.Send(&cordiumv1.ExecRequest{
			Type: &cordiumv1.ExecRequest_Request_{
				Request: &cordiumv1.ExecRequest_Request{
					Command: "yes",
				},
			},
		}))

		_, err = strm.Recv()
		assert.Nil(t, err)
		assert.Equal(t, 1, srv.taskManager.runningTasksLen())
	})

	run("a command that cannot be started", func(t *testing.T, srv *Server, c ccordiumv1.TerminalServiceClient) {
		ret := doTestExec(t, c, &cordiumv1.ExecRequest_Request{
			Command:    "echo done",
			WorkingDir: "/does/not/exist",
		}, 0)
		assert.Equal(t, int32(execStartFailureExitCode), ret.exitCode)
		assert.Empty(t, ret.stdout)
		assert.Contains(t, string(ret.stderr), "/does/not/exist")
	})
}
