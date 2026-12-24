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
	"fmt"
	"os"
	"os/user"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"context"

	"github.com/octelium/cordium/cluster/common/tests"
	"github.com/octelium/cordium/cluster/common/wsutils"
	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/pkg/utils/ldflags"
	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"
)

func TestTask(t *testing.T) {

	ctx := context.Background()

	tst, err := tests.Initialize(nil)
	assert.Nil(t, err, "%+v", err)
	t.Cleanup(func() {
		tst.Destroy()
	})

	srv, err := NewServer(ctx)
	assert.Nil(t, err)

	err = srv.setShell()
	assert.Nil(t, err)

	defer srv.Close()

	curUsr, err := user.Current()
	assert.Nil(t, err)

	uid, _ := strconv.Atoi(curUsr.Uid)
	gid, _ := strconv.Atoi(curUsr.Gid)

	grp, _ := user.LookupGroupId(curUsr.Gid)

	srv.userInfo = &userInfo{
		name:    curUsr.Name,
		uid:     uid,
		gid:     gid,
		homeDir: curUsr.HomeDir,
		group:   grp.Name,
	}

	srv.initReq = &ccordiumv1.PrepareRequest{
		Workspace: &cordiumv1.Workspace{
			Spec:   &cordiumv1.Workspace_Spec{},
			Status: &cordiumv1.Workspace_Status{},
		},
		Space: &cordiumv1.Space{
			Spec:   &cordiumv1.Space_Spec{},
			Status: &cordiumv1.Space_Status{},
		},
	}

	srv.spec, err = wsutils.MergeSpec(&wsutils.MergeSpecReq{
		Workspace: srv.initReq.Workspace,
		Template:  srv.initReq.Template,
	})
	assert.Nil(t, err)

	tm, err := srv.newTaskManager()
	assert.Nil(t, err)

	tm.tasks = nil

	zap.L().Debug("tm shellPath", zap.String("val", tm.shellPath))

	task, err := tm.newTask(&cordiumv1.Workspace_Spec_Runtime_Task{
		Name: "ls",
		Run: `
ls
uname -a`,
		Type: cordiumv1.Workspace_Spec_Runtime_Task_POST_START,
	})
	assert.Nil(t, err)
	tm.tasks = append(tm.tasks, task)

	err = tm.run()
	assert.Nil(t, err)

	err = tm.close()
	assert.Nil(t, err)

	{
		task, err := tm.newTask(&cordiumv1.Workspace_Spec_Runtime_Task{
			Name: "bash",
			Run: `
#!/bin/bash
if false; then
	echo "True"
else
	echo "False"
fi`,
			Type: cordiumv1.Workspace_Spec_Runtime_Task_POST_START,
		})
		assert.Nil(t, err)
		tm.tasks = append(tm.tasks, task)

		err = tm.run()
		assert.Nil(t, err)

	}

	{
		task, err := tm.newTask(&cordiumv1.Workspace_Spec_Runtime_Task{
			Name: "ls2",
			Run: `
ls -la
command-that-does-not-exist`,
			Type:      cordiumv1.Workspace_Spec_Runtime_Task_POST_START,
			OnFailure: cordiumv1.Workspace_Spec_Runtime_Task_ON_FAILURE_ABORT,
		})
		assert.Nil(t, err)
		tm.tasks = append(tm.tasks, task)

		err = task.run(ctx)
		assert.NotNil(t, err)

	}

}

func newTestTaskManager() *taskManager {
	return &taskManager{
		shellPath:      "/bin/sh",
		userInfo:       &userInfo{},
		eventPublisher: newEventPublisher(),
		srv: &Server{
			env: os.Environ(),
		},
		runningTasks: make(map[string]*task),
	}
}

func TestTaskOutputBeforeExit(t *testing.T) {
	tm := newTestTaskManager()
	tm.eventPublisher.sendTimeout = time.Hour

	sub := tm.eventPublisher.subscribe()
	defer tm.eventPublisher.unsubscribe(sub.id)
	fillTestSubscription(tm.eventPublisher, sub)

	tsk, err := tm.newTask(&cordiumv1.Workspace_Spec_Runtime_Task{
		Name: "output",
		Run: `printf begin
sleep 0.2
head -c 50000 /dev/zero | tr '\0' o
head -c 50000 /dev/zero | tr '\0' e >&2
printf end
exit 3`,
		Type:      cordiumv1.Workspace_Spec_Runtime_Task_POST_START,
		OnFailure: cordiumv1.Workspace_Spec_Runtime_Task_ON_FAILURE_ABORT,
	})
	assert.Nil(t, err)

	listenCh, unsub := tsk.listenBroker.Subscribe()
	defer unsub()

	var execResps []*cordiumv1.ExecResponse
	listenDoneCh := make(chan struct{})
	go func() {
		defer close(listenDoneCh)
		for resp := range listenCh {
			execResps = append(execResps, resp)
		}
	}()

	runErrCh := make(chan error, 1)
	go func() {
		runErrCh <- tsk.run(context.Background())
	}()

	time.Sleep(time.Second)

	for i := 0; i < cap(sub.resp); i++ {
		<-sub.resp
	}

	var stdout, stderr []byte
	var failure *cordiumv1.Workspace_Status_Failure
	for failure == nil {
		select {
		case event := <-sub.resp:
			switch {
			case event.GetFailure() != nil:
				failure = event.GetFailure()
			case event.GetListenLogResponse().Mode == cordiumv1.ListenLogResponse_MODE_STDOUT:
				stdout = append(stdout, event.GetListenLogResponse().Data...)
			default:
				stderr = append(stderr, event.GetListenLogResponse().Data...)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("Could not receive the task failure")
		}
	}

	expectedStdout := "begin" + strings.Repeat("o", 50000) + "end"
	expectedStderr := strings.Repeat("e", 50000)

	assert.Equal(t, len(expectedStdout), len(stdout))
	assert.True(t, string(stdout) == expectedStdout)
	assert.Equal(t, len(expectedStderr), len(stderr))
	assert.True(t, string(stderr) == expectedStderr)

	assert.Equal(t, "output", failure.GetTask().Name)
	assert.Equal(t, int32(3), failure.GetTask().ExitCode)

	select {
	case err := <-runErrCh:
		assert.NotNil(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("The task run did not return")
	}

	select {
	case <-listenDoneCh:
	case <-time.After(10 * time.Second):
		t.Fatal("The task broker was not closed")
	}

	assert.True(t, len(execResps) > 0)
	stdout, stderr = nil, nil
	for i, resp := range execResps {
		switch resp.Type.(type) {
		case *cordiumv1.ExecResponse_Stdout_:
			stdout = append(stdout, resp.GetStdout().Data...)
		case *cordiumv1.ExecResponse_Stderr_:
			stderr = append(stderr, resp.GetStderr().Data...)
		case *cordiumv1.ExecResponse_Exit_:
			assert.Equal(t, len(execResps)-1, i)
			assert.Equal(t, int32(3), resp.GetExit().Code)
		}
	}

	assert.NotNil(t, execResps[len(execResps)-1].GetExit())
	assert.Equal(t, len(expectedStdout), len(stdout))
	assert.True(t, string(stdout) == expectedStdout)
	assert.Equal(t, len(expectedStderr), len(stderr))
	assert.True(t, string(stderr) == expectedStderr)
}

func TestTaskOrphanedOutput(t *testing.T) {
	tm := newTestTaskManager()

	sub := tm.eventPublisher.subscribe()
	defer tm.eventPublisher.unsubscribe(sub.id)

	tsk, err := tm.newTask(&cordiumv1.Workspace_Spec_Runtime_Task{
		Name:      "orphan",
		Run:       "sleep 60 & printf $!",
		Type:      cordiumv1.Workspace_Spec_Runtime_Task_POST_START,
		OnFailure: cordiumv1.Workspace_Spec_Runtime_Task_ON_FAILURE_ABORT,
	})
	assert.Nil(t, err)

	listenCh, unsub := tsk.listenBroker.Subscribe()
	defer unsub()

	startedAt := time.Now()
	err = tsk.run(context.Background())
	assert.Nil(t, err)
	assert.True(t, time.Since(startedAt) < 30*time.Second)

	var pid int
	select {
	case event := <-sub.resp:
		pid, err = strconv.Atoi(string(event.GetListenLogResponse().Data))
		assert.Nil(t, err)
	default:
		t.Fatal("Could not receive the task output")
	}

	if pid > 0 {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}

	var lastResp *cordiumv1.ExecResponse
	for resp := range listenCh {
		lastResp = resp
	}

	assert.NotNil(t, lastResp.GetExit())
	assert.Equal(t, int32(0), lastResp.GetExit().Code)
}

func TestTaskCloseKillsChildren(t *testing.T) {
	oldTestMode := ldflags.TestMode
	t.Cleanup(func() { ldflags.TestMode = oldTestMode })
	ldflags.TestMode = "false"

	tm := newTestTaskManager()

	sub := tm.eventPublisher.subscribe()
	defer tm.eventPublisher.unsubscribe(sub.id)

	tsk, err := tm.newTask(&cordiumv1.Workspace_Spec_Runtime_Task{
		Name: "children",
		Run: `(trap '' TERM; exec sleep 60) >/dev/null 2>&1 &
printf $!
wait`,
		Type:         cordiumv1.Workspace_Spec_Runtime_Task_POST_START,
		IsBackground: true,
	})
	assert.Nil(t, err)

	err = tsk.run(context.Background())
	assert.Nil(t, err)

	var pid int
	select {
	case event := <-sub.resp:
		pid, err = strconv.Atoi(string(event.GetListenLogResponse().Data))
		assert.Nil(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Could not receive the task output")
	}
	t.Cleanup(func() {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	})

	time.Sleep(200 * time.Millisecond)
	err = tsk.close()
	assert.Nil(t, err)

	isRunning := func() bool {
		content, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		return err == nil && !strings.Contains(string(content), ") Z ")
	}

	for range 100 {
		if !isRunning() {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	assert.False(t, isRunning())
}

func TestTaskBackgroundFailure(t *testing.T) {
	for _, tc := range []struct {
		name         string
		isBackground bool
	}{
		{
			name:         "background",
			isBackground: true,
		},
		{
			name: "foreground",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tm := newTestTaskManager()

			sub := tm.eventPublisher.subscribe()
			defer tm.eventPublisher.unsubscribe(sub.id)

			tsk, err := tm.newTask(&cordiumv1.Workspace_Spec_Runtime_Task{
				Name:         "failing",
				Run:          "exit 9",
				Type:         cordiumv1.Workspace_Spec_Runtime_Task_POST_START,
				IsBackground: tc.isBackground,
				OnFailure:    cordiumv1.Workspace_Spec_Runtime_Task_ON_FAILURE_ABORT,
			})
			assert.Nil(t, err)

			err = tsk.run(context.Background())
			assert.Equal(t, tc.isBackground, err == nil)

			for range 50 {
				if tm.runningTasksLen() == 0 {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			assert.Equal(t, 0, tm.runningTasksLen())
			time.Sleep(200 * time.Millisecond)

			var failure *cordiumv1.Workspace_Status_Failure
			for range len(sub.resp) {
				if event := <-sub.resp; event.GetFailure() != nil {
					failure = event.GetFailure()
				}
			}

			if tc.isBackground {
				assert.Nil(t, failure)
			} else {
				assert.Equal(t, "failing", failure.GetTask().GetName())
				assert.Equal(t, int32(9), failure.GetTask().GetExitCode())
			}
		})
	}
}
