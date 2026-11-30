//
// Copyright (c) 2019-2026 Red Hat, Inc.
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//

package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
)

func TestGetWebhooksServerImagePullPolicy(t *testing.T) {
	tests := []struct {
		name     string
		value    string
		expected corev1.PullPolicy
		wantErr  bool
	}{
		{name: "defaults to Always when unset", value: "", expected: corev1.PullAlways},
		{name: "accepts Always", value: "Always", expected: corev1.PullAlways},
		{name: "accepts IfNotPresent", value: "IfNotPresent", expected: corev1.PullIfNotPresent},
		{name: "accepts Never", value: "Never", expected: corev1.PullNever},
		{name: "rejects unknown value", value: "Sometimes", wantErr: true},
		{name: "rejects wrong case", value: "never", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(WebhooksImagePullPolicyEnvVar, tt.value)

			actual, err := GetWebhooksServerImagePullPolicy()

			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), WebhooksImagePullPolicyEnvVar)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.expected, actual)
		})
	}
}
