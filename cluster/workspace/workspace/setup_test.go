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
	"context"
	"path"
	"testing"
	"time"

	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/cluster/common/vutils"
	"github.com/stretchr/testify/assert"
)

func newTestSetupServer(t *testing.T, spec *cordiumv1.Workspace_Spec) *Server {
	setTestMode(t)

	oldSetupStatePath := setupStatePath
	t.Cleanup(func() { setupStatePath = oldSetupStatePath })
	setupStatePath = path.Join(t.TempDir(), "setup-done")

	srv, err := NewServer(context.Background())
	assert.Nil(t, err)

	srv.shellPath = "/bin/sh"
	srv.userInfo = &userInfo{}
	srv.isFreshRun = true
	srv.spec = spec
	srv.initReq = &ccordiumv1.PrepareRequest{
		Workspace: &cordiumv1.Workspace{
			Spec: spec,
			Status: &cordiumv1.Workspace_Status{
				IsBuild: true,
			},
		},
	}

	return srv
}

func TestSetupDone(t *testing.T) {
	ctx := context.Background()

	for _, tc := range []struct {
		name     string
		onCreate string
		onStart  string
		isErr    bool
		isDone   bool
	}{
		{"success", "true", "true", false, true},
		{"failing ON_CREATE task", "exit 1", "true", true, false},
		{"failing POST_START task", "true", "exit 1", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newTestSetupServer(t, &cordiumv1.Workspace_Spec{
				Runtime: &cordiumv1.Workspace_Spec_Runtime{
					Tasks: []*cordiumv1.Workspace_Spec_Runtime_Task{
						{
							Name:      "create",
							Run:       tc.onCreate,
							Type:      cordiumv1.Workspace_Spec_Runtime_Task_ON_CREATE,
							OnFailure: cordiumv1.Workspace_Spec_Runtime_Task_ON_FAILURE_ABORT,
						},
						{
							Name:      "start",
							Run:       tc.onStart,
							Type:      cordiumv1.Workspace_Spec_Runtime_Task_POST_START,
							OnFailure: cordiumv1.Workspace_Spec_Runtime_Task_ON_FAILURE_ABORT,
						},
					},
				},
			})

			err := srv.completeRepoClone(ctx)
			assert.Nil(t, err)

			tm, err := srv.newTaskManager()
			assert.Nil(t, err)

			err = tm.run()
			assert.Equal(t, tc.isErr, err != nil, "%+v", err)
			assert.Equal(t, tc.isDone, vutils.FSPathExists(setupStatePath))
		})
	}
}

func TestSetupDoneWaitsForRepos(t *testing.T) {
	srv := newTestSetupServer(t, &cordiumv1.Workspace_Spec{})

	srv.setSetupDone()
	time.Sleep(100 * time.Millisecond)
	assert.False(t, vutils.FSPathExists(setupStatePath))

	close(srv.repoDoneCh)
	assert.Eventually(t, func() bool {
		return vutils.FSPathExists(setupStatePath)
	}, 5*time.Second, 10*time.Millisecond)
}
