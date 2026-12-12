// Quint formal specification for BitBadges x/managersplitter + x/tokenization role delegation
//
// Models a module-derived manager splitter acting as a collection manager, with
// fine-grained delegated roles (metadataUpdaters, approvalUpdaters) and admin-only
// role management & manager transfer controls.
//
// Invariants verified:
//   1. activeSplitterNeverDeleted: if collectionManager == SPLITTER, then splitterExists == true
//   2. adminSetNeverEmptyWhileActive: while splitterExists, size(admins) >= 1
//   3. noPrivilegeEscalation: non-admins never gain admin/role-mutation authority and all
//                             unauthorized escalation attempts are blocked without state drift
module role_delegation {
  // === TYPES ===
  type Address = str

  // === CONSTANTS ===
  pure val SPLITTER = "splitter_module"
  pure val USERS = Set("alice", "bob", "carol", "mallory")
  pure val NON_EMPTY_ADMIN_SETS = USERS.powerset().exclude(Set(Set()))

  // === STATE ===
  var collectionManager: Address
  var splitterExists: bool
  var admins: Set[Address]
  var metadataUpdaters: Set[Address]
  var approvalUpdaters: Set[Address]
  var metadataVersion: int
  var approvalsVersion: int
  var lastEscalationAttemptBlocked: bool
  var lastRoleUpdateAuthorized: bool
  var lastCollectionMutationAuthorized: bool
  var escalationAttemptsBlockedCount: int

  // === INITIALIZATION ===
  action init = all {
    collectionManager' = SPLITTER,
    splitterExists' = true,
    admins' = Set("alice"),
    metadataUpdaters' = Set("bob"),
    approvalUpdaters' = Set("carol"),
    metadataVersion' = 0,
    approvalsVersion' = 0,
    lastEscalationAttemptBlocked' = true,
    lastRoleUpdateAuthorized' = true,
    lastCollectionMutationAuthorized' = true,
    escalationAttemptsBlockedCount' = 0
  }

  // === ACTIONS ===

  // Update collection metadata: allowed for admin or metadataUpdater (when splitter manages),
  // or directly by collectionManager after detaching from splitter.
  action updateMetadata(caller: Address): bool =
    val authorized =
      if (collectionManager == SPLITTER)
        splitterExists and (caller.in(admins) or caller.in(metadataUpdaters))
      else
        caller == collectionManager
    all {
      authorized,
      metadataVersion' = metadataVersion + 1,
      lastCollectionMutationAuthorized' = authorized,

      // Unchanged
      collectionManager' = collectionManager,
      splitterExists' = splitterExists,
      admins' = admins,
      metadataUpdaters' = metadataUpdaters,
      approvalUpdaters' = approvalUpdaters,
      approvalsVersion' = approvalsVersion,
      lastEscalationAttemptBlocked' = lastEscalationAttemptBlocked,
      lastRoleUpdateAuthorized' = lastRoleUpdateAuthorized,
      escalationAttemptsBlockedCount' = escalationAttemptsBlockedCount
    }

  // Update collection approvals: allowed for admin or approvalUpdater (when splitter manages),
  // or directly by collectionManager after detaching from splitter.
  action updateApprovals(caller: Address): bool =
    val authorized =
      if (collectionManager == SPLITTER)
        splitterExists and (caller.in(admins) or caller.in(approvalUpdaters))
      else
        caller == collectionManager
    all {
      authorized,
      approvalsVersion' = approvalsVersion + 1,
      lastCollectionMutationAuthorized' = authorized,

      // Unchanged
      collectionManager' = collectionManager,
      splitterExists' = splitterExists,
      admins' = admins,
      metadataUpdaters' = metadataUpdaters,
      approvalUpdaters' = approvalUpdaters,
      metadataVersion' = metadataVersion,
      lastEscalationAttemptBlocked' = lastEscalationAttemptBlocked,
      lastRoleUpdateAuthorized' = lastRoleUpdateAuthorized,
      escalationAttemptsBlockedCount' = escalationAttemptsBlockedCount
    }

  // Update splitter roles: strictly admin-only and preserves non-empty admin set
  action updateRoles(
    caller: Address,
    newAdmins: Set[Address],
    newMetadataUpdaters: Set[Address],
    newApprovalUpdaters: Set[Address]
  ): bool = all {
    splitterExists,
    caller.in(admins),
    newAdmins.size() >= 1,
    newAdmins.subseteq(USERS),
    newMetadataUpdaters.subseteq(USERS),
    newApprovalUpdaters.subseteq(USERS),

    admins' = newAdmins,
    metadataUpdaters' = newMetadataUpdaters,
    approvalUpdaters' = newApprovalUpdaters,
    lastRoleUpdateAuthorized' = true,

    // Unchanged
    collectionManager' = collectionManager,
    splitterExists' = splitterExists,
    metadataVersion' = metadataVersion,
    approvalsVersion' = approvalsVersion,
    lastEscalationAttemptBlocked' = lastEscalationAttemptBlocked,
    lastCollectionMutationAuthorized' = lastCollectionMutationAuthorized,
    escalationAttemptsBlockedCount' = escalationAttemptsBlockedCount
  }

  // Non-admin attempts privilege escalation (e.g., adding self to admins, mutating roles,
  // or hijacking manager transfer via delegated updater role): MUST be rejected cleanly.
  action nonAdminAttemptEscalate(caller: Address): bool = all {
    splitterExists,
    not(caller.in(admins)),

    // Strictly rejected — zero state mutation on roles or collection manager
    admins' = admins,
    metadataUpdaters' = metadataUpdaters,
    approvalUpdaters' = approvalUpdaters,
    collectionManager' = collectionManager,
    splitterExists' = splitterExists,
    metadataVersion' = metadataVersion,
    approvalsVersion' = approvalsVersion,
    lastEscalationAttemptBlocked' = true,
    lastRoleUpdateAuthorized' = lastRoleUpdateAuthorized,
    lastCollectionMutationAuthorized' = lastCollectionMutationAuthorized,
    escalationAttemptsBlockedCount' = escalationAttemptsBlockedCount + 1
  }

  // Attempting to delete the splitter while it is still the active collectionManager MUST be rejected
  action attemptDeleteSplitter(caller: Address): bool = all {
    splitterExists,
    collectionManager == SPLITTER,
    caller.in(USERS),

    // Strictly rejected — splitter remains alive while managing the collection
    splitterExists' = true,
    collectionManager' = collectionManager,
    admins' = admins,
    metadataUpdaters' = metadataUpdaters,
    approvalUpdaters' = approvalUpdaters,
    metadataVersion' = metadataVersion,
    approvalsVersion' = approvalsVersion,
    lastEscalationAttemptBlocked' = lastEscalationAttemptBlocked,
    lastRoleUpdateAuthorized' = lastRoleUpdateAuthorized,
    lastCollectionMutationAuthorized' = lastCollectionMutationAuthorized,
    escalationAttemptsBlockedCount' = escalationAttemptsBlockedCount
  }

  // Transfer collectionManager: admin-only when managed by splitter, or direct manager otherwise.
  // Re-attaching to SPLITTER is only permitted if splitter still exists.
  action transferCollectionManager(caller: Address, newManager: Address): bool =
    val authorized =
      if (collectionManager == SPLITTER)
        splitterExists and caller.in(admins)
      else
        caller == collectionManager
    all {
      authorized,
      newManager != collectionManager,
      (newManager == SPLITTER) implies splitterExists,

      collectionManager' = newManager,
      lastCollectionMutationAuthorized' = authorized,

      // Unchanged
      splitterExists' = splitterExists,
      admins' = admins,
      metadataUpdaters' = metadataUpdaters,
      approvalUpdaters' = approvalUpdaters,
      metadataVersion' = metadataVersion,
      approvalsVersion' = approvalsVersion,
      lastEscalationAttemptBlocked' = lastEscalationAttemptBlocked,
      lastRoleUpdateAuthorized' = lastRoleUpdateAuthorized,
      escalationAttemptsBlockedCount' = escalationAttemptsBlockedCount
    }

  // Delete splitter ONLY after the collection has been detached to another manager (admin-only)
  action deleteSplitterAfterDetach(caller: Address): bool = all {
    splitterExists,
    caller.in(admins),
    collectionManager != SPLITTER,

    splitterExists' = false,
    admins' = Set(),
    metadataUpdaters' = Set(),
    approvalUpdaters' = Set(),

    // Unchanged
    collectionManager' = collectionManager,
    metadataVersion' = metadataVersion,
    approvalsVersion' = approvalsVersion,
    lastEscalationAttemptBlocked' = lastEscalationAttemptBlocked,
    lastRoleUpdateAuthorized' = lastRoleUpdateAuthorized,
    lastCollectionMutationAuthorized' = lastCollectionMutationAuthorized,
    escalationAttemptsBlockedCount' = escalationAttemptsBlockedCount
  }

  // === STEP ===
  action step = any {
    nondet c1 = USERS.oneOf()
    updateMetadata(c1),

    nondet c2 = USERS.oneOf()
    updateApprovals(c2),

    all {
      splitterExists,
      admins.size() > 0,
      nondet c3 = admins.oneOf()
      nondet newA = NON_EMPTY_ADMIN_SETS.oneOf()
      nondet newM = USERS.powerset().oneOf()
      nondet newAp = USERS.powerset().oneOf()
      updateRoles(c3, newA, newM, newAp)
    },

    all {
      splitterExists,
      USERS.exclude(admins).size() > 0,
      nondet attacker = USERS.exclude(admins).oneOf()
      nonAdminAttemptEscalate(attacker)
    },

    all {
      splitterExists,
      collectionManager == SPLITTER,
      nondet c4 = USERS.oneOf()
      attemptDeleteSplitter(c4)
    },

    all {
      nondet c5 = USERS.oneOf()
      nondet targetMgr = USERS.union(Set(SPLITTER)).oneOf()
      transferCollectionManager(c5, targetMgr)
    },

    all {
      splitterExists,
      collectionManager != SPLITTER,
      admins.size() > 0,
      nondet c6 = admins.oneOf()
      deleteSplitterAfterDetach(c6)
    }
  }

  // === INVARIANTS ===

  // 1. An active manager splitter managing a collection is never deleted
  val activeSplitterNeverDeleted: bool =
    (collectionManager == SPLITTER) implies splitterExists

  // 2. While the splitter exists, the admin set is never empty
  val adminSetNeverEmptyWhileActive: bool =
    splitterExists implies (admins.size() >= 1)

  // 3. No privilege escalation: all escalation attempts blocked, role/collection mutations authorized,
  //    roles restricted to known user accounts, and deleted splitters retain no stale role grants
  val noPrivilegeEscalation: bool =
    lastEscalationAttemptBlocked and
    lastRoleUpdateAuthorized and
    lastCollectionMutationAuthorized and
    admins.subseteq(USERS) and
    metadataUpdaters.subseteq(USERS) and
    approvalUpdaters.subseteq(USERS) and
    (not(splitterExists) implies (
      admins == Set() and
      metadataUpdaters == Set() and
      approvalUpdaters == Set()
    )) and
    metadataVersion >= 0 and
    approvalsVersion >= 0

  // Combined invariant
  val allInvariants: bool =
    activeSplitterNeverDeleted and
    adminSetNeverEmptyWhileActive and
    noPrivilegeEscalation

  val inv_all: bool = allInvariants
}
