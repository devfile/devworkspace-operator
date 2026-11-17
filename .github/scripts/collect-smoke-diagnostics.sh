#!/bin/bash
#
# Copyright (c) 2019-2026 Red Hat, Inc.
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.
#

# Dump the objects that explain a failed minikube verification. Invoked with
# `if: failure()`, so a missing cluster must not fail the step.
set +e

namespace="${DWO_NAMESPACE:-devworkspace-controller}"

# Bound every call so one hanging API request cannot block the later probes.
k() {
  timeout 60s kubectl --request-timeout=30s "$@"
}

echo "===== pods ====="
k get pods -A -o wide

echo "===== operator deployments ====="
# Both containers should show the image under test with the pull policy
# passed to make install (IfNotPresent).
k get deployments -n "${namespace}" \
  -o custom-columns='NAME:.metadata.name,IMAGE:.spec.template.spec.containers[*].image,PULL_POLICY:.spec.template.spec.containers[*].imagePullPolicy,READY:.status.readyReplicas'

echo "===== controller logs ====="
k logs -n "${namespace}" -l app.kubernetes.io/name=devworkspace-controller --tail=200

echo "===== webhook logs ====="
k logs -n "${namespace}" -l app.kubernetes.io/name=devworkspace-webhook-server --tail=200

echo "===== devworkspaces ====="
k get devworkspaces -A -o yaml

echo "===== devworkspaceoperatorconfigs ====="
k get devworkspaceoperatorconfigs -A -o yaml

echo "===== backup jobs ====="
k get jobs -A -l controller.devfile.io/backup-job=true -o yaml

echo "===== warning events ====="
k get events -A --field-selector type=Warning

exit 0
