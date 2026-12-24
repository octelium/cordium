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
	"time"

	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/pkg/utils/ldflags"
	"go.uber.org/zap"
)

const (
	agentShutdownTimeout     = 11 * time.Minute
	agentShutdownTermTimeout = 40 * time.Second
)

func (s *Server) doShutdown() error {
	s.shutdownOnce.Do(func() {
		s.mu.Lock()
		s.isShuttingDown = true
		s.mu.Unlock()

		s.sealFailure()
		s.ctxMainCancel()

		if s.isInner || ldflags.IsTest() {
			s.shutdownErr = s.doShutdownInner()
			return
		}
		s.shutdownErr = s.doShutdownOuter()
	})

	return s.shutdownErr
}

func (s *Server) doShutdownOuter() error {
	if ldflags.IsTest() {
		return nil
	}
	zap.L().Debug("Starting outer shutdown")

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()

	if err := s.podmanStopOuter(ctx); err != nil {
		zap.L().Warn("Outer podman exited with an error", zap.Error(err))
	}

	if err := s.teardownNetworkPolicy(ctx); err != nil {
		zap.L().Error("Could not tear down the network policy", zap.Error(err))
	}

	s.closeNetworkPolicyServer()

	/*

		if err := s.unsetIPTablesRules(ctx); err != nil {
			zap.L().Error("Could not unset iptables rules", zap.Error(err))
		}
	*/

	if err := s.removeCgroupOuter(); err != nil {
		zap.L().Error("Could not remove outer cgroup", zap.Error(err))
	} else {
		zap.L().Debug("Successfully removed outer cgroup")
	}

	zap.L().Debug("Outer shutdown completed")

	return nil
}

func (s *Server) waitUntilInitializeDone() {
	s.mu.Lock()
	isInitializeRequested := s.isInitializeRequested
	s.mu.Unlock()
	if !isInitializeRequested {
		return
	}

	zap.L().Debug("Waiting for the initialization to end before the shutdown")

	select {
	case <-s.initializeDoneCh:
	case <-time.After(20 * time.Second):
		zap.L().Warn("Timeout exceeded waiting for the initialization to end. Proceeding...")
	}
}

func (s *Server) shutdownAgent(ctx context.Context) {
	select {
	case <-s.initializeDoneCh:
	default:
		return
	}

	if s.wsC == nil {
		return
	}

	if err := s.doHealthCheck(); err != nil {
		zap.L().Warn("The Workspace agent is not serving. No need to shut it down", zap.Error(err))
		return
	}

	ctx, cancel := context.WithTimeout(ctx, agentShutdownTimeout)
	defer cancel()

	stopFn := context.AfterFunc(s.ctxTerm, func() {
		time.AfterFunc(s.agentShutdownTermTimeout, cancel)
	})
	defer stopFn()

	zap.L().Debug("Shutting down the Workspace agent")

	if _, err := s.wsC.Shutdown(ctx, &ccordiumv1.ShutdownRequest{}); err != nil {
		zap.L().Warn("Could not shut down the Workspace agent", zap.Error(err))
		return
	}

	zap.L().Debug("The Workspace agent is now shut down")
}

func (s *Server) doShutdownInner() error {

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()

	lastStatus := s.getStatus()
	zap.L().Debug("Starting inner shutdown", zap.String("lastStatus", lastStatus.String()))
	s.setStatus(cordiumv1.Workspace_Status_STOPPING)
	s.waitUntilInitializeDone()
	s.shutdownAgent(ctx)

	cmds := [][]string{
		{"podman", "stop", "workspace", "-t", "60"},
	}

	for _, cmdArgs := range cmds {
		zap.L().Debug("running inner shutdown cmd", zap.Strings("cmd", cmdArgs))
		cmd := s.getCommandAsOctelium(ctx, cmdArgs[0], cmdArgs[1:]...)

		if err := cmd.Run(); err != nil {
			zap.L().Error("Could not run shutdown cmd",
				zap.Strings("cmd", cmdArgs), zap.Error(err))
		}
	}

	if s.octeliumProxy != nil {
		s.octeliumProxy.Close()
	}

	switch lastStatus {
	case cordiumv1.Workspace_Status_RUNNING,
		cordiumv1.Workspace_Status_STARTING_RUNTIME,
		cordiumv1.Workspace_Status_STOPPING_REQUEST,
		cordiumv1.Workspace_Status_STOPPING:
	default:
		zap.L().Debug("Last status is not RUNNING or Stopping. No need to save Workspace storage...",
			zap.String("lastStatus", lastStatus.String()))

		s.setStatus(cordiumv1.Workspace_Status_STOPPED)
		return nil
	}

	{
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cmd := s.getCommandAsOctelium(ctx, "podman", "inspect", "--type", "container", "workspace")
		err := cmd.Run()
		if err != nil {
			zap.L().Warn("Could not inspect at shutdown", zap.Error(err))
		}
	}

	{
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cmd := s.getCommandAsOctelium(ctx, "podman", "container", "cleanup", "workspace")
		err := cmd.Run()
		if err != nil {
			zap.L().Warn("Could not cleanup Workspace", zap.Error(err))
		}
	}

	{
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cmd := s.getCommandAsOctelium(ctx, "podman", "inspect", "--type", "container", "workspace")
		err := cmd.Run()
		if err != nil {
			zap.L().Warn("Could not inspect at shutdown", zap.Error(err))
		}
	}

	s.setStatus(cordiumv1.Workspace_Status_STOPPED)

	zap.L().Debug("Inner shutdown completed")

	return nil
}
