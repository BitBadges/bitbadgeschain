// Quint formal specification for BitBadges EVM + Cosmos precompile atomicity & precisebank parity
//
// Models the 9-decimal ubadge <-> 18-decimal abadge (SCALE = 10^9) production baseline,
// x/precisebank fractional reserve accounting, x/tokenization precompile state mutations,
// and nested EVM snapshot/journal stack commit/revert semantics.
//
// Invariants verified:
//   1. evmCosmosBalanceParity: every account's EVM balance == cosmosBank[a] * 10^9 + preciseBankFrac[a]
//   2. preciseBankReserveSolvency: sum(preciseBankFrac) + remainder == preciseBankReserve * 10^9
//   3. tokenSupplyConserved: sum(tokenBal) across all holders == totalTokenSupply
//   4. revertLeavesZeroLeak: after any txRevert, cosmosBank, tokenBal, preciseBankFrac,
//                            preciseBankReserve, and evmStorage equal their pre-tx snapshot exactly
//                            (while gasUsed remains monotonically charged)
module precompile_atomicity {
  // === TYPES ===
  type Address = str
  type StorageKey = str

  type Snapshot = {
    cosmosBank: Address -> int,
    preciseBankFrac: Address -> int,
    preciseBankReserve: int,
    preciseBankRemainder: int,
    evmBalance: Address -> int,
    tokenBal: Address -> int,
    evmStorage: StorageKey -> int
  }

  // === CONSTANTS ===
  pure val USERS = Set("alice", "bob", "carol")
  pure val STORAGE_KEYS = Set("slot0", "slot1")

  // 9-decimal ubadge -> 18-decimal abadge conversion factor (10^9)
  pure val SCALE = 1000000000

  pure val INIT_UBADGE_PER_USER = 1000
  pure val TOTAL_UBADGE_SUPPLY = 3 * INIT_UBADGE_PER_USER
  pure val INIT_TOKEN_PER_USER = 100
  pure val TOTAL_TOKEN_SUPPLY = 3 * INIT_TOKEN_PER_USER

  pure val MAX_CALL_DEPTH = 3
  pure val GAS_BASE_TX = 21000
  pure val GAS_PRECOMPILE = 5000
  pure val GAS_SUBCALL = 2500
  pure val GAS_REVERT = 1000

  // Sample wei amounts spanning sub-ubadge fractional values and multi-ubadge values
  pure val WEI_AMOUNTS = Set(
    1,
    500000000,    // 0.5 ubadge
    750000000,    // 0.75 ubadge
    1000000000,   // 1.0 ubadge
    1250000000,   // 1.25 ubadge
    2999999999    // 2.999999999 ubadge
  )

  // === STATE ===
  var cosmosBank: Address -> int
  var preciseBankFrac: Address -> int
  var preciseBankReserve: int
  var preciseBankRemainder: int
  var evmBalance: Address -> int
  var tokenBal: Address -> int
  var evmStorage: StorageKey -> int
  var journalStack: List[Snapshot]
  var gasUsed: int

  // Ghost state for exact revert verification
  var preTxSnapshot: Snapshot
  var lastActionWasTxRevert: bool
  var preTxGasUsed: int

  // Helper to capture current mutable chain state into a Snapshot
  def currentSnapshot: Snapshot = {
    cosmosBank: cosmosBank,
    preciseBankFrac: preciseBankFrac,
    preciseBankReserve: preciseBankReserve,
    preciseBankRemainder: preciseBankRemainder,
    evmBalance: evmBalance,
    tokenBal: tokenBal,
    evmStorage: evmStorage
  }

  // === INITIALIZATION ===
  action init =
    val initBank = USERS.mapBy(_ => INIT_UBADGE_PER_USER)
    val initFrac = USERS.mapBy(_ => 0)
    val initEvm = USERS.mapBy(_ => INIT_UBADGE_PER_USER * SCALE)
    val initTok = USERS.mapBy(_ => INIT_TOKEN_PER_USER)
    val initStor = STORAGE_KEYS.mapBy(_ => 0)
    val initSnap = {
      cosmosBank: initBank,
      preciseBankFrac: initFrac,
      preciseBankReserve: 0,
      preciseBankRemainder: 0,
      evmBalance: initEvm,
      tokenBal: initTok,
      evmStorage: initStor
    }
    all {
      cosmosBank' = initBank,
      preciseBankFrac' = initFrac,
      preciseBankReserve' = 0,
      preciseBankRemainder' = 0,
      evmBalance' = initEvm,
      tokenBal' = initTok,
      evmStorage' = initStor,
      journalStack' = List(),
      gasUsed' = 0,
      preTxSnapshot' = initSnap,
      lastActionWasTxRevert' = false,
      preTxGasUsed' = 0
    }

  // === ACTIONS ===

  // Native Cosmos x/bank integer ubadge send (outside active EVM tx)
  action cosmosBankSend(fromAddr: Address, toAddr: Address, amountUbadge: int): bool = all {
    journalStack.length() == 0,
    fromAddr != toAddr,
    amountUbadge > 0,
    cosmosBank.get(fromAddr) >= amountUbadge,

    cosmosBank' = cosmosBank
      .set(fromAddr, cosmosBank.get(fromAddr) - amountUbadge)
      .set(toAddr, cosmosBank.get(toAddr) + amountUbadge),
    evmBalance' = evmBalance
      .set(fromAddr, evmBalance.get(fromAddr) - amountUbadge * SCALE)
      .set(toAddr, evmBalance.get(toAddr) + amountUbadge * SCALE),

    lastActionWasTxRevert' = false,

    // Unchanged
    preciseBankFrac' = preciseBankFrac,
    preciseBankReserve' = preciseBankReserve,
    preciseBankRemainder' = preciseBankRemainder,
    tokenBal' = tokenBal,
    evmStorage' = evmStorage,
    journalStack' = journalStack,
    gasUsed' = gasUsed,
    preTxSnapshot' = preTxSnapshot,
    preTxGasUsed' = preTxGasUsed
  }

  // EVM value transfer moving arbitrary wei (including fractional sub-ubadge via x/precisebank reserve)
  action evmValueTransfer(fromAddr: Address, toAddr: Address, weiAmt: int): bool =
    val fromTotal = cosmosBank.get(fromAddr) * SCALE + preciseBankFrac.get(fromAddr)
    val toTotal = cosmosBank.get(toAddr) * SCALE + preciseBankFrac.get(toAddr)
    val newFromTotal = fromTotal - weiAmt
    val newToTotal = toTotal + weiAmt
    val newFromBank = newFromTotal / SCALE
    val newFromFrac = newFromTotal % SCALE
    val newToBank = newToTotal / SCALE
    val newToFrac = newToTotal % SCALE
    val deltaFrac = (newFromFrac - preciseBankFrac.get(fromAddr)) + (newToFrac - preciseBankFrac.get(toAddr))
    val deltaReserve = deltaFrac / SCALE
    all {
      journalStack.length() == 0,
      fromAddr != toAddr,
      weiAmt > 0,
      fromTotal >= weiAmt,

      cosmosBank' = cosmosBank
        .set(fromAddr, newFromBank)
        .set(toAddr, newToBank),
      preciseBankFrac' = preciseBankFrac
        .set(fromAddr, newFromFrac)
        .set(toAddr, newToFrac),
      preciseBankReserve' = preciseBankReserve + deltaReserve,
      evmBalance' = evmBalance
        .set(fromAddr, newFromTotal)
        .set(toAddr, newToTotal),

      lastActionWasTxRevert' = false,

      // Unchanged
      preciseBankRemainder' = preciseBankRemainder,
      tokenBal' = tokenBal,
      evmStorage' = evmStorage,
      journalStack' = journalStack,
      gasUsed' = gasUsed,
      preTxSnapshot' = preTxSnapshot,
      preTxGasUsed' = preTxGasUsed
    }

  // Begin an EVM transaction: push root pre-tx snapshot onto journalStack and charge base gas
  action beginTx: bool =
    val snap = currentSnapshot
    all {
      journalStack.length() == 0,

      journalStack' = List(snap),
      preTxSnapshot' = snap,
      preTxGasUsed' = gasUsed,
      gasUsed' = gasUsed + GAS_BASE_TX,
      lastActionWasTxRevert' = false,

      // Unchanged
      cosmosBank' = cosmosBank,
      preciseBankFrac' = preciseBankFrac,
      preciseBankReserve' = preciseBankReserve,
      preciseBankRemainder' = preciseBankRemainder,
      evmBalance' = evmBalance,
      tokenBal' = tokenBal,
      evmStorage' = evmStorage
    }

  // Outer-frame precompile mutation: mutates cosmosBank, tokenBal, and evmStorage inside active snapshot
  action precompileMutate(
    fromAddr: Address,
    toAddr: Address,
    bankAmtUbadge: int,
    tokenAmt: int,
    slot: StorageKey,
    newVal: int
  ): bool = all {
    journalStack.length() == 1,
    fromAddr != toAddr,
    bankAmtUbadge >= 0,
    tokenAmt >= 0,
    bankAmtUbadge > 0 or tokenAmt > 0,
    cosmosBank.get(fromAddr) >= bankAmtUbadge,
    tokenBal.get(fromAddr) >= tokenAmt,

    cosmosBank' = cosmosBank
      .set(fromAddr, cosmosBank.get(fromAddr) - bankAmtUbadge)
      .set(toAddr, cosmosBank.get(toAddr) + bankAmtUbadge),
    evmBalance' = evmBalance
      .set(fromAddr, evmBalance.get(fromAddr) - bankAmtUbadge * SCALE)
      .set(toAddr, evmBalance.get(toAddr) + bankAmtUbadge * SCALE),
    tokenBal' = tokenBal
      .set(fromAddr, tokenBal.get(fromAddr) - tokenAmt)
      .set(toAddr, tokenBal.get(toAddr) + tokenAmt),
    evmStorage' = evmStorage.set(slot, newVal),
    gasUsed' = gasUsed + GAS_PRECOMPILE,
    lastActionWasTxRevert' = false,

    // Unchanged
    preciseBankFrac' = preciseBankFrac,
    preciseBankReserve' = preciseBankReserve,
    preciseBankRemainder' = preciseBankRemainder,
    journalStack' = journalStack,
    preTxSnapshot' = preTxSnapshot,
    preTxGasUsed' = preTxGasUsed
  }

  // Begin a nested EVM subcall: push snapshot of current (outer-mutated) state onto journalStack
  action beginSubcall: bool = all {
    journalStack.length() >= 1,
    journalStack.length() < MAX_CALL_DEPTH,

    journalStack' = journalStack.append(currentSnapshot),
    gasUsed' = gasUsed + GAS_SUBCALL,
    lastActionWasTxRevert' = false,

    // Unchanged
    cosmosBank' = cosmosBank,
    preciseBankFrac' = preciseBankFrac,
    preciseBankReserve' = preciseBankReserve,
    preciseBankRemainder' = preciseBankRemainder,
    evmBalance' = evmBalance,
    tokenBal' = tokenBal,
    evmStorage' = evmStorage,
    preTxSnapshot' = preTxSnapshot,
    preTxGasUsed' = preTxGasUsed
  }

  // Inner subcall mutation: moves fractional wei via precisebank, mutates tokenBal & evmStorage
  action subcallMutate(
    fromAddr: Address,
    toAddr: Address,
    weiAmt: int,
    tokenAmt: int,
    slot: StorageKey,
    newVal: int
  ): bool =
    val fromTotal = cosmosBank.get(fromAddr) * SCALE + preciseBankFrac.get(fromAddr)
    val toTotal = cosmosBank.get(toAddr) * SCALE + preciseBankFrac.get(toAddr)
    val newFromTotal = fromTotal - weiAmt
    val newToTotal = toTotal + weiAmt
    val newFromBank = newFromTotal / SCALE
    val newFromFrac = newFromTotal % SCALE
    val newToBank = newToTotal / SCALE
    val newToFrac = newToTotal % SCALE
    val deltaFrac = (newFromFrac - preciseBankFrac.get(fromAddr)) + (newToFrac - preciseBankFrac.get(toAddr))
    val deltaReserve = deltaFrac / SCALE
    all {
      journalStack.length() >= 2,
      fromAddr != toAddr,
      weiAmt > 0,
      fromTotal >= weiAmt,
      tokenAmt >= 0,
      tokenBal.get(fromAddr) >= tokenAmt,

      cosmosBank' = cosmosBank
        .set(fromAddr, newFromBank)
        .set(toAddr, newToBank),
      preciseBankFrac' = preciseBankFrac
        .set(fromAddr, newFromFrac)
        .set(toAddr, newToFrac),
      preciseBankReserve' = preciseBankReserve + deltaReserve,
      evmBalance' = evmBalance
        .set(fromAddr, newFromTotal)
        .set(toAddr, newToTotal),
      tokenBal' = tokenBal
        .set(fromAddr, tokenBal.get(fromAddr) - tokenAmt)
        .set(toAddr, tokenBal.get(toAddr) + tokenAmt),
      evmStorage' = evmStorage.set(slot, newVal),
      gasUsed' = gasUsed + GAS_PRECOMPILE,
      lastActionWasTxRevert' = false,

      // Unchanged
      preciseBankRemainder' = preciseBankRemainder,
      journalStack' = journalStack,
      preTxSnapshot' = preTxSnapshot,
      preTxGasUsed' = preTxGasUsed
    }

  // Revert ONLY the inner subcall frame: restores top snapshot while preserving outer frame mutations
  action subcallRevert: bool =
    val depth = journalStack.length()
    val top = journalStack[depth - 1]
    all {
      depth >= 2,

      cosmosBank' = top.cosmosBank,
      preciseBankFrac' = top.preciseBankFrac,
      preciseBankReserve' = top.preciseBankReserve,
      preciseBankRemainder' = top.preciseBankRemainder,
      evmBalance' = top.evmBalance,
      tokenBal' = top.tokenBal,
      evmStorage' = top.evmStorage,
      journalStack' = journalStack.slice(0, depth - 1),
      gasUsed' = gasUsed + GAS_REVERT,
      lastActionWasTxRevert' = false,

      // Unchanged
      preTxSnapshot' = preTxSnapshot,
      preTxGasUsed' = preTxGasUsed
    }

  // Commit the inner subcall frame into its parent frame (discarding inner rollback point)
  action subcallCommit: bool =
    val depth = journalStack.length()
    all {
      depth >= 2,

      journalStack' = journalStack.slice(0, depth - 1),
      lastActionWasTxRevert' = false,

      // Unchanged (mutations persist into parent frame)
      cosmosBank' = cosmosBank,
      preciseBankFrac' = preciseBankFrac,
      preciseBankReserve' = preciseBankReserve,
      preciseBankRemainder' = preciseBankRemainder,
      evmBalance' = evmBalance,
      tokenBal' = tokenBal,
      evmStorage' = evmStorage,
      gasUsed' = gasUsed,
      preTxSnapshot' = preTxSnapshot,
      preTxGasUsed' = preTxGasUsed
    }

  // Revert the entire EVM transaction: rolls back ALL outer + inner Cosmos/token/precisebank/storage
  // mutations back to root snapshot journalStack[0], while charging gas!
  action txRevert: bool =
    val root = journalStack[0]
    all {
      journalStack.length() >= 1,

      cosmosBank' = root.cosmosBank,
      preciseBankFrac' = root.preciseBankFrac,
      preciseBankReserve' = root.preciseBankReserve,
      preciseBankRemainder' = root.preciseBankRemainder,
      evmBalance' = root.evmBalance,
      tokenBal' = root.tokenBal,
      evmStorage' = root.evmStorage,
      journalStack' = List(),
      gasUsed' = gasUsed + GAS_REVERT,
      lastActionWasTxRevert' = true,

      // Unchanged
      preTxSnapshot' = preTxSnapshot,
      preTxGasUsed' = preTxGasUsed
    }

  // Commit the EVM transaction after all subcalls have resolved
  action txCommit: bool = all {
    journalStack.length() == 1,

    journalStack' = List(),
    lastActionWasTxRevert' = false,

    // Unchanged (all mutations committed permanently)
    cosmosBank' = cosmosBank,
    preciseBankFrac' = preciseBankFrac,
    preciseBankReserve' = preciseBankReserve,
    preciseBankRemainder' = preciseBankRemainder,
    evmBalance' = evmBalance,
    tokenBal' = tokenBal,
    evmStorage' = evmStorage,
    gasUsed' = gasUsed,
    preTxSnapshot' = preTxSnapshot,
    preTxGasUsed' = preTxGasUsed
  }

  // === STEP ===
  action step = any {
    all {
      journalStack.length() == 0,
      nondet f1 = USERS.oneOf()
      nondet t1 = USERS.exclude(Set(f1)).oneOf()
      nondet a1 = Set(1, 5, 25, 100, 200).oneOf()
      cosmosBankSend(f1, t1, a1)
    },

    all {
      journalStack.length() == 0,
      nondet f2 = USERS.oneOf()
      nondet t2 = USERS.exclude(Set(f2)).oneOf()
      nondet w1 = WEI_AMOUNTS.oneOf()
      evmValueTransfer(f2, t2, w1)
    },

    beginTx,

    all {
      journalStack.length() == 1,
      nondet f3 = USERS.oneOf()
      nondet t3 = USERS.exclude(Set(f3)).oneOf()
      nondet b3 = Set(0, 1, 10, 50, 100).oneOf()
      nondet tok3 = Set(0, 1, 5, 15, 25).oneOf()
      nondet k3 = STORAGE_KEYS.oneOf()
      nondet v3 = Set(1, 7, 42, 99).oneOf()
      precompileMutate(f3, t3, b3, tok3, k3, v3)
    },

    beginSubcall,

    all {
      journalStack.length() >= 2,
      nondet f4 = USERS.oneOf()
      nondet t4 = USERS.exclude(Set(f4)).oneOf()
      nondet w4 = WEI_AMOUNTS.oneOf()
      nondet tok4 = Set(0, 1, 5, 15, 25).oneOf()
      nondet k4 = STORAGE_KEYS.oneOf()
      nondet v4 = Set(1, 7, 42, 99).oneOf()
      subcallMutate(f4, t4, w4, tok4, k4, v4)
    },

    subcallRevert,
    subcallCommit,
    txRevert,
    txCommit
  }

  // === INVARIANTS ===

  // 1. Exact 9-decimal ubadge <-> 18-decimal abadge EVM/Cosmos balance parity for every account
  val evmCosmosBalanceParity: bool =
    USERS.forall(a =>
      cosmosBank.get(a) >= 0 and
      preciseBankFrac.get(a) >= 0 and
      preciseBankFrac.get(a) < SCALE and
      evmBalance.get(a) == cosmosBank.get(a) * SCALE + preciseBankFrac.get(a)
    )

  // 2. x/precisebank fractional reserve solvency & total ubadge supply conservation
  val preciseBankReserveSolvency: bool =
    val sumFrac = USERS.fold(0, (acc, a) => acc + preciseBankFrac.get(a))
    val sumBank = USERS.fold(0, (acc, a) => acc + cosmosBank.get(a))
    preciseBankReserve >= 0 and
    preciseBankRemainder >= 0 and
    preciseBankRemainder < SCALE and
    (sumFrac + preciseBankRemainder == preciseBankReserve * SCALE) and
    (sumBank + preciseBankReserve == TOTAL_UBADGE_SUPPLY)

  // 3. Tokenization precompile balance supply conservation
  val tokenSupplyConserved: bool =
    USERS.forall(a => tokenBal.get(a) >= 0) and
    USERS.fold(0, (acc, a) => acc + tokenBal.get(a)) == TOTAL_TOKEN_SUPPLY

  // 4. Reverted EVM transactions leave zero state leak across Cosmos bank, precisebank,
  //    tokenization balances, and EVM storage, while still monotonically charging gas
  val revertLeavesZeroLeak: bool =
    lastActionWasTxRevert implies (
      journalStack.length() == 0 and
      cosmosBank == preTxSnapshot.cosmosBank and
      preciseBankFrac == preTxSnapshot.preciseBankFrac and
      preciseBankReserve == preTxSnapshot.preciseBankReserve and
      preciseBankRemainder == preTxSnapshot.preciseBankRemainder and
      evmBalance == preTxSnapshot.evmBalance and
      tokenBal == preTxSnapshot.tokenBal and
      evmStorage == preTxSnapshot.evmStorage and
      gasUsed > preTxGasUsed
    )

  // Combined invariant
  val allInvariants: bool =
    evmCosmosBalanceParity and
    preciseBankReserveSolvency and
    tokenSupplyConserved and
    revertLeavesZeroLeak

  val inv_all: bool = allInvariants
}
