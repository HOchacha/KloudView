export const actionPermissions = {
  "create-resource": ["resources", "create"],
  "edit-resource": ["resources", "update"],
  "delete-resource": ["resources", "delete"],
  "create-group": ["groups", "create"],
  "edit-group": ["groups", "update"],
  "manage-members": ["groups", "update"],
  "delete-group": ["groups", "delete"],
  "create-role": ["roles", "create"],
  "edit-role": ["roles", "update"],
  "delete-role": ["roles", "delete"],
  "create-scope": ["scopes", "create"],
  "edit-scope": ["scopes", "update"],
  "delete-scope": ["scopes", "delete"],
  "create-binding": ["bindings", "create"],
  "edit-binding": ["bindings", "update"],
  "delete-binding": ["bindings", "delete"],
  "create-operation": ["operations", "create"],
  "capture-logs": ["operations", "create"],
  "approve-operation": ["operations", "approve"],
  "delete-agent": ["agents", "delete"],
  "issue-token": ["agents", "create"],
  "ack-alert": ["alerts", "update"],
  "resolve-alert": ["alerts", "update"],
  "pick-all-resources": ["resources", "read"],
  "bulk-set-tag": ["resources", "update"],
  "bulk-remove-tag": ["resources", "update"],
  "bulk-add-group": ["groups", "update"],
  "bulk-delete-resources": ["resources", "delete"],
  "remove-picked-agents": ["agents", "delete"],
  "delete-picked-alerts": ["alerts", "delete"],
  "create-incident": ["incidents", "create"],
  "delete-incident": ["incidents", "delete"],
  "edit-incident": ["incidents", "update"],
  "add-incident-note": ["incidents", "update"],
  "change-incident-status": ["incidents", "update"],
  "create-batch": ["operations", "create"],
  "approve-batch": ["operations", "approve"],
  "abort-batch": ["operations", "create"],
  "create-alert-rule": ["alert-rules", "create"],
  "new-rule": ["alert-rules", "create"],
  "edit-alert-rule": ["alert-rules", "update"],
  "delete-alert-rule": ["alert-rules", "delete"],
  silence: ["alert-rules", "create"],
  "silence-alert": ["alert-rules", "create"],
  "resource-maintenance": ["alert-rules", "create"],
  "end-maintenance": ["alert-rules", "update"],
  "edit-alert-silence": ["alert-rules", "update"],
  "delete-alert-silence": ["alert-rules", "delete"],
  "create-runbook": ["runbooks", "create"],
  "edit-runbook": ["runbooks", "update"],
  "delete-runbook": ["runbooks", "delete"],
  "execute-runbook": ["runbooks", "execute"],
  "approve-runbook": ["runbooks", "approve"],
  // Runbook runs. Stopping is its own permission: whoever may halt a procedure
  // mid-incident is not the same person as whoever may start one.
  "create-runbook-run": ["runbook-runs", "create"],
  "approve-runbook-run": ["runbook-runs", "approve"],
  // Recording what a person found on a host the engine lost track of, and
  // choosing what happens next, is the same judgement as approving the run.
  "observe-runbook-run": ["runbook-runs", "approve"],
  "stop-runbook-run": ["runbook-runs", "stop"],
  // The dry run and the record are reads of what a run would do and did.
  "plan-runbook-run": ["runbook-runs", "read"],
  "export-runbook-run": ["runbook-runs", "read"],
  "export-runbook-record": ["runbook-runs", "read"],
  // Service recovery. Opening the proposal is a read of the node's services and
  // starts nothing, which is the grant the server answers it with. Asking for
  // the recovery is asking for a run, and is gated no more loosely than asking
  // for one by hand; copying the steps writes a runbook.
  "recover-service": ["services", "read"],
  "plan-service-recovery": ["runbook-runs", "read"],
  "request-service-recovery": ["runbook-runs", "create"],
  "copy-service-procedure": ["runbooks", "create"],
  "create-terminal-session": ["terminal", "create"],
  "connect-terminal": ["terminal", "create"],
  "approve-terminal": ["terminal", "approve"],
  "approve-terminal-self": ["terminal", "approve-self"],
  "close-terminal": ["terminal", "close"],
  "delete-terminal-recording": ["terminal", "close"],
  "create-user": ["users", "create"],
  "edit-user": ["users", "update"],
  "delete-user": ["users", "delete"],
  "confirm-service": ["services", "update"],
  "create-site": ["sites", "create"],
  "edit-site": ["sites", "update"],
  "delete-site": ["sites", "delete"],
  "create-protection-group": ["protection-groups", "create"],
  "edit-protection-group": ["protection-groups", "update"],
  "delete-protection-group": ["protection-groups", "delete"],
  // Putting a service into a group is a change to that group.
  "protect-service": ["protection-groups", "update"],
  // Power fencing. Four grants, because they are four different trusts.
  // Reading what is recorded and what a controller says is one. Cutting a
  // server's power is the second and is the one that cannot be taken back.
  // Switching a server on again is the third, because a failback is a decision
  // somebody makes on purpose. Changing what a controller is -- its address, its
  // credential, the way its certificate is checked -- is the fourth, and it is
  // the grant that guards who may declare a disaster, because somebody who can
  // repoint a controller can decide which server gets switched off.
  "create-power-controller": ["protection-groups", "declare-authority"],
  "edit-power-controller": ["protection-groups", "declare-authority"],
  "delete-power-controller": ["protection-groups", "declare-authority"],
  "check-power-state": ["power-fencing", "read"],
  "power-fence-attempts": ["power-fencing", "read"],
  "fence-power": ["power-fencing", "fence"],
  "power-on-node": ["power-fencing", "power-on"],
  // One person's word that a server is off. Its own grant, because it is the
  // one place a recovery rests on a person rather than on a reading.
  "attest-fence": ["power-fencing", "attest"],
  // Who may declare a disaster for a group is read with the group itself.
  "group-declarers": ["protection-groups", "read"],
  // Declaring a disaster, and the failover it authorises. Two grants, because
  // the whole of this step is that one account cannot be both people: whoever
  // declares may not be whoever approves. Taking a declaration back is the
  // declarer's own grant, since it undoes their own statement and nothing else.
  // Reading the plan is a read of the group: the dry run touches no host, and a
  // plan nobody may read before the night is a plan nobody has read.
  "failover-plan": ["protection-groups", "read"],
  "export-failover-plan": ["protection-groups", "read"],
  "declare-disaster": ["protection-groups", "declare"],
  "withdraw-declaration": ["protection-groups", "declare"],
  "approve-declaration": ["protection-groups", "approve-declaration"],
  // Starting the failover creates a run, so it is gated as creating one. The
  // server additionally refuses it unless the caller holds the grant for every
  // server step in the procedure, the power fence included; this is the
  // console's own gate on offering the button at all.
  "start-failover": ["runbook-runs", "create"],
  // Where a group's traffic goes. Three grants, because they are three
  // different trusts. Reading what is written down is the group's own read.
  // Changing where a bank's traffic is pointed is the grant that guards who may
  // declare a disaster, because somebody who may repoint a name can decide
  // which site a customer reaches. Moving it, and looking from outside to
  // settle whether it moved, is the one action that changes anything beyond
  // this server, and carries its own grant.
  "group-traffic-switch": ["protection-groups", "read"],
  "write-traffic-switch": ["protection-groups", "declare-authority"],
  "edit-traffic-switch": ["protection-groups", "declare-authority"],
  "delete-traffic-switch": ["protection-groups", "declare-authority"],
  "switch-traffic-now": ["protection-groups", "switch-traffic"],
  "observe-traffic-switch": ["protection-groups", "switch-traffic"],
  // How a service can be proved to answer. Writing one down is an update,
  // because the address it names is the address this server will dial. Reading
  // one, and taking a reading, is a read: a reader can only ask for an address
  // somebody with update already wrote down, and what keeps a reader from
  // turning it into load is the bound on how many readings run at once.
  "group-service-checks": ["protection-groups", "read"],
  "run-service-check": ["protection-groups", "read"],
  "create-service-check": ["protection-groups", "update"],
  "edit-service-check": ["protection-groups", "update"],
  "delete-service-check": ["protection-groups", "update"],
  "create-team": ["teams", "create"],
  "edit-team": ["teams", "update"],
  "delete-team": ["teams", "delete"],
  "auto-group": ["groups", "create"],
  "create-inhibition": ["alert-rules", "create"],
  "edit-inhibition": ["alert-rules", "update"],
  "delete-inhibition": ["alert-rules", "delete"],
  "create-channel": ["alert-rules", "create"],
  "edit-channel": ["alert-rules", "update"],
  "delete-channel": ["alert-rules", "delete"],
  "create-route": ["alert-rules", "create"],
  "edit-route": ["alert-rules", "update"],
  "delete-route": ["alert-rules", "delete"],
  "export-alerts": ["alerts", "read"],
  "export-outages": ["alerts", "read"],
  "export-coverage": ["resources", "read"],
  "export-alert-config": ["alert-rules", "read"],
  "export-rule-changes": ["alert-rules", "read"],
  "alert-rule-history": ["alert-rules", "read"],
  "import-alert-config": ["alert-rules", "update"],
  "generate-judgement-sheet": ["judgement-sheets", "create"],
  "confirm-judgement-sheet": ["judgement-sheets", "confirm"],
  // The spreadsheet is the same day the page already shows, so it is gated by
  // the permission the page itself is read with.
  "export-judgement-sheet": ["metrics", "read"],
  "generate-dr-sheet": ["dr-sheets", "create"],
  "confirm-dr-sheet": ["dr-sheets", "confirm"],
  // As with the judgement sheet's export: the CSV holds the day already on
  // screen, so it is gated by what the readiness page itself is read with.
  "export-dr-sheet": ["protection-groups", "read"],
};

// Permissions can() asks about directly rather than through a [data-action]
// button. Fetched alongside the mapped ones, since unknown reads as denied.
export const directPermissions = [
  ["relations", "create"],
  ["relations", "delete"],
  ["alert-rules", "read-secrets"],
  ["services", "read"],
  ["sites", "read"],
  ["protection-groups", "read"],
];

// Every permission the console needs a decision for, deduplicated.
export function permissionChecks() {
  return [
    ...new Set(
      [...Object.values(actionPermissions), ...directPermissions].map((pair) =>
        pair.join(":"),
      ),
    ),
  ];
}

// Absence is not a grant: the map is empty before the first sync and after a
// failed one.
export function hasPermission(permissions, resource, action) {
  return permissions[`${resource}:${action}`] === true;
}
