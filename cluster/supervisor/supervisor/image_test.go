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
	"path"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCheckPathWithin(t *testing.T) {

	const baseDir = "/octelium/build"

	t.Run("paths inside the build dir are resolved", func(t *testing.T) {
		for _, tc := range []struct {
			arg      string
			expected string
		}{
			{".", baseDir},
			{"", baseDir},
			{"Dockerfile", "/octelium/build/Dockerfile"},
			{".devcontainer", "/octelium/build/.devcontainer"},
			{"src/../Dockerfile", "/octelium/build/Dockerfile"},
			{"/octelium/build/.devcontainer/Dockerfile", "/octelium/build/.devcontainer/Dockerfile"},
			{baseDir, baseDir},
		} {
			ret, err := checkPathWithin(baseDir, tc.arg)
			assert.Nil(t, err, "path should be accepted: %q", tc.arg)
			assert.Equal(t, tc.expected, ret)
		}
	})

	t.Run("paths escaping the build dir are rejected", func(t *testing.T) {
		for _, arg := range []string{
			"..",
			"../../octelium",
			"../build-other",
			"a/../../../etc/passwd",
			"/octelium",
			"/etc/passwd",
			"/octelium/buildx",
		} {
			_, err := checkPathWithin(baseDir, arg)
			assert.NotNil(t, err, "path should be rejected: %q", arg)
		}
	})
}

func TestResolveBuildPaths(t *testing.T) {

	const rootDir = "/octelium/workspace/repo"
	const devcontainerDir = "/octelium/workspace/repo/.devcontainer"

	for _, tc := range []struct {
		name       string
		workdir    string
		dockerfile string
		context    string

		expected *buildPaths
	}{
		{
			name:       "the default context",
			workdir:    devcontainerDir,
			dockerfile: "Dockerfile",
			context:    ".",
			expected: &buildPaths{
				workdir:    devcontainerDir,
				dockerfile: "/octelium/workspace/repo/.devcontainer/Dockerfile",
				context:    devcontainerDir,
			},
		},
		{
			name:       "a parent context",
			workdir:    devcontainerDir,
			dockerfile: path.Join(devcontainerDir, "Dockerfile"),
			context:    path.Join(devcontainerDir, ".."),
			expected: &buildPaths{
				workdir:    devcontainerDir,
				dockerfile: "/octelium/workspace/repo/.devcontainer/Dockerfile",
				context:    rootDir,
			},
		},
		{
			name:       "a parent Dockerfile",
			workdir:    devcontainerDir,
			dockerfile: "../Dockerfile",
			context:    "..",
			expected: &buildPaths{
				workdir:    devcontainerDir,
				dockerfile: "/octelium/workspace/repo/Dockerfile",
				context:    rootDir,
			},
		},
		{
			name:    "no Dockerfile",
			workdir: ".",
			context: "src",
			expected: &buildPaths{
				workdir: rootDir,
				context: "/octelium/workspace/repo/src",
			},
		},
		{
			name:       "a workdir outside the repository",
			workdir:    "/octelium/workspace",
			dockerfile: "Dockerfile",
			context:    ".",
		},
		{
			name:       "a Dockerfile outside the repository",
			workdir:    devcontainerDir,
			dockerfile: "../../Dockerfile",
			context:    ".",
		},
		{
			name:       "a context outside the repository",
			workdir:    devcontainerDir,
			dockerfile: "Dockerfile",
			context:    "../..",
		},
		{
			name:       "an absolute context outside the repository",
			workdir:    devcontainerDir,
			dockerfile: "Dockerfile",
			context:    "/etc",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ret, err := resolveBuildPaths(rootDir, tc.workdir, tc.dockerfile, tc.context)
			if tc.expected == nil {
				assert.NotNil(t, err)
				return
			}
			assert.Nil(t, err, "%+v", err)
			assert.Equal(t, tc.expected, ret)
		})
	}
}

func TestComposeBuildPaths(t *testing.T) {
	rootDir := t.TempDir()
	devcontainerDir := path.Join(rootDir, ".devcontainer")
	err := os.MkdirAll(devcontainerDir, 0755)
	assert.Nil(t, err)

	err = os.WriteFile(path.Join(devcontainerDir, "docker-compose.yml"), []byte(`
services:
  local:
    build:
      context: .
  parent:
    build:
      context: ..
      dockerfile: .devcontainer/Dockerfile
  sub:
    build:
      context: app
      dockerfile: Dockerfile.dev
`), 0644)
	assert.Nil(t, err)

	prj, err := loadComposeFile(context.Background(), path.Join(devcontainerDir, "docker-compose.yml"))
	assert.Nil(t, err, "%+v", err)

	for _, tc := range []struct {
		service    string
		dockerfile string
		context    string
	}{
		{"local", path.Join(devcontainerDir, "Dockerfile"), devcontainerDir},
		{"parent", path.Join(devcontainerDir, "Dockerfile"), rootDir},
		{"sub", path.Join(devcontainerDir, "app/Dockerfile.dev"), path.Join(devcontainerDir, "app")},
	} {
		build := prj.Services[tc.service].Build
		ret, err := resolveBuildPaths(rootDir, devcontainerDir, getComposeDockerfilePath(build), build.Context)
		assert.Nil(t, err, "%+v", err)
		assert.Equal(t, tc.dockerfile, ret.dockerfile, tc.service)
		assert.Equal(t, tc.context, ret.context, tc.service)
	}
}

func TestGetDownloadContainerfileArgs(t *testing.T) {
	for _, arg := range []string{
		"https://example.com/Dockerfile",
		" https://example.com/a/Dockerfile?token=abc ",
	} {
		ret, err := getDownloadContainerfileArgs(arg, "/octelium/build/Dockerfile")
		assert.Nil(t, err, "%+v", err)
		assert.Equal(t, []string{"--output", "/octelium/build/Dockerfile", "--", strings.TrimSpace(arg)}, ret[len(ret)-4:])
	}

	for _, arg := range []string{
		"",
		"http://example.com/Dockerfile",
		"file:///etc/passwd",
		"/etc/passwd",
		"example.com/Dockerfile",
		"https://",
		"--config=/etc/passwd",
	} {
		_, err := getDownloadContainerfileArgs(arg, "/octelium/build/Dockerfile")
		assert.NotNil(t, err, arg)
	}
}
