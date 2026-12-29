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

Namespace `edit` does not include this write. Bind `devworkspace-controller-edit-devworkspace-operator-config` only to administrators who should control that behavior for a namespace.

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

The operator's installation namespace holds the cluster-wide config. Binding this role there changes the default for workspaces that do not have a nearer config.

## Create routings directly

The controller creates a `DevWorkspaceRouting` for each workspace. Users do not need to create that object to start a workspace.

A direct write makes the operator create Services, Routes, and Ingresses from the routing spec. Bind `devworkspace-controller-edit-devworkspace-routing` only when a subject must create or edit those objects. Leave it unbound for normal workspace users.

## Upgrade

Upgrading removes write permission on `DevWorkspaceOperatorConfig` and `DevWorkspaceRouting` from the built-in `edit` and `admin` roles. Creating and editing DevWorkspaces and DevWorkspaceTemplates still works for namespace `edit` and `admin`. Reading all four resources still works for `view`, `edit`, and `admin`.

Before the upgrade, add a RoleBinding for any subject who must keep editing operator config or routings. The controller service account still creates routings and updates workspace status.
