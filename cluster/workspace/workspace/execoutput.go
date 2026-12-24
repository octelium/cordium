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
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/pkg/errors"
	"go.uber.org/zap"
	"golang.org/x/sys/unix"
)

const (
	execOutputDelay = 5 * time.Second

	execStartFailureExitCode = 126
)

type execOutput struct {
	sendFn        func(resp *cordiumv1.ExecResponse) error
	sendMu        sync.Mutex
	isSendStopped bool

	exitCh chan struct{}

	readers []*os.File
	writers []*os.File
	wg      sync.WaitGroup
}

func newExecOutput(sendFn func(resp *cordiumv1.ExecResponse) error) *execOutput {
	return &execOutput{
		sendFn: sendFn,
		exitCh: make(chan struct{}),
	}
}

func (o *execOutput) setCmd(cmd *exec.Cmd) error {
	for range 2 {
		r, w, err := os.Pipe()
		if err != nil {
			o.close()
			return err
		}
		o.readers = append(o.readers, r)
		o.writers = append(o.writers, w)
	}

	cmd.Stdout = o.writers[0]
	cmd.Stderr = o.writers[1]

	return nil
}

func (o *execOutput) close() {
	for _, f := range append(o.readers, o.writers...) {
		f.Close()
	}
}

func (o *execOutput) start() {
	for _, w := range o.writers {
		w.Close()
	}

	o.wg.Add(2)
	go o.copy(o.readers[0], getExecStdoutResponse)
	go o.copy(o.readers[1], getExecStderrResponse)
}

func (o *execOutput) copy(r *os.File, respFn func(data []byte) *cordiumv1.ExecResponse) {
	defer o.wg.Done()
	defer r.Close()

	err := o.copyFrom(r, respFn)
	if err != nil && errors.Is(err, os.ErrDeadlineExceeded) {
		err = o.copyPending(r, respFn)
	}
	if err != nil {
		zap.L().Debug("Could not copy the entire exec output", zap.Error(err))
	}
}

func (o *execOutput) copyFrom(r io.Reader, respFn func(data []byte) *cordiumv1.ExecResponse) error {
	buf := make([]byte, 32*1024)

	for {
		n, err := r.Read(buf)
		if n > 0 {
			if err := o.send(respFn(bytes.Clone(buf[:n]))); err != nil {
				return err
			}
		}

		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (o *execOutput) copyPending(r *os.File, respFn func(data []byte) *cordiumv1.ExecResponse) error {
	conn, err := r.SyscallConn()
	if err != nil {
		return err
	}

	var pendingBytes int
	var ioctlErr error
	if err := conn.Control(func(fd uintptr) {
		pendingBytes, ioctlErr = unix.IoctlGetInt(int(fd), unix.TIOCINQ)
	}); err != nil {
		return err
	}
	if ioctlErr != nil {
		return ioctlErr
	}

	if err := r.SetReadDeadline(time.Time{}); err != nil {
		return err
	}

	return o.copyFrom(io.LimitReader(r, int64(pendingBytes)), respFn)
}

func (o *execOutput) send(resp *cordiumv1.ExecResponse) error {
	o.sendMu.Lock()
	defer o.sendMu.Unlock()

	if o.isSendStopped {
		return errors.Errorf("The exec stream is closed")
	}

	return o.sendFn(resp)
}

func (o *execOutput) stopSend() {
	o.sendMu.Lock()
	defer o.sendMu.Unlock()

	o.isSendStopped = true
}

func (o *execOutput) sendExit(code int) {
	defer close(o.exitCh)

	deadline := time.Now().Add(execOutputDelay)
	for _, r := range o.readers {
		_ = r.SetReadDeadline(deadline)
	}
	o.wg.Wait()

	if err := o.send(&cordiumv1.ExecResponse{
		Type: &cordiumv1.ExecResponse_Exit_{
			Exit: &cordiumv1.ExecResponse_Exit{
				Code: int32(code),
			},
		},
	}); err != nil {
		zap.L().Debug("Could not send the exec exit code", zap.Error(err))
	}
}

func getExecStdoutResponse(data []byte) *cordiumv1.ExecResponse {
	return &cordiumv1.ExecResponse{
		Type: &cordiumv1.ExecResponse_Stdout_{
			Stdout: &cordiumv1.ExecResponse_Stdout{
				Data: data,
			},
		},
	}
}

func getExecStderrResponse(data []byte) *cordiumv1.ExecResponse {
	return &cordiumv1.ExecResponse{
		Type: &cordiumv1.ExecResponse_Stderr_{
			Stderr: &cordiumv1.ExecResponse_Stderr{
				Data: data,
			},
		},
	}
}
