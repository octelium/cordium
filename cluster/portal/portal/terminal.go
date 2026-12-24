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
	"sync"
	"time"

	"context"

	"github.com/octelium/cordium/cluster/common/suputils"
	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/pkg/grpcerr"
	"go.uber.org/zap"
)

const terminalReset = "\x1bc"

type terminal struct {
	id    string
	mu    sync.Mutex
	c     *suputils.WorkspaceSupClient
	termC ccordiumv1.TerminalServiceClient

	msgSrvCh chan<- *cordiumv1.ServerMessage

	// sendCh chan struct{}
	// recvCh chan struct{}

	cancelFn context.CancelFunc
	isClosed bool

	stream ccordiumv1.TerminalService_ListenTerminalClient

	onDone func(t *terminal)
}

func newTerminal(
	tid string,
	c *suputils.WorkspaceSupClient,
	msgSrvCh chan<- *cordiumv1.ServerMessage,
	onDone func(t *terminal)) *terminal {
	ret := &terminal{
		c:        c,
		termC:    c.TermC(),
		msgSrvCh: msgSrvCh,
		onDone:   onDone,
	}

	ret.id = tid
	zap.L().Debug("Created new terminal listener",
		zap.String("id", ret.id))

	return ret
}

func (t *terminal) close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.isClosed {
		// zap.S().Debugf("Terminal: %s is already closed. Nothing to be done.", t.id)
		return nil
	}

	zap.S().Debugf("Closing terminal listener: %s", t.id)

	t.isClosed = true

	t.cancelFn()

	zap.S().Debugf("Terminal listener: %s closed", t.id)

	return nil
}

func (t *terminal) waitAndClose(ctx context.Context) error {

	// zap.S().Debugf("Starting wait to close for terminal: %s", t.id)

	<-ctx.Done()
	// zap.S().Debugf("terminal listener: %s wait ended by ctx", t.id)

	return t.close()
}

func (t *terminal) run(ctx context.Context) error {
	var err error
	zap.S().Debugf("Starting running terminal listener: %s", t.id)

	ctx, cancelFn := context.WithCancel(ctx)
	t.cancelFn = cancelFn

	t.stream, err = t.listen(ctx)
	if err != nil {
		cancelFn()
		return err
	}

	go t.startSendLoop(ctx)
	go t.waitAndClose(ctx)

	return nil
}

func (t *terminal) listen(ctx context.Context) (ccordiumv1.TerminalService_ListenTerminalClient, error) {
	return t.termC.ListenTerminal(ctx, &ccordiumv1.ListenTerminalRequest{
		Id: t.id,
	})
}

func (t *terminal) startSendLoop(ctx context.Context) {

	// defer close(t.sendCh)
	if t.onDone != nil {
		defer t.onDone(t)
	}

	zap.L().Debug("Starting send loop for terminal", zap.String("uid", t.id))
	// stupid fix to make sure that TerminalCreated msg is sent first before any data
	time.Sleep(100 * time.Millisecond)

	isClosed, err := t.doSendLoop(ctx, false)

	for attempt := 0; !isClosed && ctx.Err() == nil; attempt++ {
		zap.L().Debug("Terminal stream ended", zap.String("uid", t.id), zap.Error(err))

		if attempt >= 10 || !isTerminalStreamRetriable(err) {
			t.handleSend(ctx, &ccordiumv1.ListenTerminalResponse{
				Type: &ccordiumv1.ListenTerminalResponse_Close_{
					Close: &ccordiumv1.ListenTerminalResponse_Close{},
				},
			})
			return
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}

		t.stream, err = t.listen(ctx)
		if err != nil {
			continue
		}

		startedAt := time.Now()
		isClosed, err = t.doSendLoop(ctx, true)
		if time.Since(startedAt) > time.Minute {
			attempt = 0
		}
	}
}

func isTerminalStreamRetriable(err error) bool {
	return grpcerr.IsUnavailable(err) || grpcerr.IsInternal(err) || grpcerr.IsUnknown(err)
}

func (t *terminal) doSendLoop(ctx context.Context, isReattached bool) (bool, error) {
	for {
		msg, err := t.stream.Recv()
		if err != nil {
			return false, err
		}

		if isReattached {
			isReattached = false
			t.handleSend(ctx, &ccordiumv1.ListenTerminalResponse{
				Type: &ccordiumv1.ListenTerminalResponse_Stdout_{
					Stdout: &ccordiumv1.ListenTerminalResponse_Stdout{
						Data: []byte(terminalReset),
					},
				},
			})
		}

		t.handleSend(ctx, msg)

		if msg.GetClose() != nil {
			return true, nil
		}
	}
}

func (t *terminal) handleSend(ctx context.Context, msg *ccordiumv1.ListenTerminalResponse) error {

	switch msg.Type.(type) {
	case *ccordiumv1.ListenTerminalResponse_Stdout_:
		t.sendMsg(ctx, &cordiumv1.ListenTerminalResponse{
			Type: &cordiumv1.ListenTerminalResponse_Stdout_{
				Stdout: &cordiumv1.ListenTerminalResponse_Stdout{
					Data: msg.GetStdout().Data,
				},
			},
		})
	case *ccordiumv1.ListenTerminalResponse_WindowSize_:
		t.sendMsg(ctx, &cordiumv1.ListenTerminalResponse{
			Type: &cordiumv1.ListenTerminalResponse_WindowSize_{
				WindowSize: &cordiumv1.ListenTerminalResponse_WindowSize{
					Cols: msg.GetWindowSize().Cols,
					Rows: msg.GetWindowSize().Rows,
				},
			},
		})
	case *ccordiumv1.ListenTerminalResponse_Close_:
		t.sendMsg(ctx, &cordiumv1.ListenTerminalResponse{
			Type: &cordiumv1.ListenTerminalResponse_Close_{
				Close: &cordiumv1.ListenTerminalResponse_Close{},
			},
		})
	}

	return nil
}

/*
func (t *terminal) startReceiveLoop(ctx context.Context) {
	defer close(t.recvCh)
	zap.L().Debug("Starting rcv loop for terminal", zap.String("uid", t.id))
	for {
		select {
		case <-ctx.Done():
			zap.L().Debug("ctx done. Exiting terminal recv loop", zap.String("uid", t.id))
			return
		case msg, ok := <-t.msgClientCh:
			if !ok {
				return
			}
			if err := t.handleReceive(ctx, msg); err != nil {
				zap.L().Debug("Could not handle received msg", zap.Error(err))
			}
		}
	}
}
*/

/*
func (t *terminal) handleReceive(ctx context.Context, msg *cordiumv1.ClientMessage) error {
	switch msg.Type.(type) {
	case *cordiumv1.ClientMessage_SetTerminalWindowSizeRequest:

		_, err := t.workspaceCtx.c.TermC().SetWindowSize(ctx, &ccordiumv1.SetWindowSizeRequest{
			Id:     t.id,
			Height: msg.GetChangeWindow().Rows,
			Width:  msg.GetChangeWindow().Cols,
		})
		return err

	case *cordiumv1.ClientMessage_WriteTerminalDataRequest:
		t.activityCtl.Set(t.workspaceCtx.ws.Metadata.Name)

		req := msg.GetWriteTerminalDataRequest()

		_, err := t.workspaceCtx.c.TermC().WriteDataTerminal(ctx, &ccordiumv1.WriteDataTerminalRequest{
			Id:   t.id,
			Data: req.Data,
		})

		return err

	}
	return nil
}
*/

func (t *terminal) sendMsg(ctx context.Context, resp *cordiumv1.ListenTerminalResponse) {
	// zap.S().Debugf("Sending msg data: %s", string(data))
	msg := &cordiumv1.ServerMessage{
		Type: &cordiumv1.ServerMessage_ListenTerminalEvent_{
			ListenTerminalEvent: &cordiumv1.ServerMessage_ListenTerminalEvent{
				Id:                     t.id,
				ListenTerminalResponse: resp,
			},
		},
	}

	select {
	case t.msgSrvCh <- msg:
	case <-ctx.Done():
	}
}

func (m *terminalMap) remove(tid string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if term, ok := m.terminalMap[tid]; ok {
		term.close()
		delete(m.terminalMap, tid)
	}
	return nil
}

func (m *terminalMap) removeTerminal(term *terminal) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, ok := m.terminalMap[term.id]; ok && cur == term {
		delete(m.terminalMap, term.id)
	}
	term.close()
}
