// Quint formal specification for BitBadges x/ibc-rate-limit accounting
//
// Models channel inflow/outflow tracking, per-address outflow caps, pending send/recv
// window binding, replay-safe ack/timeout refunds, and epoch window rollovers.
//
// Invariants verified:
//   1. nonNegativeFlows: inflow >= 0, outflow >= 0, every addrOutflow >= 0
//   2. capsRespected: outflow <= capOutflow, outflow - inflow <= capNetOutflow,
//                     every addrOutflow <= capAddrOutflow
//   3. noDoubleRefund: refunded sequences never decrement outflow more than once
//   4. pendingConsistent: finalized sequences are never still in pending sets, and
//                         same-epoch pending outbound volume never exceeds tracked outflow
module rate_limit_accounting {
  // === TYPES ===
  type Address = str
  type PendingSend = { sender: Address, amount: int, epoch: int }
  type PendingRecv = { recipient: Address, amount: int, epoch: int }

  // === CONSTANTS ===
  pure val ADDRESSES = Set("alice", "bob", "carol")
  pure val INIT_CAP_OUTFLOW = 1000
  pure val INIT_CAP_NET_OUTFLOW = 600
  pure val INIT_CAP_ADDR_OUTFLOW = 400

  // === PURE HELPERS ===

  // Remove a key from a map cleanly
  pure def removeIntKey(m: int -> a, k: int): int -> a =
    m.keys().exclude(Set(k)).mapBy(x => m.get(x))

  // === STATE ===
  var inflow: int
  var outflow: int
  var addrOutflow: Address -> int
  var pendingSends: int -> PendingSend
  var pendingRecvs: int -> PendingRecv
  var finalizedSends: Set[int]
  var finalizedRecvs: Set[int]
  var refundedSends: Set[int]
  var refundCountBySeq: int -> int
  var nextSendSeq: int
  var nextRecvSeq: int
  var capOutflow: int
  var capNetOutflow: int
  var capAddrOutflow: int
  var windowEpoch: int
  var replayAttemptsBlocked: int

  // === INITIALIZATION ===
  action init = all {
    inflow' = 0,
    outflow' = 0,
    addrOutflow' = ADDRESSES.mapBy(_ => 0),
    pendingSends' = Map(),
    pendingRecvs' = Map(),
    finalizedSends' = Set(),
    finalizedRecvs' = Set(),
    refundedSends' = Set(),
    refundCountBySeq' = Map(),
    nextSendSeq' = 1,
    nextRecvSeq' = 1,
    capOutflow' = INIT_CAP_OUTFLOW,
    capNetOutflow' = INIT_CAP_NET_OUTFLOW,
    capAddrOutflow' = INIT_CAP_ADDR_OUTFLOW,
    windowEpoch' = 1,
    replayAttemptsBlocked' = 0
  }

  // === ACTIONS ===

  // Outbound IBC send: enforce all caps, debit outflow & addrOutflow, record pendingSend bound to windowEpoch
  action sendPacket(sender: Address, amount: int): bool = all {
    amount > 0,
    outflow + amount <= capOutflow,
    (outflow + amount) - inflow <= capNetOutflow,
    addrOutflow.get(sender) + amount <= capAddrOutflow,

    outflow' = outflow + amount,
    addrOutflow' = addrOutflow.set(sender, addrOutflow.get(sender) + amount),
    pendingSends' = pendingSends.put(nextSendSeq, {
      sender: sender,
      amount: amount,
      epoch: windowEpoch
    }),
    nextSendSeq' = nextSendSeq + 1,

    // Unchanged
    inflow' = inflow,
    pendingRecvs' = pendingRecvs,
    finalizedSends' = finalizedSends,
    finalizedRecvs' = finalizedRecvs,
    refundedSends' = refundedSends,
    refundCountBySeq' = refundCountBySeq,
    nextRecvSeq' = nextRecvSeq,
    capOutflow' = capOutflow,
    capNetOutflow' = capNetOutflow,
    capAddrOutflow' = capAddrOutflow,
    windowEpoch' = windowEpoch,
    replayAttemptsBlocked' = replayAttemptsBlocked
  }

  // Inbound IBC receive: increment inflow and record pendingRecv bound to windowEpoch
  action recvPacket(recipient: Address, amount: int): bool = all {
    amount > 0,

    inflow' = inflow + amount,
    pendingRecvs' = pendingRecvs.put(nextRecvSeq, {
      recipient: recipient,
      amount: amount,
      epoch: windowEpoch
    }),
    nextRecvSeq' = nextRecvSeq + 1,

    // Unchanged
    outflow' = outflow,
    addrOutflow' = addrOutflow,
    pendingSends' = pendingSends,
    finalizedSends' = finalizedSends,
    finalizedRecvs' = finalizedRecvs,
    refundedSends' = refundedSends,
    refundCountBySeq' = refundCountBySeq,
    nextSendSeq' = nextSendSeq,
    capOutflow' = capOutflow,
    capNetOutflow' = capNetOutflow,
    capAddrOutflow' = capAddrOutflow,
    windowEpoch' = windowEpoch,
    replayAttemptsBlocked' = replayAttemptsBlocked
  }

  // Complete a pending receive packet (clears pendingRecvs cleanly)
  action finalizeRecv(seq: int): bool = all {
    seq.in(pendingRecvs.keys()),
    not(seq.in(finalizedRecvs)),

    pendingRecvs' = removeIntKey(pendingRecvs, seq),
    finalizedRecvs' = finalizedRecvs.union(Set(seq)),

    // Unchanged
    inflow' = inflow,
    outflow' = outflow,
    addrOutflow' = addrOutflow,
    pendingSends' = pendingSends,
    finalizedSends' = finalizedSends,
    refundedSends' = refundedSends,
    refundCountBySeq' = refundCountBySeq,
    nextSendSeq' = nextSendSeq,
    nextRecvSeq' = nextRecvSeq,
    capOutflow' = capOutflow,
    capNetOutflow' = capNetOutflow,
    capAddrOutflow' = capAddrOutflow,
    windowEpoch' = windowEpoch,
    replayAttemptsBlocked' = replayAttemptsBlocked
  }

  // Successful IBC acknowledgement: clear pendingSend with no outflow refund
  action ackSuccess(seq: int): bool = all {
    seq.in(pendingSends.keys()),
    not(seq.in(finalizedSends)),

    pendingSends' = removeIntKey(pendingSends, seq),
    finalizedSends' = finalizedSends.union(Set(seq)),

    // Unchanged
    inflow' = inflow,
    outflow' = outflow,
    addrOutflow' = addrOutflow,
    pendingRecvs' = pendingRecvs,
    finalizedRecvs' = finalizedRecvs,
    refundedSends' = refundedSends,
    refundCountBySeq' = refundCountBySeq,
    nextSendSeq' = nextSendSeq,
    nextRecvSeq' = nextRecvSeq,
    capOutflow' = capOutflow,
    capNetOutflow' = capNetOutflow,
    capAddrOutflow' = capAddrOutflow,
    windowEpoch' = windowEpoch,
    replayAttemptsBlocked' = replayAttemptsBlocked
  }

  // Error IBC acknowledgement: refund outflow AT MOST ONCE (and only if still in same windowEpoch), clear pending
  action ackError(seq: int): bool =
    val rec = pendingSends.get(seq)
    val sameWindow = rec.epoch == windowEpoch
    val prevRefunds = if (seq.in(refundCountBySeq.keys())) refundCountBySeq.get(seq) else 0
    all {
      seq.in(pendingSends.keys()),
      not(seq.in(finalizedSends)),
      not(seq.in(refundedSends)),

      pendingSends' = removeIntKey(pendingSends, seq),
      finalizedSends' = finalizedSends.union(Set(seq)),
      refundedSends' = refundedSends.union(Set(seq)),
      refundCountBySeq' = refundCountBySeq.put(seq, prevRefunds + 1),
      outflow' = if (sameWindow) outflow - rec.amount else outflow,
      addrOutflow' = if (sameWindow)
        addrOutflow.set(rec.sender, addrOutflow.get(rec.sender) - rec.amount)
      else
        addrOutflow,

      // Unchanged
      inflow' = inflow,
      pendingRecvs' = pendingRecvs,
      finalizedRecvs' = finalizedRecvs,
      nextSendSeq' = nextSendSeq,
      nextRecvSeq' = nextRecvSeq,
      capOutflow' = capOutflow,
      capNetOutflow' = capNetOutflow,
      capAddrOutflow' = capAddrOutflow,
      windowEpoch' = windowEpoch,
      replayAttemptsBlocked' = replayAttemptsBlocked
    }

  // Duplicate / replayed acknowledgement for an already-finalized sequence:
  // MUST be a strict no-op (never double-refunds outflow or addrOutflow!)
  action ackReplayDuplicate(seq: int): bool = all {
    seq.in(finalizedSends),

    // Strict no-op on all accounting and pending state
    inflow' = inflow,
    outflow' = outflow,
    addrOutflow' = addrOutflow,
    pendingSends' = pendingSends,
    pendingRecvs' = pendingRecvs,
    finalizedSends' = finalizedSends,
    finalizedRecvs' = finalizedRecvs,
    refundedSends' = refundedSends,
    refundCountBySeq' = refundCountBySeq,
    nextSendSeq' = nextSendSeq,
    nextRecvSeq' = nextRecvSeq,
    capOutflow' = capOutflow,
    capNetOutflow' = capNetOutflow,
    capAddrOutflow' = capAddrOutflow,
    windowEpoch' = windowEpoch,
    replayAttemptsBlocked' = replayAttemptsBlocked + 1
  }

  // Packet timeout: refund outflow AT MOST ONCE (only if still in same windowEpoch), clear pending
  action timeoutPacket(seq: int): bool =
    val rec = pendingSends.get(seq)
    val sameWindow = rec.epoch == windowEpoch
    val prevRefunds = if (seq.in(refundCountBySeq.keys())) refundCountBySeq.get(seq) else 0
    all {
      seq.in(pendingSends.keys()),
      not(seq.in(finalizedSends)),
      not(seq.in(refundedSends)),

      pendingSends' = removeIntKey(pendingSends, seq),
      finalizedSends' = finalizedSends.union(Set(seq)),
      refundedSends' = refundedSends.union(Set(seq)),
      refundCountBySeq' = refundCountBySeq.put(seq, prevRefunds + 1),
      outflow' = if (sameWindow) outflow - rec.amount else outflow,
      addrOutflow' = if (sameWindow)
        addrOutflow.set(rec.sender, addrOutflow.get(rec.sender) - rec.amount)
      else
        addrOutflow,

      // Unchanged
      inflow' = inflow,
      pendingRecvs' = pendingRecvs,
      finalizedRecvs' = finalizedRecvs,
      nextSendSeq' = nextSendSeq,
      nextRecvSeq' = nextRecvSeq,
      capOutflow' = capOutflow,
      capNetOutflow' = capNetOutflow,
      capAddrOutflow' = capAddrOutflow,
      windowEpoch' = windowEpoch,
      replayAttemptsBlocked' = replayAttemptsBlocked
    }

  // Advance rate-limit window epoch: resets current window flow counters cleanly while
  // retaining pendingSends/pendingRecvs tagged with their originating epoch.
  action rolloverWindow: bool = all {
    windowEpoch' = windowEpoch + 1,
    inflow' = 0,
    outflow' = 0,
    addrOutflow' = ADDRESSES.mapBy(_ => 0),

    // Unchanged
    pendingSends' = pendingSends,
    pendingRecvs' = pendingRecvs,
    finalizedSends' = finalizedSends,
    finalizedRecvs' = finalizedRecvs,
    refundedSends' = refundedSends,
    refundCountBySeq' = refundCountBySeq,
    nextSendSeq' = nextSendSeq,
    nextRecvSeq' = nextRecvSeq,
    capOutflow' = capOutflow,
    capNetOutflow' = capNetOutflow,
    capAddrOutflow' = capAddrOutflow,
    replayAttemptsBlocked' = replayAttemptsBlocked
  }

  // === STEP ===
  action step = any {
    nondet s = ADDRESSES.oneOf()
    nondet amt = 10.to(250).oneOf()
    sendPacket(s, amt),

    nondet r = ADDRESSES.oneOf()
    nondet rAmt = 10.to(250).oneOf()
    recvPacket(r, rAmt),

    all {
      pendingRecvs.keys().size() > 0,
      nondet recvSeq = pendingRecvs.keys().oneOf()
      finalizeRecv(recvSeq)
    },

    all {
      pendingSends.keys().size() > 0,
      nondet ackSeq = pendingSends.keys().oneOf()
      ackSuccess(ackSeq)
    },

    all {
      pendingSends.keys().size() > 0,
      nondet errSeq = pendingSends.keys().oneOf()
      ackError(errSeq)
    },

    all {
      finalizedSends.size() > 0,
      nondet dupSeq = finalizedSends.oneOf()
      ackReplayDuplicate(dupSeq)
    },

    all {
      pendingSends.keys().size() > 0,
      nondet toSeq = pendingSends.keys().oneOf()
      timeoutPacket(toSeq)
    },

    rolloverWindow
  }

  // === INVARIANTS ===

  // 1. All flow counters are strictly non-negative (never underflow on refund or rollover)
  val nonNegativeFlows: bool =
    inflow >= 0 and
    outflow >= 0 and
    ADDRESSES.forall(a => addrOutflow.get(a) >= 0)

  // 2. All configured rate-limit caps are strictly respected
  val capsRespected: bool =
    outflow <= capOutflow and
    (outflow - inflow <= capNetOutflow) and
    ADDRESSES.forall(a => addrOutflow.get(a) <= capAddrOutflow)

  // 3. No sequence ever triggers more than a single refund, and every refunded sequence is finalized
  val noDoubleRefund: bool =
    refundCountBySeq.keys().forall(seq =>
      refundCountBySeq.get(seq) >= 0 and refundCountBySeq.get(seq) <= 1
    ) and
    refundedSends.subseteq(finalizedSends) and
    refundedSends.forall(seq =>
      seq.in(refundCountBySeq.keys()) and refundCountBySeq.get(seq) == 1
    )

  // 4. Finalized sequences are never still pending, and current-epoch pending sends never exceed tracked outflows
  val pendingConsistent: bool =
    val pendingCurrentEpochOutflow = pendingSends.keys().fold(0, (acc, seq) =>
      val rec = pendingSends.get(seq)
      if (rec.epoch == windowEpoch) acc + rec.amount else acc
    )
    (pendingSends.keys().intersect(finalizedSends) == Set()) and
    (pendingRecvs.keys().intersect(finalizedRecvs) == Set()) and
    (pendingCurrentEpochOutflow <= outflow) and
    ADDRESSES.forall(a =>
      val addrPending = pendingSends.keys().fold(0, (acc, seq) =>
        val rec = pendingSends.get(seq)
        if (rec.epoch == windowEpoch and rec.sender == a) acc + rec.amount else acc
      )
      addrPending <= addrOutflow.get(a)
    )

  // Combined invariant
  val allInvariants: bool =
    nonNegativeFlows and
    capsRespected and
    noDoubleRefund and
    pendingConsistent

  val inv_all: bool = allInvariants
}
