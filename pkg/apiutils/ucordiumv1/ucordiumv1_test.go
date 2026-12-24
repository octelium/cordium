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

package ucordiumv1

import (
	"testing"
	"time"

	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/pkg/common/pbutils"
)

func TestSetState(t *testing.T) {
	setAt := pbutils.Timestamp(time.Now().Add(-time.Hour))
	ws := ToWorkspace(&cordiumv1.Workspace{
		Status: &cordiumv1.Workspace_Status{
			State:             cordiumv1.Workspace_Status_RUNNING,
			CurrentStateSetAt: setAt,
		},
	})

	ws.SetState(cordiumv1.Workspace_Status_STOPPING_REQUEST)

	if ws.Status.State != cordiumv1.Workspace_Status_STOPPING_REQUEST {
		t.Errorf("got state %s", ws.Status.State)
	}
	if ws.Status.LastState != cordiumv1.Workspace_Status_RUNNING {
		t.Errorf("got last state %s", ws.Status.LastState)
	}
	if !pbutils.IsEqual(setAt, ws.Status.LastStateSetAt) {
		t.Errorf("got lastStateSetAt %v, want %v", ws.Status.LastStateSetAt, setAt)
	}
	if !ws.Status.CurrentStateSetAt.AsTime().After(setAt.AsTime()) {
		t.Errorf("got currentStateSetAt %v", ws.Status.CurrentStateSetAt)
	}
}

func TestWorkspaceStates(t *testing.T) {
	type res struct {
		isPreRunning         bool
		isActive             bool
		isInitializing       bool
		isRunning            bool
		isPreparingOrRunning bool
		isStopped            bool
		isStopping           bool
		isStoppingOrStopped  bool
	}

	states := map[cordiumv1.Workspace_Status_State]res{
		cordiumv1.Workspace_Status_UNKNOWN: {},
		cordiumv1.Workspace_Status_INIT_REQUEST: {
			isPreRunning: true, isActive: true, isInitializing: true,
		},
		cordiumv1.Workspace_Status_INITIALIZING: {
			isPreRunning: true, isActive: true, isInitializing: true,
		},
		cordiumv1.Workspace_Status_PULLING_IMAGE: {
			isPreRunning: true, isActive: true,
		},
		cordiumv1.Workspace_Status_BUILDING_IMAGE: {
			isPreRunning: true, isActive: true,
		},
		cordiumv1.Workspace_Status_STARTING_RUNTIME: {
			isPreRunning: true, isActive: true,
		},
		cordiumv1.Workspace_Status_PREPARING: {
			isPreRunning: true, isActive: true, isPreparingOrRunning: true,
		},
		cordiumv1.Workspace_Status_RUNNING: {
			isActive: true, isRunning: true, isPreparingOrRunning: true,
		},
		cordiumv1.Workspace_Status_STOPPING_REQUEST: {
			isActive: true, isStopping: true, isStoppingOrStopped: true,
		},
		cordiumv1.Workspace_Status_STOPPING: {
			isActive: true, isStopping: true, isStoppingOrStopped: true,
		},
		cordiumv1.Workspace_Status_STOPPED: {
			isStopped: true, isStoppingOrStopped: true,
		},
	}

	if len(states) != len(cordiumv1.Workspace_Status_State_name) {
		t.Fatalf("got %d states, want %d", len(states), len(cordiumv1.Workspace_Status_State_name))
	}

	for state, expected := range states {
		t.Run(state.String(), func(t *testing.T) {
			ws := ToWorkspace(&cordiumv1.Workspace{
				Status: &cordiumv1.Workspace_Status{
					State: state,
				},
			})

			got := res{
				isPreRunning:         ws.IsPreRunning(),
				isActive:             ws.IsActive(),
				isInitializing:       ws.IsInitializing(),
				isRunning:            ws.IsRunning(),
				isPreparingOrRunning: ws.IsPreparingOrRunning(),
				isStopped:            ws.IsStopped(),
				isStopping:           ws.IsStopping(),
				isStoppingOrStopped:  ws.IsStoppingOrStopped(),
			}
			if got != expected {
				t.Errorf("got %+v, want %+v", got, expected)
			}
		})
	}
}
