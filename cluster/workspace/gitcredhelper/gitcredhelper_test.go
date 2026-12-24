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

package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseAttributes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		in       string
		expected map[string]string
	}{
		{
			name:     "empty",
			expected: map[string]string{},
		},
		{
			name: "a get request",
			in:   "protocol=https\nhost=example.com\n\n",
			expected: map[string]string{
				"protocol": "https",
				"host":     "example.com",
			},
		},
		{
			name: "a password with equals signs",
			in:   "protocol=https\nhost=example.com\nusername=linus\npassword=a=bc==\n",
			expected: map[string]string{
				"protocol": "https",
				"host":     "example.com",
				"username": "linus",
				"password": "a=bc==",
			},
		},
		{
			name: "array attributes and invalid lines",
			in:   "capability[]=authtype\nwwwauth[]=Basic realm=\"example\"\ninvalid\nhost=example.com\nusername=\n",
			expected: map[string]string{
				"host":     "example.com",
				"username": "",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ret, err := parseAttributes(strings.NewReader(tc.in))
			assert.Nil(t, err, "%+v", err)
			assert.Equal(t, tc.expected, ret)
		})
	}
}
