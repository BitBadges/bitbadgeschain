// Composable Quint Primitive 5: Permission Permanence Lattice
//
// Composes `range_algebra_core` to model x/tokenization's monotonic permission
// freeze lattice (`permissions_validate_updates.go`, `universal_permissions.go`,
// `msg_server_universal_update_collection.go`):
//   - `permanentlyPermittedTimes` and `permanentlyForbiddenTimes` must remain
//     strictly disjoint at all times.
//   - Once any time point is placed in `permanentlyPermittedTimes` or
//     `permanentlyForbiddenTimes`, NO subsequent update can ever remove, shrink,
//     or flip it to the opposite set.
//   - Collection-level invariants (`noForcefulPostMint`, `disablePoolCreation`)
//     are immutable after collection creation; when `noForcefulPostMint` is true,
//     non-Mint approvals with `overrideFromOutgoing` or `overrideToIncoming` are
//     permanently forbidden.
//
// Exports:
//   - `permission_lattice_core`: pure functional lattice types, validators, and invariants.
//   - `permission_lattice`: standalone state machine testing both valid monotonic
//     freezes AND adversarial unfreeze/contradiction attempts.

module permission_lattice_core {
  import range_algebra_core.* from "./range_algebra"

  // === TYPES ===
  type PermissionSlot = {
    permitted: List[Range],
    forbidden: List[Range]
  }

  type PermissionLattice = {
    canDelete: PermissionSlot,
    canUpdateApprovals: PermissionSlot,
    canUpdateValidTokenIds: PermissionSlot,
    noForcefulPostMint: bool,
    disablePoolCreation: bool,
    invariantsFrozen: bool
  }

  // === PURE CONSTRUCTORS & VALIDATORS ===

  pure val EMPTY_SLOT: PermissionSlot = {
    permitted: [],
    forbidden: []
  }

  pure def initPermissionLattice(noForceful: bool, disablePools: bool): PermissionLattice = {
    canDelete: EMPTY_SLOT,
    canUpdateApprovals: EMPTY_SLOT,
    canUpdateValidTokenIds: EMPTY_SLOT,
    noForcefulPostMint: noForceful,
    disablePoolCreation: disablePools,
    invariantsFrozen: true
  }

  // Well-formed slot: both range lists canonical and strictly disjoint
  pure def isValidPermissionSlot(slot: PermissionSlot): bool =
    isCanonical(slot.permitted) and
    isCanonical(slot.forbidden) and
    not(rangesOverlap(slot.permitted, slot.forbidden))

  // Monotonic freeze transition: every previously permitted/forbidden point stays frozen
  pure def isValidSlotUpdate(oldSlot: PermissionSlot, newSlot: PermissionSlot): bool =
    isValidPermissionSlot(oldSlot) and
    isValidPermissionSlot(newSlot) and
    isSubrangeSet(oldSlot.permitted, newSlot.permitted) and
    isSubrangeSet(oldSlot.forbidden, newSlot.forbidden)

  // Validate full permission lattice update (matches ValidatePermissionsUpdate + ErrInvariantsImmutable)
  pure def isValidLatticeUpdate(oldLat: PermissionLattice, newLat: PermissionLattice): bool =
    isValidSlotUpdate(oldLat.canDelete, newLat.canDelete) and
    isValidSlotUpdate(oldLat.canUpdateApprovals, newLat.canUpdateApprovals) and
    isValidSlotUpdate(oldLat.canUpdateValidTokenIds, newLat.canUpdateValidTokenIds) and
    (not(oldLat.invariantsFrozen) or (
      newLat.invariantsFrozen and
      newLat.noForcefulPostMint == oldLat.noForcefulPostMint and
      newLat.disablePoolCreation == oldLat.disablePoolCreation
    )) and
    (oldLat.noForcefulPostMint implies newLat.noForcefulPostMint) and
    (oldLat.disablePoolCreation implies newLat.disablePoolCreation)

  // Action permission check at block time `t`:
  // Unhandled times are allowed; `permanentlyForbidden` permanently blocks the action.
  pure def isActionPermittedAtTime(slot: PermissionSlot, currTime: int): bool =
    not(containsPoint(slot.forbidden, currTime))

  // `noForcefulPostMint` guardrail for collection approval updates
  pure def approvalRespectsNoForceful(
    lat: PermissionLattice,
    isMintOnlyFrom: bool,
    overrideOut: bool,
    overrideIn: bool
  ): bool =
    not(lat.noForcefulPostMint) or isMintOnlyFrom or (not(overrideOut) and not(overrideIn))

  // === PURE INVARIANT PREDICATES ===

  pure def inv_lattice_well_formed(lat: PermissionLattice): bool =
    isValidPermissionSlot(lat.canDelete) and
    isValidPermissionSlot(lat.canUpdateApprovals) and
    isValidPermissionSlot(lat.canUpdateValidTokenIds)
}

module permission_lattice {
  import range_algebra_core.* from "./range_algebra"
  import permission_lattice_core.*

  pure val TIME_MIN = 1
  pure val TIME_MAX = 10
  pure val TIMES = TIME_MIN.to(TIME_MAX)

  // === STATE ===
  var lat: PermissionLattice
  // Historical monotonic shadows: union of every range EVER frozen as permitted / forbidden
  var everDeletePermitted: List[Range]
  var everDeleteForbidden: List[Range]
  var everApprovalsPermitted: List[Range]
  var everApprovalsForbidden: List[Range]
  var initialNoForceful: bool
  var initialDisablePool: bool
  var forcefulBypassAccepted: bool
  var lastUpdateAccepted: bool

  // === INITIALIZATION ===
  action init = all {
    lat' = initPermissionLattice(true, true),
    everDeletePermitted' = [],
    everDeleteForbidden' = [],
    everApprovalsPermitted' = [],
    everApprovalsForbidden' = [],
    initialNoForceful' = true,
    initialDisablePool' = true,
    forcefulBypassAccepted' = false,
    lastUpdateAccepted' = true
  }

  // === ACTIONS ===

  // Attempt arbitrary (possibly adversarial!) update to canDelete slot
  action tryUpdateCanDelete(nextPerm: List[Range], nextForb: List[Range]): bool =
    val candidateSlot: PermissionSlot = {
      permitted: mergeRanges(nextPerm),
      forbidden: mergeRanges(nextForb)
    }
    val candidateLat: PermissionLattice = {
      canDelete: candidateSlot,
      canUpdateApprovals: lat.canUpdateApprovals,
      canUpdateValidTokenIds: lat.canUpdateValidTokenIds,
      noForcefulPostMint: lat.noForcefulPostMint,
      disablePoolCreation: lat.disablePoolCreation,
      invariantsFrozen: lat.invariantsFrozen
    }
    if (isValidLatticeUpdate(lat, candidateLat)) {
      all {
        lat' = candidateLat,
        everDeletePermitted' = mergeRanges(everDeletePermitted.concat(candidateSlot.permitted)),
        everDeleteForbidden' = mergeRanges(everDeleteForbidden.concat(candidateSlot.forbidden)),
        everApprovalsPermitted' = everApprovalsPermitted,
        everApprovalsForbidden' = everApprovalsForbidden,
        initialNoForceful' = initialNoForceful,
        initialDisablePool' = initialDisablePool,
        forcefulBypassAccepted' = forcefulBypassAccepted,
        lastUpdateAccepted' = true
      }
    } else {
      all {
        lat' = lat,
        everDeletePermitted' = everDeletePermitted,
        everDeleteForbidden' = everDeleteForbidden,
        everApprovalsPermitted' = everApprovalsPermitted,
        everApprovalsForbidden' = everApprovalsForbidden,
        initialNoForceful' = initialNoForceful,
        initialDisablePool' = initialDisablePool,
        forcefulBypassAccepted' = forcefulBypassAccepted,
        lastUpdateAccepted' = false
      }
    }

  // Monotonically freeze an additional time range into canUpdateApprovals
  action tryFreezeApprovalsRange(r: Range, asForbidden: bool): bool =
    val nextPerm = if (asForbidden) lat.canUpdateApprovals.permitted
                   else mergeRanges(lat.canUpdateApprovals.permitted.append(r))
    val nextForb = if (asForbidden) mergeRanges(lat.canUpdateApprovals.forbidden.append(r))
                   else lat.canUpdateApprovals.forbidden
    val candidateSlot: PermissionSlot = { permitted: nextPerm, forbidden: nextForb }
    val candidateLat: PermissionLattice = {
      canDelete: lat.canDelete,
      canUpdateApprovals: candidateSlot,
      canUpdateValidTokenIds: lat.canUpdateValidTokenIds,
      noForcefulPostMint: lat.noForcefulPostMint,
      disablePoolCreation: lat.disablePoolCreation,
      invariantsFrozen: lat.invariantsFrozen
    }
    if (isValidLatticeUpdate(lat, candidateLat)) {
      all {
        lat' = candidateLat,
        everDeletePermitted' = everDeletePermitted,
        everDeleteForbidden' = everDeleteForbidden,
        everApprovalsPermitted' = mergeRanges(everApprovalsPermitted.concat(candidateSlot.permitted)),
        everApprovalsForbidden' = mergeRanges(everApprovalsForbidden.concat(candidateSlot.forbidden)),
        initialNoForceful' = initialNoForceful,
        initialDisablePool' = initialDisablePool,
        forcefulBypassAccepted' = forcefulBypassAccepted,
        lastUpdateAccepted' = true
      }
    } else {
      all {
        lat' = lat,
        everDeletePermitted' = everDeletePermitted,
        everDeleteForbidden' = everDeleteForbidden,
        everApprovalsPermitted' = everApprovalsPermitted,
        everApprovalsForbidden' = everApprovalsForbidden,
        initialNoForceful' = initialNoForceful,
        initialDisablePool' = initialDisablePool,
        forcefulBypassAccepted' = forcefulBypassAccepted,
        lastUpdateAccepted' = false
      }
    }

  // Adversarial attempt to flip noForcefulPostMint or disablePoolCreation after creation
  action tryWeakenInvariants(nextNoForceful: bool, nextDisablePool: bool): bool =
    val candidateLat: PermissionLattice = {
      canDelete: lat.canDelete,
      canUpdateApprovals: lat.canUpdateApprovals,
      canUpdateValidTokenIds: lat.canUpdateValidTokenIds,
      noForcefulPostMint: nextNoForceful,
      disablePoolCreation: nextDisablePool,
      invariantsFrozen: lat.invariantsFrozen
    }
    if (isValidLatticeUpdate(lat, candidateLat)) {
      all {
        lat' = candidateLat,
        everDeletePermitted' = everDeletePermitted,
        everDeleteForbidden' = everDeleteForbidden,
        everApprovalsPermitted' = everApprovalsPermitted,
        everApprovalsForbidden' = everApprovalsForbidden,
        initialNoForceful' = initialNoForceful,
        initialDisablePool' = initialDisablePool,
        forcefulBypassAccepted' = forcefulBypassAccepted,
        lastUpdateAccepted' = true
      }
    } else {
      all {
        lat' = lat,
        everDeletePermitted' = everDeletePermitted,
        everDeleteForbidden' = everDeleteForbidden,
        everApprovalsPermitted' = everApprovalsPermitted,
        everApprovalsForbidden' = everApprovalsForbidden,
        initialNoForceful' = initialNoForceful,
        initialDisablePool' = initialDisablePool,
        forcefulBypassAccepted' = forcefulBypassAccepted,
        lastUpdateAccepted' = false
      }
    }

  // Attempt to install a collection approval with override flags
  action tryInstallApproval(isMintOnly: bool, ovOut: bool, ovIn: bool): bool =
    val ok = approvalRespectsNoForceful(lat, isMintOnly, ovOut, ovIn)
    all {
      lat' = lat,
      everDeletePermitted' = everDeletePermitted,
      everDeleteForbidden' = everDeleteForbidden,
      everApprovalsPermitted' = everApprovalsPermitted,
      everApprovalsForbidden' = everApprovalsForbidden,
      initialNoForceful' = initialNoForceful,
      initialDisablePool' = initialDisablePool,
      forcefulBypassAccepted' = (forcefulBypassAccepted or (ok and not(isMintOnly) and (ovOut or ovIn) and lat.noForcefulPostMint)),
      lastUpdateAccepted' = ok
    }

  // === STEP ===
  action step = any {
    // Valid monotonic expansion OR adversarial shrink/flip on canDelete
    nondet s1 = TIMES.oneOf()
    nondet e1 = s1.to(TIME_MAX).oneOf()
    nondet s2 = TIMES.oneOf()
    nondet e2 = s2.to(TIME_MAX).oneOf()
    nondet keepOld = Set(true, false).oneOf()
    val candPerm = if (keepOld) lat.canDelete.permitted.append({ start: s1, end: e1 }) else [{ start: s1, end: e1 }]
    val candForb = if (keepOld) lat.canDelete.forbidden.append({ start: s2, end: e2 }) else [{ start: s2, end: e2 }]
    tryUpdateCanDelete(candPerm, candForb),

    nondet s3 = TIMES.oneOf()
    nondet e3 = s3.to(TIME_MAX).oneOf()
    nondet asForb = Set(true, false).oneOf()
    tryFreezeApprovalsRange({ start: s3, end: e3 }, asForb),

    nondet nf = Set(true, false).oneOf()
    nondet dp = Set(true, false).oneOf()
    tryWeakenInvariants(nf, dp),

    nondet isMint = Set(true, false).oneOf()
    nondet ovOut = Set(true, false).oneOf()
    nondet ovIn = Set(true, false).oneOf()
    tryInstallApproval(isMint, ovOut, ovIn)
  }

  // === INVARIANTS ===

  // 1. Disjointness & canonicality of every permission slot
  val inv_disjoint_and_canonical: bool =
    inv_lattice_well_formed(lat)

  // 2. Permanence: NO time ever frozen as permitted or forbidden can ever be unfrozen or flipped
  val inv_frozen_ranges_irreversible: bool =
    isSubrangeSet(everDeletePermitted, lat.canDelete.permitted) and
    isSubrangeSet(everDeleteForbidden, lat.canDelete.forbidden) and
    not(rangesOverlap(everDeletePermitted, lat.canDelete.forbidden)) and
    not(rangesOverlap(everDeleteForbidden, lat.canDelete.permitted)) and
    isSubrangeSet(everApprovalsPermitted, lat.canUpdateApprovals.permitted) and
    isSubrangeSet(everApprovalsForbidden, lat.canUpdateApprovals.forbidden) and
    not(rangesOverlap(everApprovalsPermitted, lat.canUpdateApprovals.forbidden)) and
    not(rangesOverlap(everApprovalsForbidden, lat.canUpdateApprovals.permitted))

  // 3. Collection-level immutable invariants never weaken
  val inv_collection_invariants_immutable: bool =
    lat.noForcefulPostMint == initialNoForceful and
    lat.disablePoolCreation == initialDisablePool

  // 4. noForcefulPostMint strictly prevents non-Mint override approvals
  val inv_no_forceful_enforced: bool =
    not(forcefulBypassAccepted)

  val inv_all: bool =
    inv_disjoint_and_canonical and
    inv_frozen_ranges_irreversible and
    inv_collection_invariants_immutable and
    inv_no_forceful_enforced
}
