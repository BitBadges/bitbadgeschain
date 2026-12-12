// Composable Quint Primitive 4: Quota Tracker & Replay-Protection Ledger
//
// Models x/tokenization's approval trackers & replay protections:
//   - `MaxNumTransfers` (overall + per-address)
//   - `MaxTransferAmounts` / `ApprovalAmounts` (overall + per-address, per tokenId)
//   - Approval version bumping on edit/re-create (`IncrementApprovalVersion`)
//   - `PurgeApprovals` retiring active versions
//   - Merkle / challenge `usedLeaves` single-use consumption
//
// Exports:
//   - `tracker_ledger_core`: pure functional tracker state, quota checks, and invariants.
//   - `tracker_ledger`: standalone state machine proving monotonic consumption within
//     a version, hard cap enforcement, and zero replay after version bump / purge / leaf use.

module tracker_ledger_core {
  // === TYPES ===
  type VersionKey = (str, int)                 // (approvalId, version)
  type AddrVersionKey = (str, int, str)        // (approvalId, version, actor)
  type AmountVersionKey = (str, int, int)      // (approvalId, version, tokenId)
  type AddrAmountKey = (str, int, str, int)    // (approvalId, version, actor, tokenId)
  type LeafKey = (str, int, int)               // (approvalId, version, leafId)

  type QuotaConfig = {
    approvalId: str,
    version: int,
    active: bool,
    maxNumOverall: int,
    maxNumPerAddr: int,
    maxAmtOverallPerId: int,
    maxAmtPerAddrPerId: int
  }

  type TrackerLedger = {
    configs: str -> QuotaConfig,
    overallCount: VersionKey -> int,
    perAddrCount: AddrVersionKey -> int,
    overallAmount: AmountVersionKey -> int,
    perAddrAmount: AddrAmountKey -> int,
    usedLeaves: Set[LeafKey],
    retiredVersions: Set[VersionKey]
  }

  // === PURE HELPERS ===

  pure def getOrZeroVersion(m: VersionKey -> int, k: VersionKey): int =
    if (k.in(m.keys())) m.get(k) else 0

  pure def getOrZeroAddrVersion(m: AddrVersionKey -> int, k: AddrVersionKey): int =
    if (k.in(m.keys())) m.get(k) else 0

  pure def getOrZeroAmountVersion(m: AmountVersionKey -> int, k: AmountVersionKey): int =
    if (k.in(m.keys())) m.get(k) else 0

  pure def getOrZeroAddrAmount(m: AddrAmountKey -> int, k: AddrAmountKey): int =
    if (k.in(m.keys())) m.get(k) else 0

  pure def initTrackerLedger(initialConfigs: str -> QuotaConfig): TrackerLedger = {
    configs: initialConfigs,
    overallCount: Map(),
    perAddrCount: Map(),
    overallAmount: Map(),
    perAddrAmount: Map(),
    usedLeaves: Set(),
    retiredVersions: Set()
  }

  // Check if a transfer consuming `(approvalId, expectedVersion, actor, tokenId, amount, leafId)` is permitted
  pure def canConsumeQuota(
    tl: TrackerLedger,
    approvalId: str,
    expectedVersion: int,
    actor: str,
    tokenId: int,
    amount: int,
    leafId: int,
    requireLeaf: bool
  ): bool =
    if (not(approvalId.in(tl.configs.keys())) or amount <= 0) {
      false
    } else {
      val cfg = tl.configs.get(approvalId)
      val vk = (approvalId, expectedVersion)
      val avk = (approvalId, expectedVersion, actor)
      val amtk = (approvalId, expectedVersion, tokenId)
      val aamtk = (approvalId, expectedVersion, actor, tokenId)
      val lk = (approvalId, expectedVersion, leafId)

      val currOverallNum = getOrZeroVersion(tl.overallCount, vk)
      val currAddrNum = getOrZeroAddrVersion(tl.perAddrCount, avk)
      val currOverallAmt = getOrZeroAmountVersion(tl.overallAmount, amtk)
      val currAddrAmt = getOrZeroAddrAmount(tl.perAddrAmount, aamtk)

      cfg.active and
      cfg.version == expectedVersion and
      not(vk.in(tl.retiredVersions)) and
      (cfg.maxNumOverall == 0 or currOverallNum + 1 <= cfg.maxNumOverall) and
      (cfg.maxNumPerAddr == 0 or currAddrNum + 1 <= cfg.maxNumPerAddr) and
      (cfg.maxAmtOverallPerId == 0 or currOverallAmt + amount <= cfg.maxAmtOverallPerId) and
      (cfg.maxAmtPerAddrPerId == 0 or currAddrAmt + amount <= cfg.maxAmtPerAddrPerId) and
      (not(requireLeaf) or not(lk.in(tl.usedLeaves)))
    }

  pure def consumeQuota(
    tl: TrackerLedger,
    approvalId: str,
    actor: str,
    tokenId: int,
    amount: int,
    leafId: int,
    requireLeaf: bool
  ): TrackerLedger =
    val cfg = tl.configs.get(approvalId)
    val v = cfg.version
    val vk = (approvalId, v)
    val avk = (approvalId, v, actor)
    val amtk = (approvalId, v, tokenId)
    val aamtk = (approvalId, v, actor, tokenId)
    val lk = (approvalId, v, leafId)
    {
      configs: tl.configs,
      overallCount: tl.overallCount.put(vk, getOrZeroVersion(tl.overallCount, vk) + 1),
      perAddrCount: tl.perAddrCount.put(avk, getOrZeroAddrVersion(tl.perAddrCount, avk) + 1),
      overallAmount: tl.overallAmount.put(amtk, getOrZeroAmountVersion(tl.overallAmount, amtk) + amount),
      perAddrAmount: tl.perAddrAmount.put(aamtk, getOrZeroAddrAmount(tl.perAddrAmount, aamtk) + amount),
      usedLeaves: if (requireLeaf) tl.usedLeaves.union(Set(lk)) else tl.usedLeaves,
      retiredVersions: tl.retiredVersions
    }

  // Edit approval -> retires old version and bumps version counter monotonically
  pure def bumpApprovalVersion(tl: TrackerLedger, approvalId: str): TrackerLedger =
    val cfg = tl.configs.get(approvalId)
    val oldVk = (approvalId, cfg.version)
    val nextCfg = {
      approvalId: cfg.approvalId,
      version: cfg.version + 1,
      active: true,
      maxNumOverall: cfg.maxNumOverall,
      maxNumPerAddr: cfg.maxNumPerAddr,
      maxAmtOverallPerId: cfg.maxAmtOverallPerId,
      maxAmtPerAddrPerId: cfg.maxAmtPerAddrPerId
    }
    {
      configs: tl.configs.set(approvalId, nextCfg),
      overallCount: tl.overallCount,
      perAddrCount: tl.perAddrCount,
      overallAmount: tl.overallAmount,
      perAddrAmount: tl.perAddrAmount,
      usedLeaves: tl.usedLeaves,
      retiredVersions: tl.retiredVersions.union(Set(oldVk))
    }

  // Purge approval -> deactivates and retires current version
  pure def purgeApprovalVersion(tl: TrackerLedger, approvalId: str): TrackerLedger =
    val cfg = tl.configs.get(approvalId)
    val oldVk = (approvalId, cfg.version)
    val nextCfg = {
      approvalId: cfg.approvalId,
      version: cfg.version,
      active: false,
      maxNumOverall: cfg.maxNumOverall,
      maxNumPerAddr: cfg.maxNumPerAddr,
      maxAmtOverallPerId: cfg.maxAmtOverallPerId,
      maxAmtPerAddrPerId: cfg.maxAmtPerAddrPerId
    }
    {
      configs: tl.configs.set(approvalId, nextCfg),
      overallCount: tl.overallCount,
      perAddrCount: tl.perAddrCount,
      overallAmount: tl.overallAmount,
      perAddrAmount: tl.perAddrAmount,
      usedLeaves: tl.usedLeaves,
      retiredVersions: tl.retiredVersions.union(Set(oldVk))
    }

  // === PURE INVARIANT PREDICATES ===

  pure def inv_tracker_caps_enforced(
    tl: TrackerLedger,
    actors: Set[str],
    tokenIds: Set[int]
  ): bool =
    tl.configs.keys().forall(aid =>
      val cfg = tl.configs.get(aid)
      val vk = (aid, cfg.version)
      val oc = getOrZeroVersion(tl.overallCount, vk)
      val sumAddrC = actors.fold(0, (acc, a) => acc + getOrZeroAddrVersion(tl.perAddrCount, (aid, cfg.version, a)))
      oc >= 0 and
      oc == sumAddrC and
      (cfg.maxNumOverall == 0 or oc <= cfg.maxNumOverall) and
      actors.forall(a =>
        val ac = getOrZeroAddrVersion(tl.perAddrCount, (aid, cfg.version, a))
        ac >= 0 and (cfg.maxNumPerAddr == 0 or ac <= cfg.maxNumPerAddr)
      ) and
      tokenIds.forall(tid =>
        val oa = getOrZeroAmountVersion(tl.overallAmount, (aid, cfg.version, tid))
        val sumAddrA = actors.fold(0, (acc, a) => acc + getOrZeroAddrAmount(tl.perAddrAmount, (aid, cfg.version, a, tid)))
        oa >= 0 and
        oa == sumAddrA and
        (cfg.maxAmtOverallPerId == 0 or oa <= cfg.maxAmtOverallPerId) and
        actors.forall(a =>
          val aa = getOrZeroAddrAmount(tl.perAddrAmount, (aid, cfg.version, a, tid))
          aa >= 0 and (cfg.maxAmtPerAddrPerId == 0 or aa <= cfg.maxAmtPerAddrPerId)
        )
      )
    )
}

module tracker_ledger {
  import tracker_ledger_core.*

  pure val ACTORS = Set("alice", "bob", "carol")
  pure val TOKEN_IDS = Set(1, 2)
  pure val LEAVES = Set(1, 2, 3, 4)
  pure val AID = "mint"

  // === STATE ===
  var tl: TrackerLedger
  var prevOverallCount: VersionKey -> int
  var prevOverallAmount: AmountVersionKey -> int
  var replayViolation: bool
  var leafReplayViolation: bool

  // === INITIALIZATION ===
  action init =
    val initCfg: QuotaConfig = {
      approvalId: AID,
      version: 0,
      active: true,
      maxNumOverall: 6,
      maxNumPerAddr: 3,
      maxAmtOverallPerId: 40,
      maxAmtPerAddrPerId: 25
    }
    all {
      tl' = initTrackerLedger(Map(AID -> initCfg)),
      prevOverallCount' = Map(),
      prevOverallAmount' = Map(),
      replayViolation' = false,
      leafReplayViolation' = false
    }

  // === ACTIONS ===

  // Attempt to consume quota using a claimed version and Merkle leaf
  action tryUseQuota(actor: str, claimedVersion: int, tid: int, amt: int, leafId: int): bool =
    val allowed = canConsumeQuota(tl, AID, claimedVersion, actor, tid, amt, leafId, true)
    val lk = (AID, claimedVersion, leafId)
    val vk = (AID, claimedVersion)
    if (allowed) {
      all {
        prevOverallCount' = tl.overallCount,
        prevOverallAmount' = tl.overallAmount,
        tl' = consumeQuota(tl, AID, actor, tid, amt, leafId, true),
        replayViolation' = (replayViolation or vk.in(tl.retiredVersions)),
        leafReplayViolation' = (leafReplayViolation or lk.in(tl.usedLeaves))
      }
    } else {
      all {
        tl' = tl,
        prevOverallCount' = tl.overallCount,
        prevOverallAmount' = tl.overallAmount,
        replayViolation' = replayViolation,
        leafReplayViolation' = leafReplayViolation
      }
    }

  action bumpVersionAction: bool = all {
    tl.configs.get(AID).version < 4,
    prevOverallCount' = tl.overallCount,
    prevOverallAmount' = tl.overallAmount,
    tl' = bumpApprovalVersion(tl, AID),
    replayViolation' = replayViolation,
    leafReplayViolation' = leafReplayViolation
  }

  action purgeAction: bool = all {
    tl.configs.get(AID).active,
    prevOverallCount' = tl.overallCount,
    prevOverallAmount' = tl.overallAmount,
    tl' = purgeApprovalVersion(tl, AID),
    replayViolation' = replayViolation,
    leafReplayViolation' = leafReplayViolation
  }

  // === STEP ===
  action step = any {
    nondet a = ACTORS.oneOf()
    nondet v = 0.to(4).oneOf()
    nondet tid = TOKEN_IDS.oneOf()
    nondet amt = 1.to(20).oneOf()
    nondet leaf = LEAVES.oneOf()
    tryUseQuota(a, v, tid, amt, leaf),

    bumpVersionAction,
    purgeAction
  }

  // === INVARIANTS ===

  // 1. Hard caps and overall == sum(perAddr) hold at all times
  val inv_hard_caps: bool =
    inv_tracker_caps_enforced(tl, ACTORS, TOKEN_IDS)

  // 2. Monotonic consumption within every version (counters & amounts never decrease)
  val inv_monotonic_within_version: bool =
    prevOverallCount.keys().forall(vk =>
      getOrZeroVersion(tl.overallCount, vk) >= prevOverallCount.get(vk)
    ) and
    prevOverallAmount.keys().forall(amtk =>
      getOrZeroAmountVersion(tl.overallAmount, amtk) >= prevOverallAmount.get(amtk)
    )

  // 3. Zero replay after version bump or purge
  val inv_zero_version_or_purge_replay: bool =
    not(replayViolation)

  // 4. Zero Merkle/challenge leaf replay
  val inv_zero_leaf_replay: bool =
    not(leafReplayViolation)

  val inv_all: bool =
    inv_hard_caps and
    inv_monotonic_within_version and
    inv_zero_version_or_purge_replay and
    inv_zero_leaf_replay
}
