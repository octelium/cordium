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
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc"
)

func getTestLogs(events []*ccordiumv1.ListenEventResponse, mode cordiumv1.ListenLogResponse_Mode) string {
	var ret strings.Builder
	for _, event := range events {
		if log := event.GetListenLogResponse(); log.GetMode() == mode {
			ret.Write(log.Data)
		}
	}
	return ret.String()
}

func TestRunCmdWithLogs(t *testing.T) {
	ctx := context.Background()

	run := func(script string, secrets ...string) (*Server, string, error) {
		srv := &Server{
			eventPublisher: &eventPublisher{
				subMap: make(map[string]*eventSubscription),
			},
		}
		msg, err := srv.runCmdWithLogs(exec.CommandContext(ctx, "sh", "-c", script),
			cordiumv1.ListenLogResponse_TYPE_PULLING_IMAGE, secrets...)
		return srv, msg, err
	}

	t.Run("the output is entirely published", func(t *testing.T) {
		srv, msg, err := run(`echo out; echo err >&2; printf last`)
		assert.Nil(t, err)
		assert.Empty(t, msg)
		assert.Equal(t, "out\nlast",
			getTestLogs(srv.eventPublisher.logHistory, cordiumv1.ListenLogResponse_MODE_STDOUT))
		assert.Equal(t, "err\n",
			getTestLogs(srv.eventPublisher.logHistory, cordiumv1.ListenLogResponse_MODE_STDERR))
		for _, event := range srv.eventPublisher.logHistory {
			assert.Equal(t, cordiumv1.ListenLogResponse_TYPE_PULLING_IMAGE, event.GetListenLogResponse().Type)
			assert.True(t, event.GetListenLogResponse().CreatedAt.IsValid())
		}
	})

	t.Run("a long line does not block the command", func(t *testing.T) {
		srv, _, err := run(`head -c 300000 /dev/zero | tr '\0' a; echo; echo done`)
		assert.Nil(t, err)
		assert.Equal(t, strings.Repeat("a", 300000)+"\ndone\n",
			getTestLogs(srv.eventPublisher.logHistory, cordiumv1.ListenLogResponse_MODE_STDOUT))
	})

	t.Run("the failure message has the last lines of stderr", func(t *testing.T) {
		_, msg, err := run(`for i in $(seq 1 50); do echo "line $i" >&2; done; echo out; echo "Error: unauthorized" >&2; exit 125`)
		assert.NotNil(t, err)

		lines := strings.Split(msg, "\n")
		assert.Equal(t, maxFailureMessageLines, len(lines))
		assert.Equal(t, "line 42", lines[0])
		assert.Equal(t, "Error: unauthorized", lines[len(lines)-1])
	})

	t.Run("secrets are not published", func(t *testing.T) {
		srv, msg, err := run(`echo "password is s3cr3t"; printf 'Error: s3cr'>&2; sleep 0.2; printf '3t is invalid\n' >&2; exit 1`,
			"s3cr3t", "")
		assert.NotNil(t, err)
		assert.Equal(t, "Error: [REDACTED] is invalid", msg)
		assert.Equal(t, "password is [REDACTED]\n",
			getTestLogs(srv.eventPublisher.logHistory, cordiumv1.ListenLogResponse_MODE_STDOUT))
		assert.Equal(t, "Error: [REDACTED] is invalid\n",
			getTestLogs(srv.eventPublisher.logHistory, cordiumv1.ListenLogResponse_MODE_STDERR))
	})

	t.Run("a leftover child process does not block the command", func(t *testing.T) {
		startedAt := time.Now()
		srv, _, err := run(`sleep 30 & echo done`)
		assert.Nil(t, err)
		assert.Less(t, time.Since(startedAt), 20*time.Second)
		assert.Equal(t, "done\n",
			getTestLogs(srv.eventPublisher.logHistory, cordiumv1.ListenLogResponse_MODE_STDOUT))
	})
}

func TestCmdLogWriterSecrets(t *testing.T) {
	secret := strings.Repeat("s", 40)
	in := strings.Repeat("a", maxCmdLogChunkBytes+30) + secret + strings.Repeat("b", 2*maxCmdLogChunkBytes)

	for _, size := range []int{1000, 32 * 1024, len(in)} {
		var out strings.Builder
		w := newCmdLogWriter(func(data []byte) {
			out.Write(data)
		}, []string{secret})

		for i := 0; i < len(in); i += size {
			n, err := w.Write([]byte(in[i:min(i+size, len(in))]))
			assert.Nil(t, err)
			assert.Equal(t, min(size, len(in)-i), n)
		}
		w.close()

		assert.Equal(t, strings.ReplaceAll(in, secret, redactedSecret), out.String())
	}
}

func TestGetCmdFailureMessage(t *testing.T) {
	assert.Empty(t, getCmdFailureMessage(nil))
	assert.Empty(t, getCmdFailureMessage([]byte("\n \n")))
	assert.Equal(t, "a\nb", getCmdFailureMessage([]byte("a\r\n\n  b  \n")))
	assert.Equal(t, "ab", getCmdFailureMessage([]byte("a\xffb")))

	ret := getCmdFailureMessage([]byte(strings.Repeat("é", maxFailureMessageBytes)))
	assert.True(t, utf8.ValidString(ret))
	assert.LessOrEqual(t, len(ret), maxFailureMessageBytes)
}

type tstEventStream struct {
	grpc.ServerStream
	ctx    context.Context
	events chan *ccordiumv1.ListenEventResponse
}

func (s *tstEventStream) Context() context.Context {
	return s.ctx
}

func (s *tstEventStream) Send(event *ccordiumv1.ListenEventResponse) error {
	s.events <- event
	return nil
}

func TestEventLogHistory(t *testing.T) {
	srv := &Server{
		eventPublisher: &eventPublisher{
			subMap: make(map[string]*eventSubscription),
		},
	}

	publish := func(data string) {
		srv.publishLog([]byte(data), cordiumv1.ListenLogResponse_TYPE_BUILDING_IMAGE,
			cordiumv1.ListenLogResponse_MODE_STDERR)
	}

	publish("first")
	srv.eventPublisher.publish(&ccordiumv1.ListenEventResponse{
		Type: &ccordiumv1.ListenEventResponse_Failure{
			Failure: &cordiumv1.Workspace_Status_Failure{},
		},
	})
	publish("second")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	strm := &tstEventStream{
		ctx:    ctx,
		events: make(chan *ccordiumv1.ListenEventResponse, 100),
	}
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- srv.ListenEvent(&ccordiumv1.ListenEventRequest{}, strm)
	}()

	assert.Equal(t, "first", string((<-strm.events).GetListenLogResponse().GetData()))
	assert.Equal(t, "second", string((<-strm.events).GetListenLogResponse().GetData()))
	publish("third")
	assert.Equal(t, "third", string((<-strm.events).GetListenLogResponse().GetData()))
	assert.Equal(t, 0, len(strm.events))

	cancel()
	assert.Nil(t, <-doneCh)

	chunk := strings.Repeat("a", 100*1024)
	for range 30 {
		publish(chunk)
	}
	publish("last")

	history := srv.eventPublisher.subscribe().logHistory
	assert.LessOrEqual(t, srv.eventPublisher.logHistoryBytes, maxLogHistoryBytes)
	assert.Equal(t, 11, len(history))
	assert.Equal(t, "last", string(history[len(history)-1].GetListenLogResponse().Data))
}
