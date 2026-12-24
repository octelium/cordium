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
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMkdirAllAsUser(t *testing.T) {
	srv := &Server{
		userInfo: &userInfo{
			uid: os.Getuid(),
			gid: os.Getgid(),
		},
	}

	dir := path.Join(t.TempDir(), "additional-repos", "repo")

	for range 2 {
		err := srv.mkdirAllAsUser(dir, 0700)
		assert.Nil(t, err, "%+v", err)

		info, err := os.Stat(dir)
		assert.Nil(t, err, "%+v", err)
		assert.True(t, info.IsDir())
		assert.Equal(t, os.FileMode(0700), info.Mode().Perm())
	}
}
