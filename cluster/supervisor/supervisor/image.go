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
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/octelium/cordium/cluster/common/devcontainers"
	"github.com/octelium/cordium/cluster/common/gitutils"
	"github.com/octelium/cordium/cluster/common/wsutils"
	"github.com/octelium/octelium/apis/main/cordiumv1"
	"github.com/octelium/octelium/cluster/common/vutils"
	"github.com/pkg/errors"
	"go.uber.org/zap"
)

func (s *Server) prepareAndBuildImage(ctx context.Context) error {

	doFn := func() error {
		imageSpec := s.spec.Image
		if imageSpec == nil {
			if s.spec.Repository != nil {
				return s.prepareImageFromRepository(ctx)
			}
			return s.pullImageFromExternal(ctx, "", nil)
		}

		switch imageSpec.Type.(type) {
		case *cordiumv1.Workspace_Spec_Image_Dockerfile_:
			return s.prepareImageContainerfile(ctx)
		case *cordiumv1.Workspace_Spec_Image_Registry_:
			if imageSpec.GetRegistry().Url != "" {
				return s.pullImageFromExternal(ctx, imageSpec.GetRegistry().Url, imageSpec.GetRegistry().Authentication)
			}
		case *cordiumv1.Workspace_Spec_Image_Git_:
			return s.prepareImageFromGit(ctx)
		case *cordiumv1.Workspace_Spec_Image_Repository_:
			if s.spec.Repository != nil {
				return s.prepareImageFromRepository(ctx)
			}
		default:
			if s.spec.Repository != nil {
				return s.prepareImageFromRepository(ctx)
			}
		}

		// pull base image
		return s.pullImageFromExternal(ctx, "", nil)
	}

	if s.initReq.Workspace.Status.IsBuild {
		zap.L().Debug("This is a Build. Getting image from scratch...")
		return doFn()
	}

	if !s.isFreshRun {
		zap.L().Debug("Not a fresh run. No need to pull or build image.")
		return nil
	}
	// first run

	zap.L().Debug("First run. Getting image from scratch...")
	return doFn()
}

const (
	defaultBuildDir      = "/octelium/build"
	maxContainerfileSize = 1024 * 1024
	imageBuildTimeout    = 60 * time.Minute
)

func (s *Server) prepareImageContainerfile(ctx context.Context) error {

	zap.L().Debug("Preparing image from Containerfile")
	var fPath string

	spec := s.spec.GetImage().GetDockerfile()

	switch spec.Type.(type) {
	case *cordiumv1.Workspace_Spec_Image_Dockerfile_Inline:
		fPath = path.Join(s.buildDir, "Dockerfile")
		if err := os.WriteFile(fPath,
			[]byte(spec.GetInline()), 0644); err != nil {
			return err
		}

		if err := s.chownFileOctelium(ctx, fPath); err != nil {
			return err
		}

	case *cordiumv1.Workspace_Spec_Image_Dockerfile_Url:
		fPath = path.Join(s.buildDir, ".cordium.Dockerfile")
		defer os.Remove(fPath)

		if err := s.downloadContainerfile(ctx, spec.GetUrl(), fPath); err != nil {
			s.setFailure(&cordiumv1.Workspace_Status_Failure{
				Message: "Could not download the Dockerfile",
				Type: &cordiumv1.Workspace_Status_Failure_ImageBuild_{
					ImageBuild: &cordiumv1.Workspace_Status_Failure_ImageBuild{},
				},
			})
			return err
		}
	}

	if err := s.buildImage(ctx, s.buildDir, fPath, ".", nil); err != nil {
		return err
	}

	return nil
}

func (s *Server) downloadContainerfile(ctx context.Context, arg, dstPath string) error {
	args, err := getDownloadContainerfileArgs(arg, dstPath)
	if err != nil {
		return err
	}

	zap.L().Debug("Downloading Containerfile", zap.String("dst", dstPath))

	if out, err := s.getCommandAsOcteliumNOStdout(ctx, "curl", args...).CombinedOutput(); err != nil {
		return errors.Errorf("Could not download the Dockerfile: %+v: %s", err, string(out))
	}

	return nil
}

func getDownloadContainerfileArgs(arg, dstPath string) ([]string, error) {
	u, err := url.Parse(strings.TrimSpace(arg))
	if err != nil {
		return nil, errors.Errorf("Invalid Dockerfile URL")
	}
	if u.Scheme != "https" || u.Host == "" {
		return nil, errors.Errorf("The Dockerfile URL must be an https URL")
	}

	return []string{
		"--fail", "--silent", "--show-error", "--globoff",
		"--location", "--max-redirs", "5",
		"--proto", "=https", "--proto-redir", "=https",
		"--connect-timeout", "20",
		"--max-time", "60",
		"--retry", "3",
		"--max-filesize", fmt.Sprintf("%d", maxContainerfileSize),
		"--output", dstPath,
		"--", u.String(),
	}, nil
}

func (s *Server) prepareImageDockerCompose(ctx context.Context, devcontainerDir, filePath, serviceName string) error {
	zap.L().Debug("Building from docker-compose",
		zap.String("filePath", filePath), zap.String("service", serviceName))

	/*
		fileContent, err := os.ReadFile(path.Join(devcontainerDir, filePath))
		if err != nil {
			return err
		}
	*/
	// var dockerCompose DockerCompose
	prj, err := loadComposeFile(ctx, path.Join(devcontainerDir, filePath))
	if err != nil {
		return errors.Errorf("Could not load dockerCompose file: %+v", err)
	}

	/*
		if err := yaml.Unmarshal(fileContent, &dockerCompose); err != nil {
			return err
		}
	*/

	if len(prj.Services) == 0 {
		return errors.Errorf("No Services found in this dockerCompose file")
	}

	svc, ok := prj.Services[serviceName]
	if !ok {
		return errors.Errorf("Could not find dockerCompose service: %s", serviceName)
	}

	zap.L().Debug("Got docker-composer service", zap.Any("service", svc))

	if svc.Init != nil && *svc.Init {
		s.containerInitProcess = true
	}

	if svc.Image != "" {
		return s.pullImageFromExternal(ctx, svc.Image, nil)
	}

	if svc.Build == nil {
		zap.L().Warn("Neither an image nor a build argument is provided in the dockerCompose file. Defaulting to base image")
		return s.pullImageFromExternal(ctx, "", nil)
	}

	dirPath := path.Dir(path.Join(devcontainerDir, filePath))

	args := make(map[string]string)

	if len(svc.Build.Args) > 0 {
		for k, v := range svc.Build.Args {
			if k != "" && v != nil && *v != "" {
				args[k] = *v
			}
		}
	}

	return s.buildImage(ctx, dirPath, getComposeDockerfilePath(svc.Build), svc.Build.Context, args)
}

func (s *Server) prepareImageFromRepository(ctx context.Context) error {

	if err := s.shallowCloneMainRepository(ctx); err != nil {
		return errors.Errorf("Could not shallow clone main repo: %+v", err)
	}

	s.buildDir = "/octelium/workspace/repo"

	return s.prepareImageFromClonedRepository(ctx)
}

func (s *Server) prepareImageFromRepositorySpec(ctx context.Context,
	spec *cordiumv1.Workspace_Spec_Image_Repository) (bool, error) {

	switch spec.GetType().(type) {
	case *cordiumv1.Workspace_Spec_Image_Repository_Devcontainer_:
		if spec.GetDevcontainer().DirPath != "" {
			var dirPath string
			var filePath string

			if spec.GetDevcontainer().DirPath == "." {
				dirPath = s.buildDir
				filePath = path.Join(dirPath, ".devcontainer.json")
			} else {
				dirPath = path.Join(s.buildDir, spec.GetDevcontainer().DirPath)
				filePath = path.Join(dirPath, "devcontainer.json")
			}

			zap.L().Debug("Building image from Template's devcontainer",
				zap.String("dir", dirPath), zap.String("devcontainer.json", filePath))

			return true, s.prepareImageFromDevcontainer(ctx, dirPath, filePath)
		}

	case *cordiumv1.Workspace_Spec_Image_Repository_Dockerfile_:
		contextPath := "."
		filePath := spec.GetDockerfile().Path
		if spec.GetDockerfile().Context != "" {
			contextPath = spec.GetDockerfile().Context
		}

		zap.L().Debug("Building image from Template's Dockerfile")

		return true, s.buildImage(ctx, s.buildDir, filePath, contextPath, nil)
	}

	return false, nil
}

func (s *Server) prepareImageFromClonedRepository(ctx context.Context) error {

	if isDone, err := s.prepareImageFromRepositorySpec(ctx, s.spec.GetImage().GetRepository()); isDone {
		return err
	}

	if ws, err := wsutils.LoadWorkspaceFile(ctx, &wsutils.LoadWorkspaceFileRequest{
		Parent:         s.initReq.Workspace,
		BaseDir:        s.buildDir,
		Space:          s.initReq.Space,
		SecretList:     s.initReq.SecretList,
		UserSecretList: s.initReq.UserSecretList,
	}); err == nil {
		zap.L().Debug("Found Workspace yaml file", zap.Any("ws", ws))
		s.spec, err = wsutils.MergeSpec(&wsutils.MergeSpecReq{
			Workspace:      s.initReq.Workspace,
			Template:       s.initReq.Template,
			ChildWorkspace: ws,
		})
		if err != nil {
			zap.L().Warn("Could not merge spec. Pulling base image", zap.Error(err))
			return s.pullImageFromExternal(ctx, "", nil)
		}

		zap.L().Debug("Spec has now been merged", zap.Any("spec", s.spec))

		if s.spec != nil && s.spec.Image != nil {

			switch s.spec.Image.Type.(type) {
			case *cordiumv1.Workspace_Spec_Image_Registry_:
				if s.spec.Image.GetRegistry().Url != "" {
					return s.pullImageFromExternal(ctx,
						s.spec.Image.GetRegistry().Url, s.spec.Image.GetRegistry().Authentication)
				}

			case *cordiumv1.Workspace_Spec_Image_Dockerfile_:
				return s.prepareImageContainerfile(ctx)
			case *cordiumv1.Workspace_Spec_Image_Git_:
				s.buildDir = defaultBuildDir
				return s.prepareImageFromGit(ctx)
			case *cordiumv1.Workspace_Spec_Image_Repository_:
				if isDone, err := s.prepareImageFromRepositorySpec(ctx, s.spec.Image.GetRepository()); isDone {
					return err
				}
			}
		}
	}

	zap.L().Debug("Checking Template's devcontainer")

	if vutils.FSPathExists(path.Join(s.buildDir, ".devcontainer/devcontainer.json")) {
		dirPath := path.Join(s.buildDir, ".devcontainer")
		filePath := path.Join(s.buildDir, ".devcontainer/devcontainer.json")
		return s.prepareImageFromDevcontainer(ctx, dirPath, filePath)
	} else if vutils.FSPathExists(path.Join(s.buildDir, ".devcontainer.json")) {
		dirPath := s.buildContextDir
		filePath := path.Join(s.buildDir, ".devcontainer.json")
		return s.prepareImageFromDevcontainer(ctx, dirPath, filePath)
	}

	return s.pullImageFromExternal(ctx, "", nil)
}

func checkPathWithin(baseDir, arg string) (string, error) {
	ret := arg
	if !filepath.IsAbs(ret) {
		ret = filepath.Join(baseDir, ret)
	}
	ret = filepath.Clean(ret)

	baseDir = filepath.Clean(baseDir)

	rel, err := filepath.Rel(baseDir, ret)
	if err != nil {
		return "", errors.Errorf("Could not resolve path %q against %q: %+v", arg, baseDir, err)
	}

	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.Errorf("Path %q escapes the build directory %q", arg, baseDir)
	}

	return ret, nil
}

type buildPaths struct {
	workdir    string
	dockerfile string
	context    string
}

func resolveBuildPaths(rootDir, workdir, dockerfilePath, contextDir string) (*buildPaths, error) {
	var err error
	ret := &buildPaths{}

	ret.workdir, err = checkPathWithin(rootDir, workdir)
	if err != nil {
		return nil, err
	}

	resolve := func(arg string) (string, error) {
		if !filepath.IsAbs(arg) {
			arg = filepath.Join(ret.workdir, arg)
		}
		return checkPathWithin(rootDir, arg)
	}

	if dockerfilePath != "" {
		ret.dockerfile, err = resolve(dockerfilePath)
		if err != nil {
			return nil, err
		}
	}

	ret.context, err = resolve(contextDir)
	if err != nil {
		return nil, err
	}

	return ret, nil
}

func loadComposeFile(ctx context.Context, filePath string) (*types.Project, error) {
	return loader.LoadWithContext(ctx, types.ConfigDetails{
		WorkingDir: path.Dir(filePath),
		ConfigFiles: []types.ConfigFile{
			{
				Filename: filePath,
			},
		},
	}, func(o *loader.Options) {
		o.SetProjectName("workspace", false)
	})
}

func getComposeDockerfilePath(build *types.BuildConfig) string {
	if build.Dockerfile == "" || filepath.IsAbs(build.Dockerfile) {
		return build.Dockerfile
	}

	return filepath.Join(build.Context, build.Dockerfile)
}

func (s *Server) prepareImageFromGit(ctx context.Context) error {
	spec := s.spec.GetImage().GetGit()

	if err := gitutils.Clone(ctx, &gitutils.CloneOpts{
		Dir: s.buildDir,
		Repo: &cordiumv1.Workspace_Spec_Repository{
			Url: spec.Url,
			CloneOptions: &cordiumv1.Workspace_Spec_Repository_CloneOptions{
				Checkout: spec.Checkout,
			},
		},
		UserUID: s.octeliumUID,
	}); err != nil {
		return err
	}

	if err := s.chownDirOctelium(ctx, s.buildDir); err != nil {
		return err
	}

	contextDir := "."

	if spec.Dockerfile != "" {
		fPath := path.Join(s.buildDir, spec.Dockerfile)
		if spec.Context != "" {
			contextDir = spec.Context
		}

		zap.L().Debug("Building image from Dockerfile in repo")

		return s.buildImage(ctx, s.buildDir, fPath, contextDir, nil)
	}

	var devcontainerDir string
	var devcontainerFilePath string

	zap.L().Debug("Checking for devcontainer.json")

	if vutils.FSPathExists(path.Join(s.buildDir, ".devcontainer/devcontainer.json")) {
		devcontainerDir = path.Join(s.buildDir, ".devcontainer")
		devcontainerFilePath = path.Join(s.buildDir, ".devcontainer/devcontainer.json")
	} else if vutils.FSPathExists(path.Join(s.buildDir, ".devcontainer.json")) {
		devcontainerDir = s.buildContextDir
		devcontainerFilePath = path.Join(s.buildDir, ".devcontainer.json")
	} else {
		zap.L().Warn("Could not find devcontainer.json. Defaulting to base image")
		return s.pullImageFromExternal(ctx, "", nil)
	}

	return s.prepareImageFromDevcontainer(ctx, devcontainerDir, devcontainerFilePath)
}

func (s *Server) prepareImageFromDevcontainer(ctx context.Context, devcontainerDir, devcontainerFilePath string) error {

	contextDir := "."

	zap.L().Debug("Found devcontainer file", zap.String("path", devcontainerFilePath))

	devcontainerBytes, err := os.ReadFile(devcontainerFilePath)
	if err != nil {
		return err
	}

	dc, err := devcontainers.LoadSpec(&devcontainers.LoadSpecOpts{
		Data:      devcontainerBytes,
		Workspace: s.initReq.Workspace,
	})
	if err != nil {
		return err
	}

	zap.L().Debug("Dev container content", zap.Any("devcontainer", dc))

	if dc.DockerComposeFile != "" && dc.Service != "" {
		return s.prepareImageDockerCompose(ctx, devcontainerDir, dc.DockerComposeFile, dc.Service)
	}

	if dc.Image != "" {
		zap.L().Debug("Found image in devcontainer.json. No need to build",
			zap.String("image", dc.Image))
		return s.pullImageFromExternal(ctx, dc.Image, nil)
	}

	var dockerfilePath string
	var args map[string]string
	if dc.Build == nil {
		if dc.Dockerfile == "" {
			zap.L().Warn("Either image or build must be set in devcontainer.json. Defaulting to base image")
			return s.pullImageFromExternal(ctx, "", nil)
		}
		dockerfilePath = path.Join(devcontainerDir, dc.Dockerfile)

	} else {
		if dc.Build.Dockerfile == "" {
			zap.L().Warn("Dockerfile path is not supplied. Defaulting to base image")
			return s.pullImageFromExternal(ctx, "", nil)
		}
		dockerfilePath = path.Join(devcontainerDir, dc.Build.Dockerfile)
		if dc.Build.Context != "" {
			contextDir = path.Join(devcontainerDir, dc.Build.Context)
		}

		args = dc.Build.Args
	}

	if dc.OverrideCommand != nil && !*dc.OverrideCommand {
		s.doNotOverrideCmd = true
	}

	s.containerInitProcess = dc.Init

	return s.buildImage(ctx, devcontainerDir, dockerfilePath, contextDir, args)
}
