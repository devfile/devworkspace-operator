# Workspace Edit Stays Aggregated; Operator Config and Routing Writes Do Not

**Status**: Accepted
**Date**: 2026-12-29
**Deciders**: DevWorkspace Operator maintainers

## Context

OLMv0 aggregates a ClusterRole into the built-in `admin` and `edit` roles for every custom resource an operator lists under `customresourcedefinitions.owned`. A subject with namespace `edit` or `admin` then inherits write permission on those resources. Red Hat tracks that OLMv0 behavior as CVE-2026-133354 and is disabling the generated aggregation.

Operator authors replace it by shipping their own ClusterRoles in the bundle `manifests` directory. Roles that grant escalating permissions must not set `aggregate-to-admin`, `aggregate-to-edit`, or `aggregate-to-view`. Roles that do not escalate may set those labels. Rules must name every group, resource, and verb. Names must not match OLMv0's `<crdName>-<crdVersion>-<admin|edit|view>` pattern.

This operator shipped two aggregated user roles. `edit-workspaces` granted create, update, and delete on `DevWorkspace`, `DevWorkspaceTemplate`, `DevWorkspaceRouting`, and `DevWorkspaceOperatorConfig`. `view-workspaces` granted read on the same four resources.

`DevWorkspaceOperatorConfig` write is escalating. The controller merges that object into workspace pods, including the security context, service account, runtime class, scheduler, and pod annotations such as `openshift.io/required-scc`.

`DevWorkspaceRouting` write is escalating. The controller creates Services, Routes, and Ingresses from the routing spec. The controller itself creates the routing for each workspace; users do not need that write to start a workspace.

`DevWorkspace` and `DevWorkspaceTemplate` writes are the supported way for a namespace editor to start a workspace. Read of all four resources does not make the controller create objects.

The controller service account's ClusterRole is a separate object. Its kubebuilder markers use wildcards for the operator's own custom resources. Those rules are bound to the controller and are not aggregated onto users.

## Decision

Keep aggregation on the workspace user roles, and move the two escalating writes to dedicated roles with no aggregation labels.

1. `view-workspaces` keeps `aggregate-to-view` and `aggregate-to-edit`. It grants `get`, `list`, and `watch` on DevWorkspaces, DevWorkspaceTemplates, DevWorkspaceRoutings, and DevWorkspaceOperatorConfigs.
2. `edit-workspaces` keeps `aggregate-to-edit`. It grants create, delete, deletecollection, patch, and update on DevWorkspaces and DevWorkspaceTemplates only.
3. `edit-devworkspace-operator-config` has no aggregation labels. It grants read and write on DevWorkspaceOperatorConfigs.
4. `edit-devworkspace-routing` has no aggregation labels. It grants read and write on DevWorkspaceRoutings. It is not bound by default.

Installed names carry the `devworkspace-controller-` prefix. `docs/rbac.md` describes the bindings.

`metrics-reader` and the controller service account ClusterRole stay as they are.

## Considered Alternatives

### Alternative 1: Remove aggregation from `edit-workspaces` entirely

Stop aggregating DevWorkspace and DevWorkspaceTemplate writes, and require an explicit binding for every workspace user.

**Rejected because**:
- Namespace editors would lose the ability to create workspaces on upgrade.
- Dev Spaces and Web Terminal depend on that aggregated permission for the normal user path.
- The escalating writes are operator config and direct routing edits. Those can be removed from the aggregated role without taking workspace create away.

### Alternative 2: Add unaggregated view roles for operator config and routing

Remove those resources from `view-workspaces` and ship `view-devworkspace-operator-config` and `view-devworkspace-routing` with no aggregation labels.

**Rejected because**:
- Read does not cause the operator to create cluster objects, so the guide allows aggregation.
- Existing `view`, `edit`, and `admin` subjects would lose `kubectl get` on routings and operator config until someone bound the new roles.

### Alternative 3: Enumerate the controller service account wildcards in this change

Replace `resources=*,verbs=*` on `workspace.devfile.io` and `controller.devfile.io` in the controller ClusterRole with an explicit list.

**Rejected because**:
- That ClusterRole is not aggregated onto users. The guide's wildcard rule for this remediation applies to the user-facing roles, which already name every group, resource, and verb.
- An incomplete list drops status or finalizer permission and breaks reconcile on upgrade. That work can land separately.

## Consequences

### Positive

1. Namespace `edit` and `admin` can still create and edit DevWorkspaces and DevWorkspaceTemplates after upgrade.
2. Those subjects can no longer write DevWorkspaceOperatorConfig or DevWorkspaceRouting through the roles this operator ships. On OLM Classic, OLM keeps granting those writes until an administrator sets `OLMConfig` `cluster` `spec.features.roleAggregation.disable` to `true` and leaves both kinds out of `enableAPIs`. See [docs/rbac.md](../docs/rbac.md).
3. Cluster administrators can delegate either escalating write with a namespace RoleBinding.

### Negative

1. A subject who edited operator config or routings only because they held namespace `edit` or `admin` loses that write on upgrade. They keep read access.
2. Products or scripts that created DevWorkspaceRouting or DevWorkspaceOperatorConfig objects as a namespace editor need a RoleBinding to the new role.

### Neutral

1. The controller service account still creates routings and updates status through its own ClusterRole.

## References

- [docs/rbac.md](../docs/rbac.md)
- [CVE-2026-133354](https://access.redhat.com/security/cve/cve-2026-133354)
- [RHSB-2026-022](https://access.redhat.com/security/vulnerabilities/RHSB-2026-022)
- Kubernetes user-facing roles: https://kubernetes.io/docs/reference/access-authn-authz/rbac/#user-facing-roles
