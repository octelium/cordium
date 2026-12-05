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

package components

import (
	"testing"

	"github.com/octelium/octelium/apis/main/corev1"
	"github.com/octelium/octelium/apis/main/metav1"
	gc "github.com/octelium/octelium/cluster/genesis/genesis/components"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	k8smetav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes/fake"
)

func TestComponentPodLabels(t *testing.T) {
	opts := &CommonOpts{
		CommonOpts: gc.CommonOpts{
			K8sC:          fake.NewClientset(),
			ClusterConfig: &corev1.ClusterConfig{Metadata: &metav1.Metadata{Name: "default"}, Spec: &corev1.ClusterConfig_Spec{}, Status: &corev1.ClusterConfig_Status{Domain: "example.com"}},
			Region:        &corev1.Region{Metadata: &metav1.Metadata{Name: "default", Uid: "region-uid"}, Spec: &corev1.Region_Spec{}, Status: &corev1.Region_Status{}},
		},
	}

	for _, tc := range []struct {
		component  string
		deployment *appsv1.Deployment
	}{
		{component: componentNocturne, deployment: getNocturneDeployment(opts)},
		{component: componentRscServer, deployment: getRscServerDeployment(opts)},
	} {
		t.Run(tc.component, func(t *testing.T) {
			assert.Equal(t, map[string]string{
				"app":                         "octelium",
				"octelium.com/app":            "cordium",
				"octelium.com/component":      tc.component,
				"octelium.com/component-type": "cluster",
			}, tc.deployment.Spec.Selector.MatchLabels)
			assert.Empty(t, tc.deployment.Spec.Selector.MatchExpressions)

			assert.Equal(t, map[string]string{
				"app":                              "octelium",
				"octelium.com/app":                 "cordium",
				"octelium.com/component":           tc.component,
				"octelium.com/component-type":      "cluster",
				"octelium.com/component-namespace": "cordium",
			}, tc.deployment.Spec.Template.Labels)

			selector, err := k8smetav1.LabelSelectorAsSelector(tc.deployment.Spec.Selector)
			require.NoError(t, err)
			assert.True(t, selector.Matches(labels.Set(tc.deployment.Spec.Template.Labels)))
		})
	}
}
