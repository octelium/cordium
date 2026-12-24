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
	"os"
	"path"
	"testing"

	"github.com/octelium/octelium/apis/cluster/ccordiumv1"
	"github.com/stretchr/testify/assert"
)

func TestGetPersistentStateSource(t *testing.T) {
	oldSetupStatePath := setupStatePath
	t.Cleanup(func() { setupStatePath = oldSetupStatePath })
	setupStatePath = path.Join(t.TempDir(), "setup-done")

	sources := []ccordiumv1.PersistentStateSource{
		ccordiumv1.PersistentStateSource_PERSISTENT_STATE_SOURCE_UNSET,
		ccordiumv1.PersistentStateSource_PERSISTENT_STATE_SOURCE_EMPTY,
		ccordiumv1.PersistentStateSource_PERSISTENT_STATE_SOURCE_EXISTING,
		ccordiumv1.PersistentStateSource_PERSISTENT_STATE_SOURCE_TEMPLATE_SNAPSHOT,
		ccordiumv1.PersistentStateSource_PERSISTENT_STATE_SOURCE_WORKSPACE_SNAPSHOT,
	}

	for _, src := range sources {
		assert.Equal(t, src, getPersistentStateSource(src))
	}

	err := os.WriteFile(setupStatePath, nil, 0600)
	assert.Nil(t, err)

	for _, src := range sources {
		expected := src
		if src == ccordiumv1.PersistentStateSource_PERSISTENT_STATE_SOURCE_EMPTY {
			expected = ccordiumv1.PersistentStateSource_PERSISTENT_STATE_SOURCE_EXISTING
		}
		assert.Equal(t, expected, getPersistentStateSource(src))
	}
}

func TestRemoveDirEntries(t *testing.T) {
	dir := path.Join(t.TempDir(), "repo")

	err := removeDirEntries(dir)
	assert.Nil(t, err)

	err = os.MkdirAll(path.Join(dir, ".git", "objects"), 0755)
	assert.Nil(t, err)
	err = os.WriteFile(path.Join(dir, "README.md"), []byte("abc"), 0644)
	assert.Nil(t, err)

	err = removeDirEntries(dir)
	assert.Nil(t, err)

	entries, err := os.ReadDir(dir)
	assert.Nil(t, err)
	assert.Equal(t, 0, len(entries))
}
