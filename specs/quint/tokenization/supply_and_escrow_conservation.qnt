// Quint formal specification for BitBadges tokenization supply conservation
// and backed/wrapper path escrow solvency.
//
// Models both:
//   1. Standard + CosmosCoinWrapperPath collections:
//      - Minting increases recipient balance and TotalAddress supply (bounded by MAX_SUPPLY)
//      - User transfers and burns conserve TotalAddress supply
//      - Wrapping escrows tokenization tokens into wrapperEscrow and mints wrapped bank coins
//      - Unwrapping burns wrapped bank coins and releases escrowed tokenization tokens
//      - DeleteCollection is only permitted when wrapperEscrow == 0
//   2. CosmosCoinBackedPath collections:
//      - Unbacking deposits real bank coins into backedEscrow and increases backed circulating supply
//      - Backed transfers conserve backed circulating supply
//      - Backing burns backed tokens and withdraws real bank coins from backedEscrow
//      - DeleteCollection is only permitted when backedCirculating == 0
module supply_and_escrow_conservation {
  // === TYPES ===
  type Address = str

  // === CONSTANTS ===
  pure val USERS = Set("alice", "bob", "carol")
  pure val INITIAL_BANK_PER_USER = 1000
  pure val INITIAL_TOTAL_BANK = 3000
  pure val MAX_SUPPLY = 500
  pure val WRAP_RATIO = 10   // 10 wrapped bank units per 1 tokenization token
  pure val BACK_RATIO = 5    // 5 backing bank units per 1 backed token

  // === STATE ===

  // Standard + wrapper collection state
  var stdBalances: Address -> int
  var burnBalance: int
  var wrapperEscrow: int
  var totalSupply: int
  var wrappedBankBalances: Address -> int
  var wrapCollectionDeleted: bool

  // Backed collection state
  var backedBalances: Address -> int
  var backedCirculating: int
  var backedEscrowBank: int
  var backedCollectionDeleted: bool

  // Native bank balances (e.g. ubadge)
  var bankBalances: Address -> int

  // === INITIALIZATION ===
  action init = all {
    stdBalances' = USERS.mapBy(_ => 0),
    burnBalance' = 0,
    wrapperEscrow' = 0,
    totalSupply' = 0,
    wrappedBankBalances' = USERS.mapBy(_ => 0),
    wrapCollectionDeleted' = false,
    backedBalances' = USERS.mapBy(_ => 0),
    backedCirculating' = 0,
    backedEscrowBank' = 0,
    backedCollectionDeleted' = false,
    bankBalances' = USERS.mapBy(_ => INITIAL_BANK_PER_USER)
  }

  // === STANDARD + WRAPPER COLLECTION ACTIONS ===

  // Mint tokens from Mint -> recipient (enforcing MaxSupplyPerId)
  action mintStd(toAddr: Address, amount: int): bool = all {
    not(wrapCollectionDeleted),
    amount > 0,
    totalSupply + amount <= MAX_SUPPLY,
    stdBalances' = stdBalances.set(toAddr, stdBalances.get(toAddr) + amount),
    totalSupply' = totalSupply + amount,
    // Unchanged
    burnBalance' = burnBalance,
    wrapperEscrow' = wrapperEscrow,
    wrappedBankBalances' = wrappedBankBalances,
    wrapCollectionDeleted' = wrapCollectionDeleted,
    backedBalances' = backedBalances,
    backedCirculating' = backedCirculating,
    backedEscrowBank' = backedEscrowBank,
    backedCollectionDeleted' = backedCollectionDeleted,
    bankBalances' = bankBalances
  }

  // User-to-user transfer in standard collection
  action transferStd(fromAddr: Address, toAddr: Address, amount: int): bool = all {
    not(wrapCollectionDeleted),
    amount > 0,
    fromAddr != toAddr,
    stdBalances.get(fromAddr) >= amount,
    stdBalances' = stdBalances
      .set(fromAddr, stdBalances.get(fromAddr) - amount)
      .set(toAddr, stdBalances.get(toAddr) + amount),
    // Unchanged
    burnBalance' = burnBalance,
    wrapperEscrow' = wrapperEscrow,
    totalSupply' = totalSupply,
    wrappedBankBalances' = wrappedBankBalances,
    wrapCollectionDeleted' = wrapCollectionDeleted,
    backedBalances' = backedBalances,
    backedCirculating' = backedCirculating,
    backedEscrowBank' = backedEscrowBank,
    backedCollectionDeleted' = backedCollectionDeleted,
    bankBalances' = bankBalances
  }

  // Burn tokens by transferring to burn address (still tracked in TotalAddress)
  action burnStd(fromAddr: Address, amount: int): bool = all {
    not(wrapCollectionDeleted),
    amount > 0,
    stdBalances.get(fromAddr) >= amount,
    stdBalances' = stdBalances.set(fromAddr, stdBalances.get(fromAddr) - amount),
    burnBalance' = burnBalance + amount,
    // Unchanged
    wrapperEscrow' = wrapperEscrow,
    totalSupply' = totalSupply,
    wrappedBankBalances' = wrappedBankBalances,
    wrapCollectionDeleted' = wrapCollectionDeleted,
    backedBalances' = backedBalances,
    backedCirculating' = backedCirculating,
    backedEscrowBank' = backedEscrowBank,
    backedCollectionDeleted' = backedCollectionDeleted,
    bankBalances' = bankBalances
  }

  // Wrap tokenization tokens -> escrow in wrapper path & mint wrapped bank coins
  action wrapTokens(user: Address, amount: int): bool = all {
    not(wrapCollectionDeleted),
    amount > 0,
    stdBalances.get(user) >= amount,
    stdBalances' = stdBalances.set(user, stdBalances.get(user) - amount),
    wrapperEscrow' = wrapperEscrow + amount,
    wrappedBankBalances' = wrappedBankBalances.set(
      user,
      wrappedBankBalances.get(user) + amount * WRAP_RATIO
    ),
    // Unchanged
    burnBalance' = burnBalance,
    totalSupply' = totalSupply,
    wrapCollectionDeleted' = wrapCollectionDeleted,
    backedBalances' = backedBalances,
    backedCirculating' = backedCirculating,
    backedEscrowBank' = backedEscrowBank,
    backedCollectionDeleted' = backedCollectionDeleted,
    bankBalances' = bankBalances
  }

  // Transfer wrapped bank coins between users (e.g. via x/bank, x/sendmanager, or GAMM)
  action transferWrappedBank(fromAddr: Address, toAddr: Address, coinAmt: int): bool = all {
    coinAmt > 0,
    fromAddr != toAddr,
    wrappedBankBalances.get(fromAddr) >= coinAmt,
    wrappedBankBalances' = wrappedBankBalances
      .set(fromAddr, wrappedBankBalances.get(fromAddr) - coinAmt)
      .set(toAddr, wrappedBankBalances.get(toAddr) + coinAmt),
    // Unchanged
    stdBalances' = stdBalances,
    burnBalance' = burnBalance,
    wrapperEscrow' = wrapperEscrow,
    totalSupply' = totalSupply,
    wrapCollectionDeleted' = wrapCollectionDeleted,
    backedBalances' = backedBalances,
    backedCirculating' = backedCirculating,
    backedEscrowBank' = backedEscrowBank,
    backedCollectionDeleted' = backedCollectionDeleted,
    bankBalances' = bankBalances
  }

  // Unwrap wrapped bank coins -> burn bank coins & release tokens from wrapper escrow
  action unwrapTokens(user: Address, amount: int): bool =
    val coinCost = amount * WRAP_RATIO
    all {
      not(wrapCollectionDeleted),
      amount > 0,
      wrapperEscrow >= amount,
      wrappedBankBalances.get(user) >= coinCost,
      wrapperEscrow' = wrapperEscrow - amount,
      stdBalances' = stdBalances.set(user, stdBalances.get(user) + amount),
      wrappedBankBalances' = wrappedBankBalances.set(
        user,
        wrappedBankBalances.get(user) - coinCost
      ),
      // Unchanged
      burnBalance' = burnBalance,
      totalSupply' = totalSupply,
      wrapCollectionDeleted' = wrapCollectionDeleted,
      backedBalances' = backedBalances,
      backedCirculating' = backedCirculating,
      backedEscrowBank' = backedEscrowBank,
      backedCollectionDeleted' = backedCollectionDeleted,
      bankBalances' = bankBalances
    }

  // Delete wrapper collection — strictly guarded by zero escrowed wrapper supply
  action deleteWrapCollection: bool = all {
    not(wrapCollectionDeleted),
    wrapperEscrow == 0,
    wrapCollectionDeleted' = true,
    // Purge collection balances on deletion
    stdBalances' = USERS.mapBy(_ => 0),
    burnBalance' = 0,
    totalSupply' = 0,
    // Unchanged
    wrapperEscrow' = wrapperEscrow,
    wrappedBankBalances' = wrappedBankBalances,
    backedBalances' = backedBalances,
    backedCirculating' = backedCirculating,
    backedEscrowBank' = backedEscrowBank,
    backedCollectionDeleted' = backedCollectionDeleted,
    bankBalances' = bankBalances
  }

  // === BACKED COLLECTION ACTIONS ===

  // Unback: deposit bank coins into backed escrow, issue backed tokens
  action unbackTokens(user: Address, amount: int): bool =
    val coinCost = amount * BACK_RATIO
    all {
      not(backedCollectionDeleted),
      amount > 0,
      bankBalances.get(user) >= coinCost,
      bankBalances' = bankBalances.set(user, bankBalances.get(user) - coinCost),
      backedEscrowBank' = backedEscrowBank + coinCost,
      backedBalances' = backedBalances.set(user, backedBalances.get(user) + amount),
      backedCirculating' = backedCirculating + amount,
      // Unchanged
      stdBalances' = stdBalances,
      burnBalance' = burnBalance,
      wrapperEscrow' = wrapperEscrow,
      totalSupply' = totalSupply,
      wrappedBankBalances' = wrappedBankBalances,
      wrapCollectionDeleted' = wrapCollectionDeleted,
      backedCollectionDeleted' = backedCollectionDeleted
    }

  // Transfer backed tokens between users
  action transferBacked(fromAddr: Address, toAddr: Address, amount: int): bool = all {
    not(backedCollectionDeleted),
    amount > 0,
    fromAddr != toAddr,
    backedBalances.get(fromAddr) >= amount,
    backedBalances' = backedBalances
      .set(fromAddr, backedBalances.get(fromAddr) - amount)
      .set(toAddr, backedBalances.get(toAddr) + amount),
    // Unchanged
    stdBalances' = stdBalances,
    burnBalance' = burnBalance,
    wrapperEscrow' = wrapperEscrow,
    totalSupply' = totalSupply,
    wrappedBankBalances' = wrappedBankBalances,
    wrapCollectionDeleted' = wrapCollectionDeleted,
    backedCirculating' = backedCirculating,
    backedEscrowBank' = backedEscrowBank,
    backedCollectionDeleted' = backedCollectionDeleted,
    bankBalances' = bankBalances
  }

  // Back: redeem backed tokens for bank coins from backed escrow
  action backTokens(user: Address, amount: int): bool =
    val coinOut = amount * BACK_RATIO
    all {
      not(backedCollectionDeleted),
      amount > 0,
      backedBalances.get(user) >= amount,
      backedCirculating >= amount,
      backedEscrowBank >= coinOut,
      backedBalances' = backedBalances.set(user, backedBalances.get(user) - amount),
      backedCirculating' = backedCirculating - amount,
      backedEscrowBank' = backedEscrowBank - coinOut,
      bankBalances' = bankBalances.set(user, bankBalances.get(user) + coinOut),
      // Unchanged
      stdBalances' = stdBalances,
      burnBalance' = burnBalance,
      wrapperEscrow' = wrapperEscrow,
      totalSupply' = totalSupply,
      wrappedBankBalances' = wrappedBankBalances,
      wrapCollectionDeleted' = wrapCollectionDeleted,
      backedCollectionDeleted' = backedCollectionDeleted
    }

  // Delete backed collection — strictly guarded by zero circulating backed supply
  action deleteBackedCollection: bool = all {
    not(backedCollectionDeleted),
    backedCirculating == 0,
    backedCollectionDeleted' = true,
    // Unchanged
    stdBalances' = stdBalances,
    burnBalance' = burnBalance,
    wrapperEscrow' = wrapperEscrow,
    totalSupply' = totalSupply,
    wrappedBankBalances' = wrappedBankBalances,
    wrapCollectionDeleted' = wrapCollectionDeleted,
    backedBalances' = backedBalances,
    backedCirculating' = backedCirculating,
    backedEscrowBank' = backedEscrowBank,
    bankBalances' = bankBalances
  }

  // === STEP ===
  action step = any {
    nondet u1 = USERS.oneOf()
    nondet a1 = 1.to(50).oneOf()
    mintStd(u1, a1),

    nondet f1 = USERS.oneOf()
    nondet t1 = USERS.oneOf()
    nondet a2 = 1.to(30).oneOf()
    transferStd(f1, t1, a2),

    nondet u2 = USERS.oneOf()
    nondet a3 = 1.to(20).oneOf()
    burnStd(u2, a3),

    nondet u3 = USERS.oneOf()
    nondet a4 = 1.to(25).oneOf()
    wrapTokens(u3, a4),

    nondet f2 = USERS.oneOf()
    nondet t2 = USERS.oneOf()
    nondet c1 = 1.to(100).oneOf()
    transferWrappedBank(f2, t2, c1),

    nondet u4 = USERS.oneOf()
    nondet a5 = 1.to(25).oneOf()
    unwrapTokens(u4, a5),

    deleteWrapCollection,

    nondet u5 = USERS.oneOf()
    nondet a6 = 1.to(40).oneOf()
    unbackTokens(u5, a6),

    nondet f3 = USERS.oneOf()
    nondet t3 = USERS.oneOf()
    nondet a7 = 1.to(30).oneOf()
    transferBacked(f3, t3, a7),

    nondet u6 = USERS.oneOf()
    nondet a8 = 1.to(40).oneOf()
    backTokens(u6, a8),

    deleteBackedCollection
  }

  // === INVARIANTS ===

  // 1. All balances and escrows are strictly non-negative
  val inv_no_negative_balances: bool =
    USERS.forall(u =>
      stdBalances.get(u) >= 0 and
      wrappedBankBalances.get(u) >= 0 and
      backedBalances.get(u) >= 0 and
      bankBalances.get(u) >= 0
    ) and
    burnBalance >= 0 and
    wrapperEscrow >= 0 and
    totalSupply >= 0 and
    backedCirculating >= 0 and
    backedEscrowBank >= 0

  // 2. Standard collection supply conservation: sum(holders + burn + wrapperEscrow) == totalSupply <= MAX_SUPPLY
  val inv_standard_supply_conservation: bool =
    val userSum = USERS.fold(0, (acc, u) => acc + stdBalances.get(u))
    (userSum + burnBalance + wrapperEscrow == totalSupply) and
    (totalSupply <= MAX_SUPPLY)

  // 3. Wrapper escrow exact parity: escrowed tokens * WRAP_RATIO == sum(wrapped bank coins)
  val inv_wrapper_escrow_exact_parity: bool =
    val wrappedBankSupply = USERS.fold(0, (acc, u) => acc + wrappedBankBalances.get(u))
    wrapperEscrow * WRAP_RATIO == wrappedBankSupply

  // 4. Backed collection circulating conservation: sum(backed holder balances) == backedCirculating
  val inv_backed_circulating_conservation: bool =
    USERS.fold(0, (acc, u) => acc + backedBalances.get(u)) == backedCirculating

  // 5. Backed escrow solvency: escrow bank balance >= backedCirculating * BACK_RATIO
  val inv_backed_escrow_solvency: bool =
    backedEscrowBank >= backedCirculating * BACK_RATIO

  // 6. Native bank coin conservation across users and backed escrow
  val inv_bank_coin_conservation: bool =
    USERS.fold(0, (acc, u) => acc + bankBalances.get(u)) + backedEscrowBank == INITIAL_TOTAL_BANK

  // 7. Deleted collections never strand escrowed wrapper or backed value
  val inv_deleted_collections_have_no_stranded_escrow: bool =
    val wrappedBankSupply = USERS.fold(0, (acc, u) => acc + wrappedBankBalances.get(u))
    (wrapCollectionDeleted implies (wrapperEscrow == 0 and wrappedBankSupply == 0)) and
    (backedCollectionDeleted implies backedCirculating == 0)

  // Combined invariant
  val inv_all: bool =
    inv_no_negative_balances and
    inv_standard_supply_conservation and
    inv_wrapper_escrow_exact_parity and
    inv_backed_circulating_conservation and
    inv_backed_escrow_solvency and
    inv_bank_coin_conservation and
    inv_deleted_collections_have_no_stranded_escrow
}
