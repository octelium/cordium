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
	"os"
	"path"

	workspacecommon "github.com/octelium/cordium/cluster/common"
	"go.uber.org/zap"
)

var setupStatePath = path.Join("/run/octelium", workspacecommon.SetupStateFilename)

func (s *Server) setSetupDone() {
	select {
	case <-s.repoDoneCh:
		s.doSetSetupDone()
	default:
		go func() {
			<-s.repoDoneCh
			s.doSetSetupDone()
		}()
	}
}

func (s *Server) doSetSetupDone() {
	if err := os.WriteFile(setupStatePath, nil, 0600); err != nil {
		zap.L().Warn("Could not set the setup as done", zap.Error(err))
		return
	}

	zap.L().Debug("The setup of the Workspace is now done")
}
