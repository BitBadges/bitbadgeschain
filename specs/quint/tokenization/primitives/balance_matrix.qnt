// Composable Quint Primitive 2: 2D Token Balance Matrix Ledger
//
// Models x/tokenization's 2D `(holder, tokenId, ownershipTime) -> amount` ledger
// with special protocol addresses (`Mint`, `Total`, `Burn`) and `MaxSupplyPerId`.
//
// Exports:
//   - `balance_matrix_core`: pure functional ledger types, transitions, and invariant
//     predicates (imported by `composed_tokenization.qnt`).
//   - `balance_matrix`: standalone state machine proving supply conservation
//     (`sum(holders) == Total`), non-negativity, `Mint` never stores balance,
//     self-transfer conservation, and `MaxSupplyPerId` bound.

module balance_matrix_core {
  // === TYPES ===
  type Holder = str
  type TokenId = int
  type TimeSlot = int
  type CellKey = (TokenId, TimeSlot)

  type BalanceLedger = {
    holders: Holder -> (CellKey -> int),
    total: CellKey -> int,
    maxSupplyPerId: int
  }

  // === CONSTANTS ===
  pure val MINT_ADDR = "Mint"
  pure val TOTAL_ADDR = "Total"
  pure val BURN_ADDR = "Burn"

  // === PURE LEDGER CONSTRUCTORS & QUERIES ===

  pure def zeroCellMap(cells: Set[CellKey]): CellKey -> int =
    cells.mapBy(_ => 0)

  pure def emptyLedger(addrs: Set[Holder], cells: Set[CellKey], maxSupply: int): BalanceLedger = {
    holders: addrs.exclude(Set(MINT_ADDR, TOTAL_ADDR)).mapBy(_ => zeroCellMap(cells)),
    total: zeroCellMap(cells),
    maxSupplyPerId: maxSupply
  }

  pure def holderBalanceOf(ledger: BalanceLedger, h: Holder, cell: CellKey): int =
    if (h.in(ledger.holders.keys())) ledger.holders.get(h).get(cell) else 0

  pure def totalSupplyOf(ledger: BalanceLedger, cell: CellKey): int =
    ledger.total.get(cell)

  pure def sumHoldersAtCell(ledger: BalanceLedger, cell: CellKey): int =
    ledger.holders.keys().fold(0, (acc, h) => acc + ledger.holders.get(h).get(cell))

  // === PURE TRANSITION GUARDS & MUTATORS ===

  pure def canApplyMint(ledger: BalanceLedger, toAddr: Holder, cell: CellKey, amt: int): bool =
    amt > 0 and
    toAddr != MINT_ADDR and
    toAddr != TOTAL_ADDR and
    toAddr.in(ledger.holders.keys()) and
    cell.in(ledger.total.keys()) and
    (ledger.maxSupplyPerId == 0 or ledger.total.get(cell) + amt <= ledger.maxSupplyPerId)

  pure def applyMint(ledger: BalanceLedger, toAddr: Holder, cell: CellKey, amt: int): BalanceLedger =
    val currH = ledger.holders.get(toAddr)
    val nextH = currH.set(cell, currH.get(cell) + amt)
    {
      holders: ledger.holders.set(toAddr, nextH),
      total: ledger.total.set(cell, ledger.total.get(cell) + amt),
      maxSupplyPerId: ledger.maxSupplyPerId
    }

  pure def canApplyTransfer(
    ledger: BalanceLedger,
    fromAddr: Holder,
    toAddr: Holder,
    cell: CellKey,
    amt: int
  ): bool =
    amt > 0 and
    fromAddr != MINT_ADDR and
    fromAddr != TOTAL_ADDR and
    toAddr != MINT_ADDR and
    toAddr != TOTAL_ADDR and
    fromAddr.in(ledger.holders.keys()) and
    toAddr.in(ledger.holders.keys()) and
    cell.in(ledger.total.keys()) and
    ledger.holders.get(fromAddr).get(cell) >= amt

  // Handles both distinct-holder transfers AND self-transfers (fromAddr == toAddr)
  pure def applyTransfer(
    ledger: BalanceLedger,
    fromAddr: Holder,
    toAddr: Holder,
    cell: CellKey,
    amt: int
  ): BalanceLedger =
    if (fromAddr == toAddr) {
      // Self-transfer deducts then re-credits the same holder: net zero, total unchanged
      ledger
    } else {
      val fromMap = ledger.holders.get(fromAddr)
      val toMap = ledger.holders.get(toAddr)
      val nextHolders = ledger.holders
        .set(fromAddr, fromMap.set(cell, fromMap.get(cell) - amt))
        .set(toAddr, toMap.set(cell, toMap.get(cell) + amt))
      {
        holders: nextHolders,
        total: ledger.total,
        maxSupplyPerId: ledger.maxSupplyPerId
      }
    }

  pure def canApplyBurn(ledger: BalanceLedger, fromAddr: Holder, cell: CellKey, amt: int): bool =
    fromAddr != BURN_ADDR and canApplyTransfer(ledger, fromAddr, BURN_ADDR, cell, amt)

  // Burning transfers tokens into BURN_ADDR (conserving TotalAddress supply, matching x/tokenization)
  pure def applyBurn(ledger: BalanceLedger, fromAddr: Holder, cell: CellKey, amt: int): BalanceLedger =
    applyTransfer(ledger, fromAddr, BURN_ADDR, cell, amt)

  // === PURE INVARIANT PREDICATES ===

  pure def inv_ledger_non_negative(ledger: BalanceLedger, cells: Set[CellKey]): bool =
    ledger.holders.keys().forall(h =>
      cells.forall(c => ledger.holders.get(h).get(c) >= 0)
    ) and cells.forall(c => ledger.total.get(c) >= 0)

  pure def inv_ledger_mint_never_stored(ledger: BalanceLedger): bool =
    not(MINT_ADDR.in(ledger.holders.keys())) and not(TOTAL_ADDR.in(ledger.holders.keys()))

  pure def inv_ledger_sum_equals_total(ledger: BalanceLedger, cells: Set[CellKey]): bool =
    cells.forall(c => sumHoldersAtCell(ledger, c) == ledger.total.get(c))

  pure def inv_ledger_max_supply(ledger: BalanceLedger, cells: Set[CellKey]): bool =
    ledger.maxSupplyPerId == 0 or cells.forall(c => ledger.total.get(c) <= ledger.maxSupplyPerId)

  pure def inv_ledger_all(ledger: BalanceLedger, cells: Set[CellKey]): bool =
    inv_ledger_non_negative(ledger, cells) and
    inv_ledger_mint_never_stored(ledger) and
    inv_ledger_sum_equals_total(ledger, cells) and
    inv_ledger_max_supply(ledger, cells)
}

module balance_matrix {
  import balance_matrix_core.*

  pure val USERS = Set("alice", "bob", "carol")
  pure val ALL_HOLDERS = USERS.union(Set(BURN_ADDR))
  pure val TOKEN_IDS = Set(1, 2)
  pure val TIME_SLOTS = Set(1, 2)
  pure val CELLS = tuples(TOKEN_IDS, TIME_SLOTS)
  pure val MAX_SUPPLY = 100

  // === STATE ===
  var ledger: BalanceLedger
  var lastOp: str
  var selfTransferPreBalance: int
  var selfTransferPostBalance: int

  // === INITIALIZATION ===
  action init = all {
    ledger' = emptyLedger(ALL_HOLDERS, CELLS, MAX_SUPPLY),
    lastOp' = "init",
    selfTransferPreBalance' = 0,
    selfTransferPostBalance' = 0
  }

  // === ACTIONS ===

  action mintAction(toAddr: Holder, cell: CellKey, amt: int): bool = all {
    canApplyMint(ledger, toAddr, cell, amt),
    ledger' = applyMint(ledger, toAddr, cell, amt),
    lastOp' = "mint",
    selfTransferPreBalance' = selfTransferPreBalance,
    selfTransferPostBalance' = selfTransferPostBalance
  }

  action transferAction(fromAddr: Holder, toAddr: Holder, cell: CellKey, amt: int): bool =
    val preBal = holderBalanceOf(ledger, fromAddr, cell)
    val nextLedger = applyTransfer(ledger, fromAddr, toAddr, cell, amt)
    val postBal = holderBalanceOf(nextLedger, fromAddr, cell)
    all {
      canApplyTransfer(ledger, fromAddr, toAddr, cell, amt),
      ledger' = nextLedger,
      lastOp' = if (fromAddr == toAddr) "self_transfer" else "transfer",
      selfTransferPreBalance' = if (fromAddr == toAddr) preBal else selfTransferPreBalance,
      selfTransferPostBalance' = if (fromAddr == toAddr) postBal else selfTransferPostBalance
    }

  action burnAction(fromAddr: Holder, cell: CellKey, amt: int): bool = all {
    canApplyBurn(ledger, fromAddr, cell, amt),
    ledger' = applyBurn(ledger, fromAddr, cell, amt),
    lastOp' = "burn",
    selfTransferPreBalance' = selfTransferPreBalance,
    selfTransferPostBalance' = selfTransferPostBalance
  }

  // === STEP ===
  action step = any {
    nondet u = USERS.oneOf()
    nondet c = CELLS.oneOf()
    nondet a = 1.to(30).oneOf()
    mintAction(u, c, a),

    nondet f = USERS.oneOf()
    nondet t = USERS.oneOf()
    nondet c = CELLS.oneOf()
    nondet a = 1.to(25).oneOf()
    transferAction(f, t, c, a),

    nondet f = USERS.oneOf()
    nondet c = CELLS.oneOf()
    nondet a = 1.to(20).oneOf()
    burnAction(f, c, a)
  }

  // === INVARIANTS ===

  val inv_self_transfer_preserves_balance: bool =
    selfTransferPreBalance == selfTransferPostBalance

  val inv_all: bool =
    inv_ledger_all(ledger, CELLS) and inv_self_transfer_preserves_balance
}
