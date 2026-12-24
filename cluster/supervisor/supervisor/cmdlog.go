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

package supervisor

import (
	"bytes"
	"os/exec"
	"strings"
	"time"

	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/pkg/errors"
	"go.uber.org/zap"
)

const (
	maxCmdLogChunkBytes = 32 * 1024
	maxCmdLogTailBytes  = 4 * 1024

	maxFailureMessageBytes = 2000
	maxFailureMessageLines = 10

	redactedSecret = "[REDACTED]"
)

type cmdLogWriter struct {
	publishFn    func(data []byte)
	secrets      []string
	maxSecretLen int

	buf  []byte
	tail []byte
}

func newCmdLogWriter(publishFn func(data []byte), secrets []string) *cmdLogWriter {
	ret := &cmdLogWriter{
		publishFn: publishFn,
	}

	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		ret.secrets = append(ret.secrets, secret)
		ret.maxSecretLen = max(ret.maxSecretLen, len(secret))
	}

	return ret
}

func (w *cmdLogWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)

	switch idx := bytes.LastIndexByte(w.buf, '\n'); {
	case idx >= 0:
		w.flush(idx + 1)
	case len(w.buf) > maxCmdLogChunkBytes+w.maxSecretLen:
		w.flushPartial()
	}

	return len(p), nil
}

func (w *cmdLogWriter) flushPartial() {
	w.buf = w.redact(w.buf)
	if n := len(w.buf) - w.maxSecretLen; n > 0 {
		w.flush(n)
	}
}

func (w *cmdLogWriter) redact(data []byte) []byte {
	for _, secret := range w.secrets {
		data = bytes.ReplaceAll(data, []byte(secret), []byte(redactedSecret))
	}
	return data
}

func (w *cmdLogWriter) flush(n int) {
	if n < 1 {
		return
	}

	data := w.redact(bytes.Clone(w.buf[:n]))
	w.buf = append(w.buf[:0], w.buf[n:]...)

	w.tail = append(w.tail, data...)
	if len(w.tail) > maxCmdLogTailBytes {
		w.tail = bytes.Clone(w.tail[len(w.tail)-maxCmdLogTailBytes:])
	}

	zap.L().Debug("cmd output", zap.ByteString("data", data))

	w.publishFn(data)
}

func (w *cmdLogWriter) close() {
	w.flush(len(w.buf))
}

func (s *Server) runCmdWithLogs(cmd *exec.Cmd,
	typ cordiumv1.ListenLogResponse_Type, secrets ...string) (string, error) {

	stdout := newCmdLogWriter(func(data []byte) {
		s.publishLog(data, typ, cordiumv1.ListenLogResponse_MODE_STDOUT)
	}, secrets)
	stderr := newCmdLogWriter(func(data []byte) {
		s.publishLog(data, typ, cordiumv1.ListenLogResponse_MODE_STDERR)
	}, secrets)

	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = 5 * time.Second

	err := cmd.Run()
	stdout.close()
	stderr.close()

	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return getCmdFailureMessage(stderr.tail), err
	}

	return "", nil
}

func getCmdFailureMessage(tail []byte) string {
	var lines []string
	for line := range strings.Lines(strings.ToValidUTF8(string(tail), "")) {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}

	if len(lines) > maxFailureMessageLines {
		lines = lines[len(lines)-maxFailureMessageLines:]
	}

	ret := strings.Join(lines, "\n")
	if len(ret) > maxFailureMessageBytes {
		ret = strings.ToValidUTF8(ret[len(ret)-maxFailureMessageBytes:], "")
	}

	return ret
}
