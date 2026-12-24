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

package dcfeatures

import (
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/octelium/octelium/apis/main/cordiumv1"
)

var (
	rgxOptionChars  = regexp.MustCompile(`[^A-Za-z0-9_]`)
	rgxOptionPrefix = regexp.MustCompile(`^[0-9_]+`)
)

func getWorkspaceFeatures(ws *cordiumv1.Workspace) []*cordiumv1.Workspace_Spec_Runtime_Devcontainers_Feature {
	return ws.GetSpec().GetRuntime().GetDevcontainers().GetFeatures()
}

func getWorkspaceFeatureOptions(ftr *cordiumv1.Workspace_Spec_Runtime_Devcontainers_Feature) map[string]any {
	ret := make(map[string]any)
	for _, opt := range ftr.Options {
		if opt.Key != "" && opt.Value != "" {
			ret[opt.Key] = opt.Value
		}
	}

	return ret
}

func getFeaturesMap(featuresMap map[string]any, ws *cordiumv1.Workspace) map[string]any {
	ret := make(map[string]any)
	maps.Copy(ret, featuresMap)

	for _, ftr := range getWorkspaceFeatures(ws) {
		ret[ftr.Reference] = getWorkspaceFeatureOptions(ftr)
	}

	return ret
}

func getFeatureOptionsMap(featuresMap map[string]any, ws *cordiumv1.Workspace) map[string]map[string]any {
	ret := make(map[string]map[string]any)

	doSet := func(featureURL string, val any) {
		ref, err := name.ParseReference(strings.TrimSpace(featureURL))
		if err != nil {
			return
		}

		ret[filepath.Join(ref.Context().RegistryStr(), ref.Context().RepositoryStr())] = getFeatureOptions(val)
	}

	for _, featureURL := range slices.Sorted(maps.Keys(featuresMap)) {
		doSet(featureURL, featuresMap[featureURL])
	}

	for _, ftr := range getWorkspaceFeatures(ws) {
		doSet(ftr.Reference, getWorkspaceFeatureOptions(ftr))
	}

	return ret
}

func getFeatureOptions(val any) map[string]any {
	switch val := val.(type) {
	case map[string]any:
		return val
	case string:
		return map[string]any{
			"version": val,
		}
	default:
		return nil
	}
}

func getFeatureEnvVars(spec *Spec, options map[string]any) map[string]string {
	ret := make(map[string]string)

	doSet := func(key string, val any) {
		if key == "" {
			return
		}

		if val, ok := getOptionValue(val); ok {
			ret[getOptionEnvVar(key)] = val
		}
	}

	for k, v := range spec.Options {
		if opt, ok := v.(map[string]any); ok {
			v = opt["default"]
		}
		doSet(k, v)
	}

	for k, v := range options {
		doSet(k, v)
	}

	return ret
}

func getOptionEnvVar(arg string) string {
	ret := rgxOptionChars.ReplaceAllString(arg, "_")
	ret = rgxOptionPrefix.ReplaceAllString(ret, "_")
	return strings.ToUpper(ret)
}

func getOptionValue(arg any) (string, bool) {
	switch arg := arg.(type) {
	case string:
		return arg, true
	case bool:
		return strconv.FormatBool(arg), true
	case float64:
		return strconv.FormatFloat(arg, 'f', -1, 64), true
	default:
		return "", false
	}
}
