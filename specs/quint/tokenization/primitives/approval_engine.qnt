// Composable Quint Primitive 3: Three-Layer Approval Resolution Engine
//
// Models x/tokenization/keeper/approved_transfers.go & transfers.go:
//   - Collection layer -> User Outgoing layer -> User Incoming layer
//   - `overrideFromOutgoing`, `overrideToIncoming`, `mustPrioritize`,
//     `allowSpecialWrapping`, `allowBackedMinting`
//   - `autoApproveSelfInitiatedOutgoing`, `autoApproveSelfInitiatedIncoming`,
//     `autoApproveAllIncoming`
//   - Explicit initiator / from / to list membership & deterministic first-match priority
//
// Exports:
//   - `approval_engine_core`: pure functional approval resolution types & evaluator.
//   - `approval_engine`: standalone state machine proving no unauthorized transfer
//     ever resolves to ALLOWED, priority-order determinism, explicit deny preservation
//     unless override flag is set, and special-transfer/mustPrioritize enforcement.

module approval_engine_core {
  // === TYPES ===
  type AddrList = Set[str]
  type LayerDecision = str // "ALLOWED" | "DENIED"

  type CollectionApprovalRule = {
    id: str,
    fromList: AddrList,
    toList: AddrList,
    initList: AddrList,
    tokenIds: Set[int],
    overrideFromOutgoing: bool,
    overrideToIncoming: bool,
    mustPrioritize: bool,
    allowSpecialWrapping: bool,
    allowBackedMinting: bool
  }

  type UserApprovalRule = {
    id: str,
    counterpartyList: AddrList,
    initList: AddrList,
    tokenIds: Set[int],
    mustPrioritize: bool
  }

  type UserAutoApprove = {
    selfInitiatedOutgoing: bool,
    selfInitiatedIncoming: bool,
    allIncoming: bool
  }

  type TransferRequest = {
    fromAddr: str,
    toAddr: str,
    initiator: str,
    tokenId: int,
    prioritizedCollId: str,
    prioritizedOutId: str,
    prioritizedInId: str,
    isSpecialWrap: bool,
    isBackedOp: bool
  }

  type ApprovalResolution = {
    decision: LayerDecision,
    matchedCollId: str,
    usedOutgoingOverride: bool,
    usedIncomingOverride: bool,
    outgoingSatisfied: bool,
    incomingSatisfied: bool,
    outgoingExplicitRule: bool,
    incomingExplicitRule: bool,
    outgoingAutoApproved: bool,
    incomingAutoApproved: bool
  }

  // === CONSTANTS ===
  pure val DECISION_ALLOWED = "ALLOWED"
  pure val DECISION_DENIED = "DENIED"
  pure val NO_MATCH = ""

  // === PURE MATCHERS ===

  pure def collectionRuleMatches(rule: CollectionApprovalRule, req: TransferRequest): bool =
    req.fromAddr.in(rule.fromList) and
    req.toAddr.in(rule.toList) and
    req.initiator.in(rule.initList) and
    req.tokenId.in(rule.tokenIds) and
    (not(rule.mustPrioritize) or req.prioritizedCollId == rule.id) and
    (not(req.isSpecialWrap) or (rule.allowSpecialWrapping and req.prioritizedCollId == rule.id)) and
    (not(req.isBackedOp) or (rule.allowBackedMinting and req.prioritizedCollId == rule.id))

  // Deterministic first-match scan over ordered collection rules
  pure def findFirstCollectionMatch(
    rules: List[CollectionApprovalRule],
    req: TransferRequest
  ): { found: bool, matched: CollectionApprovalRule } =
    val dummy: CollectionApprovalRule = {
      id: NO_MATCH,
      fromList: Set(),
      toList: Set(),
      initList: Set(),
      tokenIds: Set(),
      overrideFromOutgoing: false,
      overrideToIncoming: false,
      mustPrioritize: false,
      allowSpecialWrapping: false,
      allowBackedMinting: false
    }
    rules.foldl({ found: false, matched: dummy }, (acc, rule) =>
      if (acc.found) acc
      else if (collectionRuleMatches(rule, req)) { found: true, matched: rule }
      else acc
    )

  pure def userRuleMatches(
    rule: UserApprovalRule,
    counterparty: str,
    initiator: str,
    tokenId: int,
    prioritizedId: str
  ): bool =
    counterparty.in(rule.counterpartyList) and
    initiator.in(rule.initList) and
    tokenId.in(rule.tokenIds) and
    (not(rule.mustPrioritize) or prioritizedId == rule.id)

  pure def findFirstUserMatch(
    rules: List[UserApprovalRule],
    counterparty: str,
    initiator: str,
    tokenId: int,
    prioritizedId: str
  ): bool =
    rules.foldl(false, (acc, rule) =>
      acc or userRuleMatches(rule, counterparty, initiator, tokenId, prioritizedId)
    )

  // === PURE 3-LAYER RESOLUTION (Collection -> Outgoing -> Incoming) ===
  //
  // `skipOutgoingForSpecial` models Mint / wrapper-unwrap / backed-unback where the
  // protocol generates a one-time outgoing approval or skips Mint balance checks.
  // `skipIncomingForSpecial` models wrapper-wrap / backed-back where the protocol
  // escrow address accepts incoming transfers.
  pure def resolveThreeLayerApproval(
    collRules: List[CollectionApprovalRule],
    fromOutRules: List[UserApprovalRule],
    fromAuto: UserAutoApprove,
    toInRules: List[UserApprovalRule],
    toAuto: UserAutoApprove,
    req: TransferRequest,
    skipOutgoingForSpecial: bool,
    skipIncomingForSpecial: bool
  ): ApprovalResolution =
    val collRes = findFirstCollectionMatch(collRules, req)
    if (not(collRes.found)) {
      {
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
    } else {
      val rule = collRes.matched

      val outOverride = rule.overrideFromOutgoing
      val outAuto = skipOutgoingForSpecial or (req.fromAddr == req.initiator and fromAuto.selfInitiatedOutgoing)
      val outExplicit = findFirstUserMatch(fromOutRules, req.toAddr, req.initiator, req.tokenId, req.prioritizedOutId)
      val outOk = outOverride or outAuto or outExplicit

      val inOverride = rule.overrideToIncoming
      val inAuto = skipIncomingForSpecial or toAuto.allIncoming or (req.toAddr == req.initiator and toAuto.selfInitiatedIncoming)
      val inExplicit = findFirstUserMatch(toInRules, req.fromAddr, req.initiator, req.tokenId, req.prioritizedInId)
      val inOk = inOverride or inAuto or inExplicit

      {
        decision: if (outOk and inOk) DECISION_ALLOWED else DECISION_DENIED,
        matchedCollId: rule.id,
        usedOutgoingOverride: outOverride,
        usedIncomingOverride: inOverride,
        outgoingSatisfied: outOk,
        incomingSatisfied: inOk,
        outgoingExplicitRule: outExplicit,
        incomingExplicitRule: inExplicit,
        outgoingAutoApproved: outAuto,
        incomingAutoApproved: inAuto
      }
    }

  // Pure invariant predicate: ALLOWED implies all 3 layers legitimately passed
  pure def inv_resolution_sound(
    collRules: List[CollectionApprovalRule],
    fromOutRules: List[UserApprovalRule],
    fromAuto: UserAutoApprove,
    toInRules: List[UserApprovalRule],
    toAuto: UserAutoApprove,
    req: TransferRequest,
    skipOut: bool,
    skipIn: bool,
    res: ApprovalResolution
  ): bool =
    val recomputed = resolveThreeLayerApproval(
      collRules, fromOutRules, fromAuto, toInRules, toAuto, req, skipOut, skipIn
    )
    // Determinism
    (res == recomputed) and
    // Soundness: ALLOWED => collection matched AND outgoing satisfied AND incoming satisfied
    ((res.decision == DECISION_ALLOWED) implies (
      res.matchedCollId != NO_MATCH and
      res.outgoingSatisfied and
      res.incomingSatisfied and
      (res.usedOutgoingOverride or res.outgoingAutoApproved or res.outgoingExplicitRule) and
      (res.usedIncomingOverride or res.incomingAutoApproved or res.incomingExplicitRule)
    )) and
    // Explicit deny preservation: if no override and no auto-approve and no explicit user rule, MUST be DENIED
    ((not(res.usedOutgoingOverride) and not(res.outgoingAutoApproved) and not(res.outgoingExplicitRule))
      implies res.decision == DECISION_DENIED) and
    ((not(res.usedIncomingOverride) and not(res.incomingAutoApproved) and not(res.incomingExplicitRule))
      implies res.decision == DECISION_DENIED)
}

module approval_engine {
  import approval_engine_core.*

  pure val USERS = Set("alice", "bob", "carol")
  pure val TOKEN_IDS = Set(1, 2)

  // === STATE ===
  var collRules: List[CollectionApprovalRule]
  var outRules: str -> List[UserApprovalRule]
  var inRules: str -> List[UserApprovalRule]
  var autoApprove: str -> UserAutoApprove
  var lastReq: TransferRequest
  var lastRes: ApprovalResolution

  pure val DEFAULT_AUTO: UserAutoApprove = {
    selfInitiatedOutgoing: false,
    selfInitiatedIncoming: false,
    allIncoming: false
  }

  pure val INIT_REQ: TransferRequest = {
    fromAddr: "alice",
    toAddr: "bob",
    initiator: "alice",
    tokenId: 1,
    prioritizedCollId: NO_MATCH,
    prioritizedOutId: NO_MATCH,
    prioritizedInId: NO_MATCH,
    isSpecialWrap: false,
    isBackedOp: false
  }

  // === INITIALIZATION ===
  action init = all {
    collRules' = [
      {
        id: "p2p-normal",
        fromList: USERS,
        toList: USERS,
        initList: USERS,
        tokenIds: TOKEN_IDS,
        overrideFromOutgoing: false,
        overrideToIncoming: false,
        mustPrioritize: false,
        allowSpecialWrapping: false,
        allowBackedMinting: false
      },
      {
        id: "p2p-priority-override",
        fromList: USERS,
        toList: USERS,
        initList: Set("alice"),
        tokenIds: Set(1),
        overrideFromOutgoing: true,
        overrideToIncoming: false,
        mustPrioritize: true,
        allowSpecialWrapping: false,
        allowBackedMinting: false
      },
      {
        id: "wrap-only",
        fromList: USERS,
        toList: USERS,
        initList: USERS,
        tokenIds: Set(1),
        overrideFromOutgoing: false,
        overrideToIncoming: true,
        mustPrioritize: true,
        allowSpecialWrapping: true,
        allowBackedMinting: false
      }
    ],
    outRules' = USERS.mapBy(_ => []),
    inRules' = USERS.mapBy(_ => []),
    autoApprove' = USERS.mapBy(_ => DEFAULT_AUTO),
    lastReq' = INIT_REQ,
    lastRes' = resolveThreeLayerApproval(
      [
        {
          id: "p2p-normal",
          fromList: USERS,
          toList: USERS,
          initList: USERS,
          tokenIds: TOKEN_IDS,
          overrideFromOutgoing: false,
          overrideToIncoming: false,
          mustPrioritize: false,
          allowSpecialWrapping: false,
          allowBackedMinting: false
        }
      ],
      [],
      DEFAULT_AUTO,
      [],
      DEFAULT_AUTO,
      INIT_REQ,
      false,
      false
    )
  }

  // === ACTIONS ===

  action setUserOutgoing(owner: str, counterparty: str, allow: bool, mustPrio: bool): bool =
    val nextList = if (allow) [
      {
        id: "out-1",
        counterpartyList: Set(counterparty),
        initList: USERS,
        tokenIds: TOKEN_IDS,
        mustPrioritize: mustPrio
      }
    ] else []
    val nextOut = outRules.set(owner, nextList)
    val nextRes = resolveThreeLayerApproval(
      collRules,
      nextOut.get(lastReq.fromAddr),
      autoApprove.get(lastReq.fromAddr),
      inRules.get(lastReq.toAddr),
      autoApprove.get(lastReq.toAddr),
      lastReq,
      false,
      false
    )
    all {
      outRules' = nextOut,
      lastRes' = nextRes,
      collRules' = collRules,
      inRules' = inRules,
      autoApprove' = autoApprove,
      lastReq' = lastReq
    }

  action setUserIncoming(recip: str, counterparty: str, allow: bool, mustPrio: bool): bool =
    val nextList = if (allow) [
      {
        id: "in-1",
        counterpartyList: Set(counterparty),
        initList: USERS,
        tokenIds: TOKEN_IDS,
        mustPrioritize: mustPrio
      }
    ] else []
    val nextIn = inRules.set(recip, nextList)
    val nextRes = resolveThreeLayerApproval(
      collRules,
      outRules.get(lastReq.fromAddr),
      autoApprove.get(lastReq.fromAddr),
      nextIn.get(lastReq.toAddr),
      autoApprove.get(lastReq.toAddr),
      lastReq,
      false,
      false
    )
    all {
      inRules' = nextIn,
      lastRes' = nextRes,
      collRules' = collRules,
      outRules' = outRules,
      autoApprove' = autoApprove,
      lastReq' = lastReq
    }

  action setAutoApproveFlags(u: str, selfOut: bool, selfIn: bool, allIn: bool): bool =
    val nextAuto = autoApprove.set(u, {
      selfInitiatedOutgoing: selfOut,
      selfInitiatedIncoming: selfIn,
      allIncoming: allIn
    })
    val nextRes = resolveThreeLayerApproval(
      collRules,
      outRules.get(lastReq.fromAddr),
      nextAuto.get(lastReq.fromAddr),
      inRules.get(lastReq.toAddr),
      nextAuto.get(lastReq.toAddr),
      lastReq,
      false,
      false
    )
    all {
      autoApprove' = nextAuto,
      lastRes' = nextRes,
      collRules' = collRules,
      outRules' = outRules,
      inRules' = inRules,
      lastReq' = lastReq
    }

  action evaluateRequest(req: TransferRequest): bool =
    val res = resolveThreeLayerApproval(
      collRules,
      outRules.get(req.fromAddr),
      autoApprove.get(req.fromAddr),
      inRules.get(req.toAddr),
      autoApprove.get(req.toAddr),
      req,
      false,
      false
    )
    all {
      lastReq' = req,
      lastRes' = res,
      collRules' = collRules,
      outRules' = outRules,
      inRules' = inRules,
      autoApprove' = autoApprove
    }

  // === STEP ===
  action step = any {
    nondet owner = USERS.oneOf()
    nondet cp = USERS.oneOf()
    nondet allow = Set(true, false).oneOf()
    nondet mp = Set(true, false).oneOf()
    setUserOutgoing(owner, cp, allow, mp),

    nondet recip = USERS.oneOf()
    nondet cp = USERS.oneOf()
    nondet allow = Set(true, false).oneOf()
    nondet mp = Set(true, false).oneOf()
    setUserIncoming(recip, cp, allow, mp),

    nondet u = USERS.oneOf()
    nondet sOut = Set(true, false).oneOf()
    nondet sIn = Set(true, false).oneOf()
    nondet aIn = Set(true, false).oneOf()
    setAutoApproveFlags(u, sOut, sIn, aIn),

    nondet f = USERS.oneOf()
    nondet t = USERS.oneOf()
    nondet ini = USERS.oneOf()
    nondet tid = TOKEN_IDS.oneOf()
    nondet pColl = Set(NO_MATCH, "p2p-normal", "p2p-priority-override", "wrap-only").oneOf()
    nondet pOut = Set(NO_MATCH, "out-1").oneOf()
    nondet pIn = Set(NO_MATCH, "in-1").oneOf()
    nondet isWrap = Set(true, false).oneOf()
    evaluateRequest({
      fromAddr: f,
      toAddr: t,
      initiator: ini,
      tokenId: tid,
      prioritizedCollId: pColl,
      prioritizedOutId: pOut,
      prioritizedInId: pIn,
      isSpecialWrap: isWrap,
      isBackedOp: false
    })
  }

  // === INVARIANTS ===

  // 1. Core 3-layer soundness, determinism, and explicit-deny preservation
  val inv_three_layer_soundness: bool =
    inv_resolution_sound(
      collRules,
      outRules.get(lastReq.fromAddr),
      autoApprove.get(lastReq.fromAddr),
      inRules.get(lastReq.toAddr),
      autoApprove.get(lastReq.toAddr),
      lastReq,
      false,
      false,
      lastRes
    )

  // 2. Special wrapping never matches a non-wrapping approval and always requires prioritization
  val inv_special_wrap_strict: bool =
    (lastReq.isSpecialWrap and lastRes.decision == DECISION_ALLOWED) implies
      (lastRes.matchedCollId == "wrap-only" and lastReq.prioritizedCollId == "wrap-only")

  // 3. First-match determinism: if p2p-normal matches (non-wrap), p2p-priority-override is never selected
  val inv_priority_order_deterministic: bool =
    (not(lastReq.isSpecialWrap) and not(lastReq.isBackedOp) and lastRes.decision == DECISION_ALLOWED) implies
      (lastRes.matchedCollId == "p2p-normal")

  val inv_all: bool =
    inv_three_layer_soundness and
    inv_special_wrap_strict and
    inv_priority_order_deterministic
}
