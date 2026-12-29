# User permissions

The DevWorkspace Operator ships user-facing ClusterRoles. On a cluster they are installed with the `devworkspace-controller-` prefix.

| ClusterRole | Who it is for | Aggregated into `view` / `edit` / `admin` |
| --- | --- | --- |
| `devworkspace-controller-view-workspaces` | Anyone who should see workspaces, templates, routings, and operator config | Yes. `view` and `edit`, which also flow into `admin` |
| `devworkspace-controller-edit-workspaces` | Users who start and delete workspaces and templates | Yes. `edit`, which also flows into `admin` |
| `devworkspace-controller-edit-devworkspace-operator-config` | Administrators of workspace runtime settings | No |
| `devworkspace-controller-edit-devworkspace-routing` | Administrators who create DevWorkspaceRouting objects directly | No |

`devworkspace-controller-metrics-reader` allows `get` on `/metrics`. It is for the controller metrics endpoint and is not aggregated.

## Start workspaces

A subject who holds `edit` or `admin` in a namespace can create, update, and delete `DevWorkspace` and `DevWorkspaceTemplate` objects. No extra binding is required.

A subject who holds `view`, `edit`, or `admin` can read DevWorkspaces, DevWorkspaceTemplates, DevWorkspaceRoutings, and DevWorkspaceOperatorConfigs.

## Configure the workspace runtime

`DevWorkspaceOperatorConfig` is read by the operator and applied to workspace pods. A writer can set:

- pod and container security context, including privileged mode and capabilities
- the workspace service account, including disabling service-account creation
- runtime class and scheduler
- pod annotations, including `openshift.io/required-scc`
- the default workspace template

Namespace `edit` does not include this write. Bind `devworkspace-controller-edit-devworkspace-operator-config` only to administrators who should change `DevWorkspaceOperatorConfig` objects in that namespace. The binding limits which objects the subject can write. It does not limit which workspaces those objects apply to. A workspace in any namespace can name one of those objects.

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: devworkspace-operator-config
  namespace: user-namespace
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: devworkspace-controller-edit-devworkspace-operator-config
subjects:
  - kind: User
    apiGroup: rbac.authorization.k8s.io
    name: namespace-admin
```

Use a `RoleBinding` so the permission stays in one namespace. A `ClusterRoleBinding` lets the subject change operator config in every namespace.

The operator's installation namespace holds the cluster-wide config, `devworkspace-operator-config`. Binding this role there changes the default for every workspace that does not set `controller.devfile.io/devworkspace-config`. A workspace uses another config only when that attribute names it with `name` and `namespace`. That namespace can differ from the workspace namespace.

## Create routings directly

The controller creates a `DevWorkspaceRouting` for each workspace. Users do not need to create that object to start a workspace.

A direct write makes the operator create Services, Routes, and Ingresses from the routing spec. Bind `devworkspace-controller-edit-devworkspace-routing` only when a subject must create or edit those objects. Leave it unbound for normal workspace users.

## Upgrade

This operator's aggregated `edit` role no longer includes create, update, or delete on `DevWorkspaceOperatorConfig` or `DevWorkspaceRouting`. Creating and editing DevWorkspaces and DevWorkspaceTemplates still works for namespace `edit` and `admin`, including after OLMv0 role aggregation is disabled, because `devworkspace-controller-edit-workspaces` keeps its own `aggregate-to-edit` label. Reading all four resources still works for `view`, `edit`, and `admin`.

On an OLM Classic install, that is only half of the grant. The bundle lists `DevWorkspaceOperatorConfig` and `DevWorkspaceRouting` under `customresourcedefinitions.owned`. While OLMv0 role aggregation is enabled, OLM creates its own ClusterRoles for those custom resources and labels them so Kubernetes folds the writes into the built-in `edit` and `admin` roles. An upgraded cluster keeps role aggregation enabled until an administrator turns it off. A platform upgrade alone leaves the OLM grants in place. OLM removes them when it reconciles the operator after aggregation is disabled. OLMv1 does not create these roles. A manifest install of `combined.yaml` does not go through OLM, so it does not show this grant.

Before upgrading this operator through OLM Classic, disable role aggregation. Leave `DevWorkspaceOperatorConfig` and `DevWorkspaceRouting` out of `enableAPIs`. Listing either kind there puts the write back onto `edit` and `admin`.

```yaml
apiVersion: operators.coreos.com/v1
kind: OLMConfig
metadata:
  name: cluster
spec:
  features:
    roleAggregation:
      disable: true
```

See [RHSB-2026-022](https://access.redhat.com/security/vulnerabilities/RHSB-2026-022#cluster-guidance).

After the bundle upgrade and the following OLM reconciliation, check a subject who holds only namespace `edit`:

```bash
oc auth can-i create devworkspaceoperatorconfigs.controller.devfile.io --as=system:serviceaccount:<namespace>:<editor> -n <namespace>
oc auth can-i update devworkspaceroutings.controller.devfile.io --as=system:serviceaccount:<namespace>:<editor> -n <namespace>
```

Both commands must print `no`. Reading `devworkspace-controller-edit-workspaces` can succeed while OLM's generated roles still add the writes.

Before the upgrade, add a RoleBinding for any subject who must keep editing operator config or routings. The controller service account still creates routings and updates workspace status.
