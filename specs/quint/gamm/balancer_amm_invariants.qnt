// Quint formal specification for BitBadges GAMM + PoolManager Balancer AMM
//
// Models a 50/50 Balancer AMM pool (x/gamm + x/poolmanager) with:
//   - Taker fee deduction routed to takerFeePool (x/poolmanager)
//   - Swap fee retained inside pool reserves (x/gamm)
//   - Integer floor rounding on swap outputs and LP exits
//   - Integer ceiling rounding on proportional LP joins (matching MulDecRoundUp)
//   - Atomic join-then-exit round-trip safety check
//
// Implementation correspondence (36-decimal directional BigDec arithmetic):
//   In x/gamm/poolmodels/balancer, the constant-function invariant
//     balUnknown * |1 - (balFixedBefore / balFixedAfter)^(wFixed / wUnknown)|
//   is evaluated in 36-decimal osmomath.BigDec precision with directional rounding
//   at every intermediate quotient, exponent, power, and fee adjustment so the
//   on-chain fixed-point computation preserves the exact-arithmetic invariants
//   modeled below even for large reserves (up to 10^27+ base units):
//     - Pool outputs (CalcOutAmtGivenIn, single-asset JoinPool shares out):
//       round strictly DOWN (<= exact real value), with exact algebraic floor
//       for equal-weight swaps: floor(balOut * inAfterFee / (balIn + inAfterFee)).
//     - Required pool inputs (CalcInAmtGivenOut, single-asset exact-shares-out
//       token in, ExitSwapExactAmountOut shares in):
//       round strictly UP (>= exact real value) before final integer Ceil().
//
// Invariants verified:
//   1. bankSupplyConserved: total A and B across users + pool + takerFeePool == initial supply
//   2. lpSupplyConserved: sum(user lpShares) == totalShares
//   3. reservesPositive: pool reserves > 0 whenever totalShares > 0
//   4. constantProductNonDecreasing: reserveA * reserveB never decreases across any swap
//   5. noFreeLunchOnRoundTrip: immediate join -> exit never yields more A, B, or A+B than deposited
module balancer_amm_invariants {
  // === TYPES ===
  type Address = str
  type TakerFeePool = { a: int, b: int }

  // === CONSTANTS ===
  pure val USERS = Set("alice", "bob", "carol")

  // Initial balances (9-decimal ubadge / paired asset base units scaled for tractable exploration)
  pure val INIT_POOL_A = 10000
  pure val INIT_POOL_B = 10000
  pure val INIT_USER_A = 5000
  pure val INIT_USER_B = 5000
  pure val INIT_SHARES = 10000

  pure val TOTAL_SUPPLY_A = INIT_POOL_A + 3 * INIT_USER_A
  pure val TOTAL_SUPPLY_B = INIT_POOL_B + 3 * INIT_USER_B

  // Fee parameters in basis points (10000 = 100%)
  pure val FEE_DENOM = 10000
  pure val TAKER_FEE_BPS = 10   // 0.10% taker fee routed to takerFeePool
  pure val SWAP_FEE_BPS = 30    // 0.30% swap fee retained in pool reserves

  // === PURE HELPERS ===

  // Ceiling integer division for non-negative numerator and positive denominator
  pure def ceilDiv(num: int, den: int): int =
    (num + den - 1) / den

  // Compute taker fee (floor) and amount entering the pool
  pure def calcTakerFee(amountIn: int): int =
    (amountIn * TAKER_FEE_BPS) / FEE_DENOM

  // Compute swap output for 50/50 constant-product pool with swap fee and floor rounding:
  //   effectiveIn = floor(inAfterTaker * (FEE_DENOM - SWAP_FEE_BPS) / FEE_DENOM)
  //   amountOut   = floor(reserveOut * effectiveIn / (reserveIn + effectiveIn))
  pure def calcSwapOut(reserveIn: int, reserveOut: int, inAfterTaker: int): int =
    val effectiveIn = (inAfterTaker * (FEE_DENOM - SWAP_FEE_BPS)) / FEE_DENOM
    (reserveOut * effectiveIn) / (reserveIn + effectiveIn)

  // === STATE ===
  var poolReserveA: int
  var poolReserveB: int
  var userBalA: Address -> int
  var userBalB: Address -> int
  var lpShares: Address -> int
  var totalShares: int
  var takerFeePool: TakerFeePool

  // Verification ghost state for step-level properties
  var lastActionWasSwap: bool
  var prevK: int
  var lastRoundTripGainA: int
  var lastRoundTripGainB: int
  var lastRoundTripNetGain: int

  // === INITIALIZATION ===
  action init = all {
    poolReserveA' = INIT_POOL_A,
    poolReserveB' = INIT_POOL_B,
    userBalA' = USERS.mapBy(_ => INIT_USER_A),
    userBalB' = USERS.mapBy(_ => INIT_USER_B),
    lpShares' = USERS.mapBy(u => if (u == "alice") INIT_SHARES else 0),
    totalShares' = INIT_SHARES,
    takerFeePool' = { a: 0, b: 0 },
    lastActionWasSwap' = false,
    prevK' = INIT_POOL_A * INIT_POOL_B,
    lastRoundTripGainA' = 0,
    lastRoundTripGainB' = 0,
    lastRoundTripNetGain' = 0
  }

  // === ACTIONS ===

  // Swap exact amount of token A for token B
  action swapAForB(user: Address, amountIn: int): bool =
    val takerFee = calcTakerFee(amountIn)
    val inAfterTaker = amountIn - takerFee
    val amountOut = calcSwapOut(poolReserveA, poolReserveB, inAfterTaker)
    all {
      amountIn > 0,
      inAfterTaker > 0,
      poolReserveA > 0,
      poolReserveB > 0,
      userBalA.get(user) >= amountIn,
      amountOut > 0,
      amountOut < poolReserveB,

      userBalA' = userBalA.set(user, userBalA.get(user) - amountIn),
      userBalB' = userBalB.set(user, userBalB.get(user) + amountOut),
      takerFeePool' = { a: takerFeePool.a + takerFee, b: takerFeePool.b },
      poolReserveA' = poolReserveA + inAfterTaker,
      poolReserveB' = poolReserveB - amountOut,

      lastActionWasSwap' = true,
      prevK' = poolReserveA * poolReserveB,

      // Unchanged
      lpShares' = lpShares,
      totalShares' = totalShares,
      lastRoundTripGainA' = lastRoundTripGainA,
      lastRoundTripGainB' = lastRoundTripGainB,
      lastRoundTripNetGain' = lastRoundTripNetGain
    }

  // Swap exact amount of token B for token A
  action swapBForA(user: Address, amountIn: int): bool =
    val takerFee = calcTakerFee(amountIn)
    val inAfterTaker = amountIn - takerFee
    val amountOut = calcSwapOut(poolReserveB, poolReserveA, inAfterTaker)
    all {
      amountIn > 0,
      inAfterTaker > 0,
      poolReserveA > 0,
      poolReserveB > 0,
      userBalB.get(user) >= amountIn,
      amountOut > 0,
      amountOut < poolReserveA,

      userBalB' = userBalB.set(user, userBalB.get(user) - amountIn),
      userBalA' = userBalA.set(user, userBalA.get(user) + amountOut),
      takerFeePool' = { a: takerFeePool.a, b: takerFeePool.b + takerFee },
      poolReserveB' = poolReserveB + inAfterTaker,
      poolReserveA' = poolReserveA - amountOut,

      lastActionWasSwap' = true,
      prevK' = poolReserveA * poolReserveB,

      // Unchanged
      lpShares' = lpShares,
      totalShares' = totalShares,
      lastRoundTripGainA' = lastRoundTripGainA,
      lastRoundTripGainB' = lastRoundTripGainB,
      lastRoundTripNetGain' = lastRoundTripNetGain
    }

  // Proportional joinPool: mint sharesOut by depositing ceiling-rounded shares of A and B
  action joinPool(user: Address, sharesOut: int): bool =
    val reqA = ceilDiv(poolReserveA * sharesOut, totalShares)
    val reqB = ceilDiv(poolReserveB * sharesOut, totalShares)
    all {
      sharesOut > 0,
      totalShares > 0,
      reqA > 0,
      reqB > 0,
      userBalA.get(user) >= reqA,
      userBalB.get(user) >= reqB,

      userBalA' = userBalA.set(user, userBalA.get(user) - reqA),
      userBalB' = userBalB.set(user, userBalB.get(user) - reqB),
      poolReserveA' = poolReserveA + reqA,
      poolReserveB' = poolReserveB + reqB,
      lpShares' = lpShares.set(user, lpShares.get(user) + sharesOut),
      totalShares' = totalShares + sharesOut,

      lastActionWasSwap' = false,
      prevK' = poolReserveA * poolReserveB,

      // Unchanged
      takerFeePool' = takerFeePool,
      lastRoundTripGainA' = lastRoundTripGainA,
      lastRoundTripGainB' = lastRoundTripGainB,
      lastRoundTripNetGain' = lastRoundTripNetGain
    }

  // Proportional exitPool: burn sharesIn and withdraw floor-rounded shares of A and B
  action exitPool(user: Address, sharesIn: int): bool =
    val outA = (poolReserveA * sharesIn) / totalShares
    val outB = (poolReserveB * sharesIn) / totalShares
    all {
      sharesIn > 0,
      totalShares > sharesIn, // Maintain strictly positive remaining pool liquidity
      lpShares.get(user) >= sharesIn,
      outA > 0,
      outB > 0,
      outA < poolReserveA,
      outB < poolReserveB,

      userBalA' = userBalA.set(user, userBalA.get(user) + outA),
      userBalB' = userBalB.set(user, userBalB.get(user) + outB),
      poolReserveA' = poolReserveA - outA,
      poolReserveB' = poolReserveB - outB,
      lpShares' = lpShares.set(user, lpShares.get(user) - sharesIn),
      totalShares' = totalShares - sharesIn,

      lastActionWasSwap' = false,
      prevK' = poolReserveA * poolReserveB,

      // Unchanged
      takerFeePool' = takerFeePool,
      lastRoundTripGainA' = lastRoundTripGainA,
      lastRoundTripGainB' = lastRoundTripGainB,
      lastRoundTripNetGain' = lastRoundTripNetGain
    }

  // Atomic immediate join -> exit round trip to verify zero rounding arbitrage ("no free lunch")
  action joinThenExitNoFreeLunch(user: Address, sharesDelta: int): bool =
    val depositA = ceilDiv(poolReserveA * sharesDelta, totalShares)
    val depositB = ceilDiv(poolReserveB * sharesDelta, totalShares)
    val midReserveA = poolReserveA + depositA
    val midReserveB = poolReserveB + depositB
    val midShares = totalShares + sharesDelta
    val withdrawA = (midReserveA * sharesDelta) / midShares
    val withdrawB = (midReserveB * sharesDelta) / midShares
    all {
      sharesDelta > 0,
      totalShares > 0,
      depositA > 0,
      depositB > 0,
      userBalA.get(user) >= depositA,
      userBalB.get(user) >= depositB,
      withdrawA > 0,
      withdrawB > 0,
      withdrawA < midReserveA,
      withdrawB < midReserveB,

      // Net effect of join followed immediately by exit
      userBalA' = userBalA.set(user, userBalA.get(user) - depositA + withdrawA),
      userBalB' = userBalB.set(user, userBalB.get(user) - depositB + withdrawB),
      poolReserveA' = midReserveA - withdrawA,
      poolReserveB' = midReserveB - withdrawB,

      lastActionWasSwap' = false,
      prevK' = poolReserveA * poolReserveB,
      lastRoundTripGainA' = withdrawA - depositA,
      lastRoundTripGainB' = withdrawB - depositB,
      lastRoundTripNetGain' = (withdrawA + withdrawB) - (depositA + depositB),

      // Shares return to exact pre-roundtrip value
      lpShares' = lpShares,
      totalShares' = totalShares,
      takerFeePool' = takerFeePool
    }

  // === STEP ===
  action step = any {
    nondet u1 = USERS.oneOf()
    nondet amt1 = 10.to(1500).oneOf()
    swapAForB(u1, amt1),

    nondet u2 = USERS.oneOf()
    nondet amt2 = 10.to(1500).oneOf()
    swapBForA(u2, amt2),

    nondet u3 = USERS.oneOf()
    nondet sJoin = 1.to(2000).oneOf()
    joinPool(u3, sJoin),

    nondet u4 = USERS.oneOf()
    nondet sExit = 1.to(2000).oneOf()
    exitPool(u4, sExit),

    nondet u5 = USERS.oneOf()
    nondet sRT = 1.to(2000).oneOf()
    joinThenExitNoFreeLunch(u5, sRT)
  }

  // === INVARIANTS ===

  // 1. Bank supply conservation: total A and B across users + pool + takerFeePool is invariant
  val bankSupplyConserved: bool =
    val sumA = USERS.fold(0, (acc, u) => acc + userBalA.get(u))
    val sumB = USERS.fold(0, (acc, u) => acc + userBalB.get(u))
    (sumA + poolReserveA + takerFeePool.a == TOTAL_SUPPLY_A) and
    (sumB + poolReserveB + takerFeePool.b == TOTAL_SUPPLY_B) and
    USERS.forall(u => userBalA.get(u) >= 0 and userBalB.get(u) >= 0) and
    takerFeePool.a >= 0 and
    takerFeePool.b >= 0

  // 2. LP share supply conservation: sum of all user LP shares equals totalShares
  val lpSupplyConserved: bool =
    USERS.forall(u => lpShares.get(u) >= 0) and
    totalShares >= 0 and
    USERS.fold(0, (acc, u) => acc + lpShares.get(u)) == totalShares

  // 3. Pool reserves strictly positive whenever totalShares > 0
  val reservesPositive: bool =
    (totalShares > 0) implies (poolReserveA > 0 and poolReserveB > 0)

  // 4. Constant-product invariant: reserveA * reserveB never decreases across any swap
  val constantProductNonDecreasing: bool =
    lastActionWasSwap implies (poolReserveA * poolReserveB >= prevK)

  // 5. No free lunch on immediate join -> exit round trip
  val noFreeLunchOnRoundTrip: bool =
    lastRoundTripGainA <= 0 and
    lastRoundTripGainB <= 0 and
    lastRoundTripNetGain <= 0

  // Combined invariant
  val allInvariants: bool =
    bankSupplyConserved and
    lpSupplyConserved and
    reservesPositive and
    constantProductNonDecreasing and
    noFreeLunchOnRoundTrip

  val inv_all: bool = allInvariants
}
