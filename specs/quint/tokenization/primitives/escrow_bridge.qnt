// Composable Quint Primitive 6: Escrow Bridge Conservation (Wrapper + Backed Paths)
//
// Models x/tokenization/keeper/transfer_wrap.go & msg_server_delete_collection.go:
//   - CosmosCoinWrapperPath: exact token-escrow <-> wrapped-bank-supply parity
//     (`wrapperEscrow * wrapRatio == sum(wrappedBankBalances)`)
//   - CosmosCoinBackedPath: real bank escrow solvency (`backedEscrowBank >= backedCirculating * backRatio`)
//     and circulating conservation (`sum(backedBalances) == backedCirculating`)
//   - Guarded DeleteCollection: strictly forbidden while wrapperEscrow > 0 or backedCirculating > 0
//
// Exports:
//   - `escrow_bridge_core`: pure functional escrow state, transitions, and invariants.
//   - `escrow_bridge`: standalone state machine proving conservation & solvency across all operations.

module escrow_bridge_core {
  // === TYPES ===
  type EscrowState = {
    wrapperEscrow: int,
    wrappedBankBalances: str -> int,
    wrapRatio: int,
    wrapDeleted: bool,
    backedBalances: str -> int,
    backedCirculating: int,
    backedEscrowBank: int,
    backRatio: int,
    backedDeleted: bool,
    nativeBank: str -> int
  }

  // === PURE CONSTRUCTOR ===

  pure def initEscrowState(
    users: Set[str],
    initialNativePerUser: int,
    wrapRatio: int,
    backRatio: int
  ): EscrowState = {
    wrapperEscrow: 0,
    wrappedBankBalances: users.mapBy(_ => 0),
    wrapRatio: wrapRatio,
    wrapDeleted: false,
    backedBalances: users.mapBy(_ => 0),
    backedCirculating: 0,
    backedEscrowBank: 0,
    backRatio: backRatio,
    backedDeleted: false,
    nativeBank: users.mapBy(_ => initialNativePerUser)
  }

  // === WRAPPER PATH PURE OPS ===

  pure def canWrap(es: EscrowState, user: str, amount: int): bool =
    not(es.wrapDeleted) and
    amount > 0 and
    user.in(es.wrappedBankBalances.keys())

  pure def applyWrap(es: EscrowState, user: str, amount: int): EscrowState = {
    wrapperEscrow: es.wrapperEscrow + amount,
    wrappedBankBalances: es.wrappedBankBalances.set(
      user,
      es.wrappedBankBalances.get(user) + amount * es.wrapRatio
    ),
    wrapRatio: es.wrapRatio,
    wrapDeleted: es.wrapDeleted,
    backedBalances: es.backedBalances,
    backedCirculating: es.backedCirculating,
    backedEscrowBank: es.backedEscrowBank,
    backRatio: es.backRatio,
    backedDeleted: es.backedDeleted,
    nativeBank: es.nativeBank
  }

  pure def canUnwrap(es: EscrowState, user: str, amount: int): bool =
    not(es.wrapDeleted) and
    amount > 0 and
    user.in(es.wrappedBankBalances.keys()) and
    es.wrapperEscrow >= amount and
    es.wrappedBankBalances.get(user) >= amount * es.wrapRatio

  pure def applyUnwrap(es: EscrowState, user: str, amount: int): EscrowState = {
    wrapperEscrow: es.wrapperEscrow - amount,
    wrappedBankBalances: es.wrappedBankBalances.set(
      user,
      es.wrappedBankBalances.get(user) - amount * es.wrapRatio
    ),
    wrapRatio: es.wrapRatio,
    wrapDeleted: es.wrapDeleted,
    backedBalances: es.backedBalances,
    backedCirculating: es.backedCirculating,
    backedEscrowBank: es.backedEscrowBank,
    backRatio: es.backRatio,
    backedDeleted: es.backedDeleted,
    nativeBank: es.nativeBank
  }

  pure def canDeleteWrapCollection(es: EscrowState): bool =
    not(es.wrapDeleted) and es.wrapperEscrow == 0

  pure def applyDeleteWrapCollection(es: EscrowState): EscrowState = {
    wrapperEscrow: es.wrapperEscrow,
    wrappedBankBalances: es.wrappedBankBalances,
    wrapRatio: es.wrapRatio,
    wrapDeleted: true,
    backedBalances: es.backedBalances,
    backedCirculating: es.backedCirculating,
    backedEscrowBank: es.backedEscrowBank,
    backRatio: es.backRatio,
    backedDeleted: es.backedDeleted,
    nativeBank: es.nativeBank
  }

  // === BACKED PATH PURE OPS ===

  pure def canUnback(es: EscrowState, user: str, amount: int): bool =
    not(es.backedDeleted) and
    amount > 0 and
    user.in(es.nativeBank.keys()) and
    es.nativeBank.get(user) >= amount * es.backRatio

  pure def applyUnback(es: EscrowState, user: str, amount: int): EscrowState =
    val cost = amount * es.backRatio
    {
      wrapperEscrow: es.wrapperEscrow,
      wrappedBankBalances: es.wrappedBankBalances,
      wrapRatio: es.wrapRatio,
      wrapDeleted: es.wrapDeleted,
      backedBalances: es.backedBalances.set(user, es.backedBalances.get(user) + amount),
      backedCirculating: es.backedCirculating + amount,
      backedEscrowBank: es.backedEscrowBank + cost,
      backRatio: es.backRatio,
      backedDeleted: es.backedDeleted,
      nativeBank: es.nativeBank.set(user, es.nativeBank.get(user) - cost)
    }

  pure def canTransferBacked(es: EscrowState, fromAddr: str, toAddr: str, amount: int): bool =
    not(es.backedDeleted) and
    amount > 0 and
    fromAddr != toAddr and
    fromAddr.in(es.backedBalances.keys()) and
    toAddr.in(es.backedBalances.keys()) and
    es.backedBalances.get(fromAddr) >= amount

  pure def applyTransferBacked(es: EscrowState, fromAddr: str, toAddr: str, amount: int): EscrowState = {
    wrapperEscrow: es.wrapperEscrow,
    wrappedBankBalances: es.wrappedBankBalances,
    wrapRatio: es.wrapRatio,
    wrapDeleted: es.wrapDeleted,
    backedBalances: es.backedBalances
      .set(fromAddr, es.backedBalances.get(fromAddr) - amount)
      .set(toAddr, es.backedBalances.get(toAddr) + amount),
    backedCirculating: es.backedCirculating,
    backedEscrowBank: es.backedEscrowBank,
    backRatio: es.backRatio,
    backedDeleted: es.backedDeleted,
    nativeBank: es.nativeBank
  }

  pure def canBack(es: EscrowState, user: str, amount: int): bool =
    val payout = amount * es.backRatio
    not(es.backedDeleted) and
    amount > 0 and
    user.in(es.backedBalances.keys()) and
    es.backedBalances.get(user) >= amount and
    es.backedCirculating >= amount and
    es.backedEscrowBank >= payout

  pure def applyBack(es: EscrowState, user: str, amount: int): EscrowState =
    val payout = amount * es.backRatio
    {
      wrapperEscrow: es.wrapperEscrow,
      wrappedBankBalances: es.wrappedBankBalances,
      wrapRatio: es.wrapRatio,
      wrapDeleted: es.wrapDeleted,
      backedBalances: es.backedBalances.set(user, es.backedBalances.get(user) - amount),
      backedCirculating: es.backedCirculating - amount,
      backedEscrowBank: es.backedEscrowBank - payout,
      backRatio: es.backRatio,
      backedDeleted: es.backedDeleted,
      nativeBank: es.nativeBank.set(user, es.nativeBank.get(user) + payout)
    }

  pure def canDeleteBackedCollection(es: EscrowState): bool =
    not(es.backedDeleted) and es.backedCirculating == 0

  pure def applyDeleteBackedCollection(es: EscrowState): EscrowState = {
    wrapperEscrow: es.wrapperEscrow,
    wrappedBankBalances: es.wrappedBankBalances,
    wrapRatio: es.wrapRatio,
    wrapDeleted: es.wrapDeleted,
    backedBalances: es.backedBalances,
    backedCirculating: es.backedCirculating,
    backedEscrowBank: es.backedEscrowBank,
    backRatio: es.backRatio,
    backedDeleted: true,
    nativeBank: es.nativeBank
  }

  // === PURE INVARIANT PREDICATES ===

  pure def sumMapInt(m: str -> int): int =
    m.keys().fold(0, (acc, k) => acc + m.get(k))

  pure def inv_escrow_non_negative(es: EscrowState): bool =
    es.wrapperEscrow >= 0 and
    es.backedCirculating >= 0 and
    es.backedEscrowBank >= 0 and
    es.wrappedBankBalances.keys().forall(u => es.wrappedBankBalances.get(u) >= 0) and
    es.backedBalances.keys().forall(u => es.backedBalances.get(u) >= 0) and
    es.nativeBank.keys().forall(u => es.nativeBank.get(u) >= 0)

  pure def inv_wrapper_exact_parity(es: EscrowState): bool =
    es.wrapperEscrow * es.wrapRatio == sumMapInt(es.wrappedBankBalances)

  pure def inv_backed_solvency(es: EscrowState): bool =
    es.backedEscrowBank >= es.backedCirculating * es.backRatio and
    sumMapInt(es.backedBalances) == es.backedCirculating

  pure def inv_native_bank_conservation(es: EscrowState, initialTotalNative: int): bool =
    sumMapInt(es.nativeBank) + es.backedEscrowBank == initialTotalNative

  pure def inv_delete_guarded(es: EscrowState): bool =
    (es.wrapDeleted implies (es.wrapperEscrow == 0 and sumMapInt(es.wrappedBankBalances) == 0)) and
    (es.backedDeleted implies es.backedCirculating == 0)

  pure def inv_escrow_all(es: EscrowState, initialTotalNative: int): bool =
    inv_escrow_non_negative(es) and
    inv_wrapper_exact_parity(es) and
    inv_backed_solvency(es) and
    inv_native_bank_conservation(es, initialTotalNative) and
    inv_delete_guarded(es)
}

module escrow_bridge {
  import escrow_bridge_core.*

  pure val USERS = Set("alice", "bob", "carol")
  pure val INIT_NATIVE_PER_USER = 1000
  pure val INIT_TOTAL_NATIVE = 3000
  pure val WRAP_RATIO = 10
  pure val BACK_RATIO = 100

  // === STATE ===
  var es: EscrowState
  var userTokenBudget: str -> int // abstract available tokens for wrap/unwrap testing

  // === INITIALIZATION ===
  action init = all {
    es' = initEscrowState(USERS, INIT_NATIVE_PER_USER, WRAP_RATIO, BACK_RATIO),
    userTokenBudget' = USERS.mapBy(_ => 50)
  }

  // === ACTIONS ===

  action wrapAction(u: str, amt: int): bool = all {
    canWrap(es, u, amt),
    userTokenBudget.get(u) >= amt,
    es' = applyWrap(es, u, amt),
    userTokenBudget' = userTokenBudget.set(u, userTokenBudget.get(u) - amt)
  }

  action unwrapAction(u: str, amt: int): bool = all {
    canUnwrap(es, u, amt),
    es' = applyUnwrap(es, u, amt),
    userTokenBudget' = userTokenBudget.set(u, userTokenBudget.get(u) + amt)
  }

  action deleteWrapAction: bool = all {
    canDeleteWrapCollection(es),
    es' = applyDeleteWrapCollection(es),
    userTokenBudget' = userTokenBudget
  }

  action unbackAction(u: str, amt: int): bool = all {
    canUnback(es, u, amt),
    es' = applyUnback(es, u, amt),
    userTokenBudget' = userTokenBudget
  }

  action transferBackedAction(f: str, t: str, amt: int): bool = all {
    canTransferBacked(es, f, t, amt),
    es' = applyTransferBacked(es, f, t, amt),
    userTokenBudget' = userTokenBudget
  }

  action backAction(u: str, amt: int): bool = all {
    canBack(es, u, amt),
    es' = applyBack(es, u, amt),
    userTokenBudget' = userTokenBudget
  }

  action deleteBackedAction: bool = all {
    canDeleteBackedCollection(es),
    es' = applyDeleteBackedCollection(es),
    userTokenBudget' = userTokenBudget
  }

  // === STEP ===
  action step = any {
    nondet u = USERS.oneOf()
    nondet a = 1.to(15).oneOf()
    wrapAction(u, a),

    nondet u = USERS.oneOf()
    nondet a = 1.to(15).oneOf()
    unwrapAction(u, a),

    deleteWrapAction,

    nondet u = USERS.oneOf()
    nondet a = 1.to(5).oneOf()
    unbackAction(u, a),

    nondet f = USERS.oneOf()
    nondet t = USERS.oneOf()
    nondet a = 1.to(5).oneOf()
    transferBackedAction(f, t, a),

    nondet u = USERS.oneOf()
    nondet a = 1.to(5).oneOf()
    backAction(u, a),

    deleteBackedAction
  }

  // === INVARIANTS ===
  val inv_all: bool =
    inv_escrow_all(es, INIT_TOTAL_NATIVE) and
    USERS.forall(u => userTokenBudget.get(u) >= 0)
}
