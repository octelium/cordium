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
	"os"
	"os/exec"
	"path"

	workspacecommon "github.com/octelium/cordium/cluster/common"
	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/octelium/octelium/cluster/common/vutils"
	"github.com/octelium/octelium/pkg/utils/ldflags"
	"github.com/pkg/errors"
	"go.uber.org/zap"
)

var setupStatePath = path.Join("/octelium/sockets", workspacecommon.SetupStateFilename)

func (s *Server) hasWorkspaceContainer(ctx context.Context) (bool, error) {
	err := s.getCommandAsOctelium(ctx, "podman", "container", "exists", "workspace").Run()
	if err == nil {
		return true, nil
	}

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}

	return false, err
}

func getPersistentStateSource(src ccordiumv1.PersistentStateSource) ccordiumv1.PersistentStateSource {
	if src != ccordiumv1.PersistentStateSource_PERSISTENT_STATE_SOURCE_EMPTY ||
		!vutils.FSPathExists(setupStatePath) {
		return src
	}

	zap.L().Debug("The storage was already set up by a previous run. Using it")

	return ccordiumv1.PersistentStateSource_PERSISTENT_STATE_SOURCE_EXISTING
}

func (s *Server) cleanupIncompleteSetup(ctx context.Context) error {
	if ldflags.IsTest() {
		return nil
	}

	if err := os.RemoveAll(setupStatePath); err != nil {
		return err
	}

	for _, dir := range []string{"/octelium/workspace/repo", defaultBuildDir} {
		if err := removeDirEntries(dir); err != nil {
			return errors.Errorf("Could not clean up the dir: %s: %+v", dir, err)
		}
	}

	hasContainer, err := s.hasWorkspaceContainer(ctx)
	if err != nil {
		return errors.Errorf("Could not check whether the Workspace container exists: %+v", err)
	}

	if !hasContainer {
		return nil
	}

	zap.L().Info("Removing the Workspace container of an incomplete setup")

	return s.getCommandAsOctelium(ctx, "podman", "container", "rm", "-f", "workspace").Run()
}

func removeDirEntries(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	for _, entry := range entries {
		if err := os.RemoveAll(path.Join(dir, entry.Name())); err != nil {
			return err
		}
	}

	return nil
}
