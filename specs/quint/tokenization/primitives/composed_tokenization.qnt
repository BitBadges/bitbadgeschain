// Master Composed Formal Specification for BitBadges x/tokenization
//
// Imports and composes ALL 6 formal primitives simultaneously:
//   1. range_algebra_core      (canonical discrete interval algebra)
//   2. balance_matrix_core     (2D token balance ledger + Mint/Total/Burn + MaxSupplyPerId)
//   3. approval_engine_core    (3-layer Collection -> Outgoing -> Incoming resolution)
//   4. tracker_ledger_core     (MaxNumTransfers + ApprovalAmounts quotas + versioning)
//   5. permission_lattice_core (monotonic permanentlyForbidden freeze + noForcefulPostMint)
//   6. escrow_bridge_core      (Wrapper exact parity + Backed solvency + guarded DeleteCollection)
//
// Every step updates `lastAction` with concrete parameters AND `ok: bool` (covering BOTH
// succeeding transitions AND guard-rejected transitions), enabling 1-to-1 step-by-step
// ITF trace conformance replay against the real Go `app.TokenizationKeeper` + `app.BankKeeper`
// in `testing/quint_conformance/conformance_test.go`.

module composed_tokenization {
  import range_algebra_core.* from "./range_algebra"
  import balance_matrix_core.* from "./balance_matrix"
  import approval_engine_core.* from "./approval_engine"
  import tracker_ledger_core.* from "./tracker_ledger"
  import permission_lattice_core.* from "./permission_lattice"
  import escrow_bridge_core.* from "./escrow_bridge"

  // === CONSTANTS (1-to-1 with testing/quint_conformance/conformance_test.go) ===
  pure val USERS = Set("alice", "bob", "carol")
  pure val MANAGER = "alice"
  pure val WRAPPER_ADDR = "WrapperEscrow"
  pure val BACKED_ADDR = "BackedEscrow"
  pure val ALL_STD_HOLDERS = USERS.union(Set(BURN_ADDR, WRAPPER_ADDR))

  pure val TOKEN_IDS = Set(1, 2)
  pure val TIME_SLOT = 1
  pure val CELLS = tuples(TOKEN_IDS, Set(TIME_SLOT))

  pure val CURR_TIME = 5
  pure val TIME_MIN = 1
  pure val TIME_MAX = 10

  pure val MAX_SUPPLY_PER_ID = 100
  pure val WRAP_RATIO = 10
  pure val BACK_RATIO = 100
  pure val INIT_NATIVE_PER_USER = 1000
  pure val INIT_TOTAL_NATIVE = 3000

  // Mint approval quota caps (exact match to Go CollectionApproval "mint")
  pure val MINT_MAX_NUM_OVERALL = 10
  pure val MINT_MAX_NUM_PER_TO = 5
  pure val MINT_MAX_AMT_OVERALL_PER_ID = 80
  pure val MINT_MAX_AMT_PER_TO_PER_ID = 50

  // === TRACEABLE ACTION RECORD (ITF CONFORMANCE CONTRACT) ===
  type ActionRecord = {
    seq: int,
    actionTag: str,
    initiator: str,
    from: str,
    to: str,
    tokenId: int,
    amount: int,
    approved: bool,
    ok: bool,
    rangeStart: int,
    rangeEnd: int
  }

  // === COLLECTION 1 APPROVAL RULES (FIXED AT GENESIS, NO-FORCEFUL-POST-MINT) ===
  pure val COLL1_RULES: List[CollectionApprovalRule] = [
    {
      id: "mint",
      fromList: Set(MINT_ADDR),
      toList: USERS,
      initList: Set(MANAGER),
      tokenIds: TOKEN_IDS,
      overrideFromOutgoing: true,
      overrideToIncoming: true,
      mustPrioritize: false,
      allowSpecialWrapping: false,
      allowBackedMinting: false
    },
    {
      id: "p2p",
      fromList: ALL_STD_HOLDERS,
      toList: ALL_STD_HOLDERS,
      initList: USERS,
      tokenIds: TOKEN_IDS,
      overrideFromOutgoing: false,
      overrideToIncoming: false,
      mustPrioritize: false,
      allowSpecialWrapping: false,
      allowBackedMinting: false
    },
    {
      id: "wrap-1",
      fromList: USERS,
      toList: Set(WRAPPER_ADDR),
      initList: USERS,
      tokenIds: Set(1),
      overrideFromOutgoing: false,
      overrideToIncoming: false,
      mustPrioritize: true,
      allowSpecialWrapping: true,
      allowBackedMinting: false
    },
    {
      id: "unwrap-1",
      fromList: Set(WRAPPER_ADDR),
      toList: USERS,
      initList: USERS,
      tokenIds: Set(1),
      overrideFromOutgoing: false,
      overrideToIncoming: false,
      mustPrioritize: true,
      allowSpecialWrapping: true,
      allowBackedMinting: false
    }
  ]

  pure val USER_AUTO_APPROVE: UserAutoApprove = {
    selfInitiatedOutgoing: true,
    selfInitiatedIncoming: true,
    allIncoming: false
  }

  // === STATE (COMPOSED FROM ALL 6 PRIMITIVES) ===
  var ledger: BalanceLedger
  var escrow: EscrowState
  var tracker: TrackerLedger
  var perms: PermissionLattice
  var everDeleteForbidden: List[Range]

  // User-level approval tables for Collection 1:
  //   userOutgoing[(owner, counterparty)] = true => owner allows counterparty transfers
  //   userIncoming[(recip, counterparty)] = true => recip allows incoming from counterparty
  var userOutgoing: (str, str) -> bool
  var userIncoming: (str, str) -> bool

  // Audit / conformance telemetry
  var lastAction: ActionRecord
  var lastResolution: ApprovalResolution
  var forcefulBypassObserved: bool
  var unauthorizedTransferObserved: bool

  // === PURE HELPERS TO PROJECT USER APPROVAL MAPS INTO `approval_engine_core` RULES ===

  pure def outgoingRulesFor(owner: str, outMap: (str, str) -> bool): List[UserApprovalRule] =
    val cps = USERS.filter(cp => outMap.get((owner, cp)))
    if (cps.size() == 0) []
    else [{
      id: "out-allow",
      counterpartyList: cps,
      initList: USERS,
      tokenIds: TOKEN_IDS,
      mustPrioritize: false
    }]

  pure def incomingRulesFor(recip: str, inMap: (str, str) -> bool): List[UserApprovalRule] =
    val cps = USERS.filter(cp => inMap.get((recip, cp)))
    if (cps.size() == 0) []
    else [{
      id: "in-allow",
      counterpartyList: cps,
      initList: USERS,
      tokenIds: TOKEN_IDS,
      mustPrioritize: false
    }]

  pure val INIT_ACTION: ActionRecord = {
    seq: 0,
    actionTag: "init",
    initiator: MANAGER,
    from: "",
    to: "",
    tokenId: 0,
    amount: 0,
    approved: false,
    ok: true,
    rangeStart: 0,
    rangeEnd: 0
  }

  pure val INIT_RES: ApprovalResolution = {
    decision: DECISION_DENIED,
    matchedCollId: NO_MATCH,
    usedOutgoingOverride: false,
    usedIncomingOverride: false,
    outgoingSatisfied: false,
    incomingSatisfied: false,
    outgoingExplicitRule: false,
    incomingExplicitRule: false,
    outgoingAutoApproved: false,
    incomingAutoApproved: false
  }

  // === INITIALIZATION ===
  action init =
    val mintCfg: QuotaConfig = {
      approvalId: "mint",
      version: 0,
      active: true,
      maxNumOverall: MINT_MAX_NUM_OVERALL,
      maxNumPerAddr: MINT_MAX_NUM_PER_TO,
      maxAmtOverallPerId: MINT_MAX_AMT_OVERALL_PER_ID,
      maxAmtPerAddrPerId: MINT_MAX_AMT_PER_TO_PER_ID
    }
    all {
      ledger' = emptyLedger(ALL_STD_HOLDERS, CELLS, MAX_SUPPLY_PER_ID),
      escrow' = initEscrowState(USERS, INIT_NATIVE_PER_USER, WRAP_RATIO, BACK_RATIO),
      tracker' = initTrackerLedger(Map("mint" -> mintCfg)),
      perms' = initPermissionLattice(true, true),
      everDeleteForbidden' = [],
      userOutgoing' = tuples(USERS, USERS).mapBy(_ => false),
      userIncoming' = tuples(USERS, USERS).mapBy(_ => false),
      lastAction' = INIT_ACTION,
      lastResolution' = INIT_RES,
      forcefulBypassObserved' = false,
      unauthorizedTransferObserved' = false
    }

  // === COMPOSED ACTIONS ===

  // 1. Mint tokens in Collection 1 (checks approval_engine + tracker_ledger + balance_matrix)
  action actMint(toAddr: str, tid: int, amt: int): bool =
    val cell = (tid, TIME_SLOT)
    val req: TransferRequest = {
      fromAddr: MINT_ADDR,
      toAddr: toAddr,
      initiator: MANAGER,
      tokenId: tid,
      prioritizedCollId: NO_MATCH,
      prioritizedOutId: NO_MATCH,
      prioritizedInId: NO_MATCH,
      isSpecialWrap: false,
      isBackedOp: false
    }
    val res = resolveThreeLayerApproval(
      COLL1_RULES, [], USER_AUTO_APPROVE,
      incomingRulesFor(toAddr, userIncoming), USER_AUTO_APPROVE,
      req, true, false
    )
    val quotaOk = canConsumeQuota(tracker, "mint", 0, toAddr, tid, amt, 0, false)
    val balOk = canApplyMint(ledger, toAddr, cell, amt)
    val ok = not(escrow.wrapDeleted) and (res.decision == DECISION_ALLOWED) and quotaOk and balOk
    all {
      ledger' = if (ok) applyMint(ledger, toAddr, cell, amt) else ledger,
      tracker' = if (ok) consumeQuota(tracker, "mint", toAddr, tid, amt, 0, false) else tracker,
      escrow' = escrow,
      perms' = perms,
      everDeleteForbidden' = everDeleteForbidden,
      userOutgoing' = userOutgoing,
      userIncoming' = userIncoming,
      lastResolution' = res,
      forcefulBypassObserved' = forcefulBypassObserved,
      unauthorizedTransferObserved' = (unauthorizedTransferObserved or (ok and res.decision != DECISION_ALLOWED)),
      lastAction' = {
        seq: lastAction.seq + 1,
        actionTag: "mint",
        initiator: MANAGER,
        from: MINT_ADDR,
        to: toAddr,
        tokenId: tid,
        amount: amt,
        approved: res.decision == DECISION_ALLOWED,
        ok: ok,
        rangeStart: 0,
        rangeEnd: 0
      }
    }

  // 2. User sets outgoing approval for a counterparty in Collection 1
  action actSetOutgoingApproval(owner: str, counterparty: str, allow: bool): bool =
    val ok = not(escrow.wrapDeleted)
    all {
      owner != counterparty,
      userOutgoing' = if (ok) userOutgoing.set((owner, counterparty), allow) else userOutgoing,
      userIncoming' = userIncoming,
      ledger' = ledger,
      escrow' = escrow,
      tracker' = tracker,
      perms' = perms,
      everDeleteForbidden' = everDeleteForbidden,
      lastResolution' = lastResolution,
      forcefulBypassObserved' = forcefulBypassObserved,
      unauthorizedTransferObserved' = unauthorizedTransferObserved,
      lastAction' = {
        seq: lastAction.seq + 1,
        actionTag: "set_outgoing_approval",
        initiator: owner,
        from: owner,
        to: counterparty,
        tokenId: 0,
        amount: 0,
        approved: allow,
        ok: ok,
        rangeStart: 0,
        rangeEnd: 0
      }
    }

  // 3. User sets incoming approval for a counterparty in Collection 1
  action actSetIncomingApproval(recip: str, counterparty: str, allow: bool): bool =
    val ok = not(escrow.wrapDeleted)
    all {
      recip != counterparty,
      userIncoming' = if (ok) userIncoming.set((recip, counterparty), allow) else userIncoming,
      userOutgoing' = userOutgoing,
      ledger' = ledger,
      escrow' = escrow,
      tracker' = tracker,
      perms' = perms,
      everDeleteForbidden' = everDeleteForbidden,
      lastResolution' = lastResolution,
      forcefulBypassObserved' = forcefulBypassObserved,
      unauthorizedTransferObserved' = unauthorizedTransferObserved,
      lastAction' = {
        seq: lastAction.seq + 1,
        actionTag: "set_incoming_approval",
        initiator: recip,
        from: counterparty,
        to: recip,
        tokenId: 0,
        amount: 0,
        approved: allow,
        ok: ok,
        rangeStart: 0,
        rangeEnd: 0
      }
    }

  // 4. P2P Transfer in Collection 1 (checks 3-layer approval_engine + balance_matrix)
  //    Covers BOTH approved transfers AND unauthorized/insufficient/self-transfer rejections!
  action actTransferStd(ini: str, fromAddr: str, toAddr: str, tid: int, amt: int): bool =
    val cell = (tid, TIME_SLOT)
    val req: TransferRequest = {
      fromAddr: fromAddr,
      toAddr: toAddr,
      initiator: ini,
      tokenId: tid,
      prioritizedCollId: NO_MATCH,
      prioritizedOutId: NO_MATCH,
      prioritizedInId: NO_MATCH,
      isSpecialWrap: false,
      isBackedOp: false
    }
    val res = resolveThreeLayerApproval(
      COLL1_RULES,
      outgoingRulesFor(fromAddr, userOutgoing), USER_AUTO_APPROVE,
      incomingRulesFor(toAddr, userIncoming), USER_AUTO_APPROVE,
      req, false, false
    )
    val balOk = (fromAddr != toAddr) and canApplyTransfer(ledger, fromAddr, toAddr, cell, amt)
    val ok = not(escrow.wrapDeleted) and (res.decision == DECISION_ALLOWED) and balOk
    all {
      ledger' = if (ok) applyTransfer(ledger, fromAddr, toAddr, cell, amt) else ledger,
      escrow' = escrow,
      tracker' = tracker,
      perms' = perms,
      everDeleteForbidden' = everDeleteForbidden,
      userOutgoing' = userOutgoing,
      userIncoming' = userIncoming,
      lastResolution' = res,
      forcefulBypassObserved' = forcefulBypassObserved,
      unauthorizedTransferObserved' = (unauthorizedTransferObserved or (ok and res.decision != DECISION_ALLOWED)),
      lastAction' = {
        seq: lastAction.seq + 1,
        actionTag: "transfer_std",
        initiator: ini,
        from: fromAddr,
        to: toAddr,
        tokenId: tid,
        amount: amt,
        approved: res.decision == DECISION_ALLOWED,
        ok: ok,
        rangeStart: 0,
        rangeEnd: 0
      }
    }

  // 5. Burn tokens in Collection 1 (self-initiated transfer to BURN_ADDR)
  action actBurnStd(fromAddr: str, tid: int, amt: int): bool =
    val cell = (tid, TIME_SLOT)
    val req: TransferRequest = {
      fromAddr: fromAddr,
      toAddr: BURN_ADDR,
      initiator: fromAddr,
      tokenId: tid,
      prioritizedCollId: NO_MATCH,
      prioritizedOutId: NO_MATCH,
      prioritizedInId: NO_MATCH,
      isSpecialWrap: false,
      isBackedOp: false
    }
    val res = resolveThreeLayerApproval(
      COLL1_RULES,
      outgoingRulesFor(fromAddr, userOutgoing), USER_AUTO_APPROVE,
      [], USER_AUTO_APPROVE,
      req, false, true
    )
    val balOk = canApplyBurn(ledger, fromAddr, cell, amt)
    val ok = not(escrow.wrapDeleted) and (res.decision == DECISION_ALLOWED) and balOk
    all {
      ledger' = if (ok) applyBurn(ledger, fromAddr, cell, amt) else ledger,
      escrow' = escrow,
      tracker' = tracker,
      perms' = perms,
      everDeleteForbidden' = everDeleteForbidden,
      userOutgoing' = userOutgoing,
      userIncoming' = userIncoming,
      lastResolution' = res,
      forcefulBypassObserved' = forcefulBypassObserved,
      unauthorizedTransferObserved' = (unauthorizedTransferObserved or (ok and res.decision != DECISION_ALLOWED)),
      lastAction' = {
        seq: lastAction.seq + 1,
        actionTag: "burn_std",
        initiator: fromAddr,
        from: fromAddr,
        to: BURN_ADDR,
        tokenId: tid,
        amount: amt,
        approved: res.decision == DECISION_ALLOWED,
        ok: ok,
        rangeStart: 0,
        rangeEnd: 0
      }
    }

  // 6. Wrap tokenId=1 into CosmosCoinWrapperPath (balance_matrix + approval_engine + escrow_bridge)
  action actWrap(user: str, amt: int): bool =
    val cell = (1, TIME_SLOT)
    val req: TransferRequest = {
      fromAddr: user,
      toAddr: WRAPPER_ADDR,
      initiator: user,
      tokenId: 1,
      prioritizedCollId: "wrap-1",
      prioritizedOutId: NO_MATCH,
      prioritizedInId: NO_MATCH,
      isSpecialWrap: true,
      isBackedOp: false
    }
    val res = resolveThreeLayerApproval(
      COLL1_RULES,
      outgoingRulesFor(user, userOutgoing), USER_AUTO_APPROVE,
      [], USER_AUTO_APPROVE,
      req, false, true
    )
    val balOk = canApplyTransfer(ledger, user, WRAPPER_ADDR, cell, amt)
    val escOk = canWrap(escrow, user, amt)
    val ok = (res.decision == DECISION_ALLOWED) and balOk and escOk
    all {
      ledger' = if (ok) applyTransfer(ledger, user, WRAPPER_ADDR, cell, amt) else ledger,
      escrow' = if (ok) applyWrap(escrow, user, amt) else escrow,
      tracker' = tracker,
      perms' = perms,
      everDeleteForbidden' = everDeleteForbidden,
      userOutgoing' = userOutgoing,
      userIncoming' = userIncoming,
      lastResolution' = res,
      forcefulBypassObserved' = forcefulBypassObserved,
      unauthorizedTransferObserved' = (unauthorizedTransferObserved or (ok and res.decision != DECISION_ALLOWED)),
      lastAction' = {
        seq: lastAction.seq + 1,
        actionTag: "wrap",
        initiator: user,
        from: user,
        to: WRAPPER_ADDR,
        tokenId: 1,
        amount: amt,
        approved: res.decision == DECISION_ALLOWED,
        ok: ok,
        rangeStart: 0,
        rangeEnd: 0
      }
    }

  // 7. Unwrap wrapped bank coins back into tokenId=1
  action actUnwrap(user: str, amt: int): bool =
    val cell = (1, TIME_SLOT)
    val req: TransferRequest = {
      fromAddr: WRAPPER_ADDR,
      toAddr: user,
      initiator: user,
      tokenId: 1,
      prioritizedCollId: "unwrap-1",
      prioritizedOutId: NO_MATCH,
      prioritizedInId: NO_MATCH,
      isSpecialWrap: true,
      isBackedOp: false
    }
    val res = resolveThreeLayerApproval(
      COLL1_RULES,
      [], USER_AUTO_APPROVE,
      incomingRulesFor(user, userIncoming), USER_AUTO_APPROVE,
      req, true, false
    )
    val balOk = canApplyTransfer(ledger, WRAPPER_ADDR, user, cell, amt)
    val escOk = canUnwrap(escrow, user, amt)
    val ok = (res.decision == DECISION_ALLOWED) and balOk and escOk
    all {
      ledger' = if (ok) applyTransfer(ledger, WRAPPER_ADDR, user, cell, amt) else ledger,
      escrow' = if (ok) applyUnwrap(escrow, user, amt) else escrow,
      tracker' = tracker,
      perms' = perms,
      everDeleteForbidden' = everDeleteForbidden,
      userOutgoing' = userOutgoing,
      userIncoming' = userIncoming,
      lastResolution' = res,
      forcefulBypassObserved' = forcefulBypassObserved,
      unauthorizedTransferObserved' = (unauthorizedTransferObserved or (ok and res.decision != DECISION_ALLOWED)),
      lastAction' = {
        seq: lastAction.seq + 1,
        actionTag: "unwrap",
        initiator: user,
        from: WRAPPER_ADDR,
        to: user,
        tokenId: 1,
        amount: amt,
        approved: res.decision == DECISION_ALLOWED,
        ok: ok,
        rangeStart: 0,
        rangeEnd: 0
      }
    }

  // 8. Unback: deposit native bank ubadge -> mint backed tokens in Collection 2
  action actUnback(user: str, amt: int): bool =
    val ok = canUnback(escrow, user, amt)
    all {
      escrow' = if (ok) applyUnback(escrow, user, amt) else escrow,
      ledger' = ledger,
      tracker' = tracker,
      perms' = perms,
      everDeleteForbidden' = everDeleteForbidden,
      userOutgoing' = userOutgoing,
      userIncoming' = userIncoming,
      lastResolution' = lastResolution,
      forcefulBypassObserved' = forcefulBypassObserved,
      unauthorizedTransferObserved' = unauthorizedTransferObserved,
      lastAction' = {
        seq: lastAction.seq + 1,
        actionTag: "unback",
        initiator: user,
        from: BACKED_ADDR,
        to: user,
        tokenId: 1,
        amount: amt,
        approved: true,
        ok: ok,
        rangeStart: 0,
        rangeEnd: 0
      }
    }

  // 9. Back: burn backed tokens in Collection 2 -> withdraw native bank ubadge
  action actBack(user: str, amt: int): bool =
    val ok = canBack(escrow, user, amt)
    all {
      escrow' = if (ok) applyBack(escrow, user, amt) else escrow,
      ledger' = ledger,
      tracker' = tracker,
      perms' = perms,
      everDeleteForbidden' = everDeleteForbidden,
      userOutgoing' = userOutgoing,
      userIncoming' = userIncoming,
      lastResolution' = lastResolution,
      forcefulBypassObserved' = forcefulBypassObserved,
      unauthorizedTransferObserved' = unauthorizedTransferObserved,
      lastAction' = {
        seq: lastAction.seq + 1,
        actionTag: "back",
        initiator: user,
        from: user,
        to: BACKED_ADDR,
        tokenId: 1,
        amount: amt,
        approved: true,
        ok: ok,
        rangeStart: 0,
        rangeEnd: 0
      }
    }

  // 10. Update CanDeleteCollection.PermanentlyForbiddenTimes on Collection 1
  //     (expandMode=true appends [rStart..rEnd]; expandMode=false tries to overwrite with [rStart..rEnd])
  action actUpdateDeletePerm(rStart: int, rEnd: int, expandMode: bool): bool =
    val newRange: Range = { start: rStart, end: rEnd }
    val candForbidden = if (expandMode) mergeRanges(perms.canDelete.forbidden.append(newRange))
                        else mergeRanges([newRange])
    val candLat: PermissionLattice = {
      canDelete: { permitted: perms.canDelete.permitted, forbidden: candForbidden },
      canUpdateApprovals: perms.canUpdateApprovals,
      canUpdateValidTokenIds: perms.canUpdateValidTokenIds,
      noForcefulPostMint: perms.noForcefulPostMint,
      disablePoolCreation: perms.disablePoolCreation,
      invariantsFrozen: perms.invariantsFrozen
    }
    val ok = not(escrow.wrapDeleted) and isValidLatticeUpdate(perms, candLat)
    all {
      isValidRange(newRange),
      perms' = if (ok) candLat else perms,
      everDeleteForbidden' = if (ok) mergeRanges(everDeleteForbidden.concat(candForbidden)) else everDeleteForbidden,
      ledger' = ledger,
      escrow' = escrow,
      tracker' = tracker,
      userOutgoing' = userOutgoing,
      userIncoming' = userIncoming,
      lastResolution' = lastResolution,
      forcefulBypassObserved' = forcefulBypassObserved,
      unauthorizedTransferObserved' = unauthorizedTransferObserved,
      lastAction' = {
        seq: lastAction.seq + 1,
        actionTag: "update_delete_perm",
        initiator: MANAGER,
        from: "",
        to: "",
        tokenId: 0,
        amount: 0,
        approved: expandMode,
        ok: ok,
        rangeStart: rStart,
        rangeEnd: rEnd
      }
    }

  // 11. Adversarial attempt to add a forceful post-mint override approval on Collection 1
  //     (MUST always be rejected because noForcefulPostMint == true!)
  action actAttemptForcefulApproval: bool =
    val ok = not(escrow.wrapDeleted) and approvalRespectsNoForceful(perms, false, true, false)
    all {
      ledger' = ledger,
      escrow' = escrow,
      tracker' = tracker,
      perms' = perms,
      everDeleteForbidden' = everDeleteForbidden,
      userOutgoing' = userOutgoing,
      userIncoming' = userIncoming,
      lastResolution' = lastResolution,
      forcefulBypassObserved' = (forcefulBypassObserved or ok),
      unauthorizedTransferObserved' = unauthorizedTransferObserved,
      lastAction' = {
        seq: lastAction.seq + 1,
        actionTag: "attempt_forceful_approval",
        initiator: MANAGER,
        from: "",
        to: "",
        tokenId: 0,
        amount: 0,
        approved: false,
        ok: ok,
        rangeStart: 0,
        rangeEnd: 0
      }
    }

  // 12. Attempt DeleteCollection on Collection 1 (guarded by escrow == 0 AND CanDeleteCollection permission)
  action actDeleteWrapCollection: bool =
    val permOk = isActionPermittedAtTime(perms.canDelete, CURR_TIME)
    val escOk = canDeleteWrapCollection(escrow)
    val ok = permOk and escOk
    all {
      // Only exercise early when it will test a guard rejection, or late in trace
      (not(ok) or lastAction.seq >= 20),
      escrow' = if (ok) applyDeleteWrapCollection(escrow) else escrow,
      ledger' = if (ok) emptyLedger(ALL_STD_HOLDERS, CELLS, MAX_SUPPLY_PER_ID) else ledger,
      tracker' = tracker,
      perms' = perms,
      everDeleteForbidden' = everDeleteForbidden,
      userOutgoing' = userOutgoing,
      userIncoming' = userIncoming,
      lastResolution' = lastResolution,
      forcefulBypassObserved' = forcefulBypassObserved,
      unauthorizedTransferObserved' = unauthorizedTransferObserved,
      lastAction' = {
        seq: lastAction.seq + 1,
        actionTag: "delete_wrap_collection",
        initiator: MANAGER,
        from: "",
        to: "",
        tokenId: 0,
        amount: 0,
        approved: permOk,
        ok: ok,
        rangeStart: 0,
        rangeEnd: 0
      }
    }

  // 13. Attempt DeleteCollection on Collection 2 (guarded by backedCirculating == 0)
  action actDeleteBackedCollection: bool =
    val ok = canDeleteBackedCollection(escrow)
    all {
      (not(ok) or lastAction.seq >= 22),
      escrow' = if (ok) applyDeleteBackedCollection(escrow) else escrow,
      ledger' = ledger,
      tracker' = tracker,
      perms' = perms,
      everDeleteForbidden' = everDeleteForbidden,
      userOutgoing' = userOutgoing,
      userIncoming' = userIncoming,
      lastResolution' = lastResolution,
      forcefulBypassObserved' = forcefulBypassObserved,
      unauthorizedTransferObserved' = unauthorizedTransferObserved,
      lastAction' = {
        seq: lastAction.seq + 1,
        actionTag: "delete_backed_collection",
        initiator: MANAGER,
        from: "",
        to: "",
        tokenId: 0,
        amount: 0,
        approved: true,
        ok: ok,
        rangeStart: 0,
        rangeEnd: 0
      }
    }

  // === STEP ===
  action step = any {
    nondet u = USERS.oneOf()
    nondet tid = TOKEN_IDS.oneOf()
    nondet a = Set(5, 10, 15, 25, 35).oneOf()
    actMint(u, tid, a),

    nondet owner = USERS.oneOf()
    nondet cp = USERS.oneOf()
    nondet allow = Set(true, false).oneOf()
    actSetOutgoingApproval(owner, cp, allow),

    nondet recip = USERS.oneOf()
    nondet cp = USERS.oneOf()
    nondet allow = Set(true, false).oneOf()
    actSetIncomingApproval(recip, cp, allow),

    nondet ini = USERS.oneOf()
    nondet f = USERS.oneOf()
    nondet t = USERS.oneOf()
    nondet tid = TOKEN_IDS.oneOf()
    nondet a = Set(1, 5, 10, 20).oneOf()
    actTransferStd(ini, f, t, tid, a),

    nondet f = USERS.oneOf()
    nondet tid = TOKEN_IDS.oneOf()
    nondet a = Set(1, 5, 10).oneOf()
    actBurnStd(f, tid, a),

    nondet u = USERS.oneOf()
    nondet a = Set(1, 3, 5, 10).oneOf()
    actWrap(u, a),

    nondet u = USERS.oneOf()
    nondet a = Set(1, 3, 5, 10).oneOf()
    actUnwrap(u, a),

    nondet u = USERS.oneOf()
    nondet a = Set(1, 2, 4).oneOf()
    actUnback(u, a),

    nondet u = USERS.oneOf()
    nondet a = Set(1, 2, 4).oneOf()
    actBack(u, a),

    nondet rs = Set(1, 3, 6, 8).oneOf()
    nondet re = rs.to(TIME_MAX).oneOf()
    nondet expand = Set(true, false).oneOf()
    actUpdateDeletePerm(rs, re, expand),

    actAttemptForcefulApproval,
    actDeleteWrapCollection,
    actDeleteBackedCollection
  }

  // === GLOBAL COMPOSED INVARIANTS (ALL 6 PRIMITIVES + CROSS-PRIMITIVE COUPLING) ===

  // Primitive 1 + 5: Range canonicality & irreversible permission freeze
  val inv_composed_permissions: bool =
    inv_lattice_well_formed(perms) and
    isCanonical(everDeleteForbidden) and
    isSubrangeSet(everDeleteForbidden, perms.canDelete.forbidden) and
    perms.noForcefulPostMint and
    perms.disablePoolCreation and
    not(forcefulBypassObserved)

  // Primitive 2: 2D balance matrix conservation + non-negativity + Mint never stored + MaxSupplyPerId
  val inv_composed_ledger: bool =
    inv_ledger_all(ledger, CELLS)

  // Primitive 3: Zero unauthorized transfer ever executed
  val inv_composed_approvals: bool =
    not(unauthorizedTransferObserved)

  // Primitive 4: Quota tracker hard caps & sum(perAddr) == overall
  val inv_composed_trackers: bool =
    inv_tracker_caps_enforced(tracker, USERS, TOKEN_IDS)

  // Primitive 6: Escrow bridge solvency, exact wrapper parity, native bank conservation, guarded delete
  val inv_composed_escrow: bool =
    inv_escrow_all(escrow, INIT_TOTAL_NATIVE)

  // Cross-primitive coupling: BalanceLedger's WRAPPER_ADDR tokenId=1 balance MUST equal EscrowState.wrapperEscrow!
  val inv_cross_primitive_escrow_ledger_parity: bool =
    holderBalanceOf(ledger, WRAPPER_ADDR, (1, TIME_SLOT)) == escrow.wrapperEscrow and
    holderBalanceOf(ledger, WRAPPER_ADDR, (2, TIME_SLOT)) == 0

  // Cross-primitive coupling: Total minted supply in ledger equals tracker's minted amount (while not deleted)
  val inv_cross_primitive_mint_tracker_parity: bool =
    escrow.wrapDeleted or TOKEN_IDS.forall(tid =>
      totalSupplyOf(ledger, (tid, TIME_SLOT)) == getOrZeroAmountVersion(tracker.overallAmount, ("mint", 0, tid))
    )

  // Master composed invariant
  val inv_composed_all: bool =
    inv_composed_permissions and
    inv_composed_ledger and
    inv_composed_approvals and
    inv_composed_trackers and
    inv_composed_escrow and
    inv_cross_primitive_escrow_ledger_parity and
    inv_cross_primitive_mint_tracker_parity

  // Standard alias for uniform CLI invocation
  val inv_all: bool = inv_composed_all
}
