// Composable Quint Primitive 1: Discrete Interval / Range Set Algebra
//
// Models x/tokenization/types/uint_ranges.go (`UintRange`, `SortUintRangesAndMerge`,
// `RemoveUintRangeFromUintRange`, `RemoveUintRangesFromUintRanges`, `SearchUintRangesForUint`).
//
// Exports:
//   - `range_algebra_core`: pure functional types & operators (zero state vars;
//     imported by `permission_lattice.qnt` and `composed_tokenization.qnt`).
//   - `range_algebra`: standalone state machine proving canonicality, disjointness,
//     sortedness, merge idempotence, and exact membership preservation.

module range_algebra_core {
  // === TYPES ===
  type Range = {
    start: int,
    end: int
  }

  // === PURE HELPERS ===

  pure def minInt(a: int, b: int): int = if (a <= b) a else b
  pure def maxInt(a: int, b: int): int = if (a >= b) a else b

  // Valid discrete inclusive interval [start, end] with start >= 1 (BitBadges UintRange domain)
  pure def isValidRange(r: Range): bool =
    r.start >= 1 and r.start <= r.end

  // Single-interval point membership
  pure def rangeContains(r: Range, x: int): bool =
    isValidRange(r) and x >= r.start and x <= r.end

  // Range-list point membership (matches SearchUintRangesForUint)
  pure def containsPoint(rs: List[Range], x: int): bool =
    rs.foldl(false, (acc, r) => acc or rangeContains(r, x))

  // Point-set projection over a finite bounding domain [lo, hi]
  pure def rangePoints(rs: List[Range], lo: int, hi: int): Set[int] =
    lo.to(hi).filter(x => containsPoint(rs, x))

  // Lexicographic ordering on ranges: (start, end)
  pure def rangeLeq(a: Range, b: Range): bool =
    a.start < b.start or (a.start == b.start and a.end <= b.end)

  // Pure insertion into a sorted list of ranges
  pure def insertRangeSorted(sorted: List[Range], rng: Range): List[Range] =
    val stepRes = sorted.foldl(
      { out: [], inserted: false },
      (acc, curr) =>
        if (not(acc.inserted) and rangeLeq(rng, curr)) {
          { out: acc.out.append(rng).append(curr), inserted: true }
        } else {
          { out: acc.out.append(curr), inserted: acc.inserted }
        }
    )
    if (stepRes.inserted) stepRes.out else stepRes.out.append(rng)

  // Stable sort by (start, end) (matches sortUintRanges)
  pure def sortRanges(rs: List[Range]): List[Range] =
    rs.foldl([], (acc, r) => insertRangeSorted(acc, r))

  // Sort and merge overlapping OR adjacent intervals [a,b] U [b+1,c] -> [a,c]
  // (matches SortUintRangesAndMergeAdjacentAndIntersecting)
  pure def mergeRanges(rs: List[Range]): List[Range] =
    val validSorted = sortRanges(rs.select(r => isValidRange(r)))
    validSorted.foldl([], (acc, curr) =>
      if (acc.length() == 0) {
        [curr]
      } else {
        val lastIdx = acc.length() - 1
        val prev = acc[lastIdx]
        if (curr.start <= prev.end + 1) {
          val merged = { start: prev.start, end: maxInt(prev.end, curr.end) }
          acc.replaceAt(lastIdx, merged)
        } else {
          acc.append(curr)
        }
      }
    )

  // Canonical form: every range valid, strictly sorted, non-overlapping, and non-adjacent
  pure def isCanonical(rs: List[Range]): bool =
    val allValid = rs.indices().forall(i => isValidRange(rs[i]))
    val strictlySeparated = rs.indices().forall(i =>
      (i + 1 < rs.length()) implies (rs[i].end + 1 < rs[i + 1].start)
    )
    allValid and strictlySeparated

  // Pairwise intersection of two intervals
  pure def intersectTwoRanges(a: Range, b: Range): List[Range] =
    if (not(isValidRange(a)) or not(isValidRange(b))) {
      []
    } else {
      val lo = maxInt(a.start, b.start)
      val hi = minInt(a.end, b.end)
      if (lo <= hi) [{ start: lo, end: hi }] else []
    }

  // Canonical intersection of two range lists
  pure def intersectRanges(as: List[Range], bs: List[Range]): List[Range] =
    val raw = as.foldl([], (acc, a) =>
      bs.foldl(acc, (acc2, b) => acc2.concat(intersectTwoRanges(a, b)))
    )
    mergeRanges(raw)

  // Remove interval `rem` from `base` -> 0, 1, or 2 disjoint intervals
  // (matches RemoveUintRangeFromUintRange)
  pure def subtractSingleRange(base: Range, rem: Range): List[Range] =
    if (not(isValidRange(base))) {
      []
    } else if (not(isValidRange(rem)) or rem.end < base.start or rem.start > base.end) {
      [base]
    } else if (rem.start <= base.start and rem.end >= base.end) {
      []
    } else {
      val leftPart = if (rem.start > base.start) [{ start: base.start, end: rem.start - 1 }] else []
      val rightPart = if (rem.end < base.end) [{ start: rem.end + 1, end: base.end }] else []
      leftPart.concat(rightPart)
    }

  // Canonical set difference `base \ toRemove`
  // (matches RemoveUintRangesFromUintRanges followed by canonical merge)
  pure def subtractRanges(base: List[Range], toRemove: List[Range]): List[Range] =
    val afterSub = toRemove.foldl(mergeRanges(base), (curr, rem) =>
      curr.foldl([], (acc, b) => acc.concat(subtractSingleRange(b, rem)))
    )
    mergeRanges(afterSub)

  // True iff two range lists share at least one discrete point
  pure def rangesOverlap(as: List[Range], bs: List[Range]): bool =
    intersectRanges(as, bs).length() > 0

  // True iff every discrete point in `sub` is also contained in `sup`
  pure def isSubrangeSet(sub: List[Range], sup: List[Range]): bool =
    subtractRanges(sub, sup).length() == 0
}

module range_algebra {
  import range_algebra_core.*

  pure val DOMAIN_MIN = 1
  pure val DOMAIN_MAX = 12
  pure val DOMAIN = DOMAIN_MIN.to(DOMAIN_MAX)

  // === STATE ===
  var setA: List[Range]
  var setB: List[Range]
  var lastOp: str
  var lastResult: List[Range]
  var expectedPoints: Set[int]

  // === INITIALIZATION ===
  action init = all {
    setA' = [{ start: 2, end: 5 }, { start: 8, end: 10 }],
    setB' = [{ start: 4, end: 9 }],
    lastOp' = "init",
    lastResult' = [{ start: 2, end: 5 }, { start: 8, end: 10 }],
    expectedPoints' = Set(2, 3, 4, 5, 8, 9, 10)
  }

  // === ACTIONS ===

  // Merge two arbitrary unsorted/overlapping ranges into setA
  action opMergeIntoA(r1: Range, r2: Range): bool =
    val raw = setA.append(r1).append(r2)
    val merged = mergeRanges(raw)
    val pts = rangePoints(setA, DOMAIN_MIN, DOMAIN_MAX)
      .union(rangePoints([r1], DOMAIN_MIN, DOMAIN_MAX))
      .union(rangePoints([r2], DOMAIN_MIN, DOMAIN_MAX))
    all {
      isValidRange(r1),
      isValidRange(r2),
      setA' = merged,
      setB' = setB,
      lastOp' = "merge",
      lastResult' = merged,
      expectedPoints' = pts
    }

  // Replace setB with a merged pair of intervals
  action opSetB(r1: Range, r2: Range): bool =
    val merged = mergeRanges([r1, r2])
    val pts = rangePoints([r1], DOMAIN_MIN, DOMAIN_MAX)
      .union(rangePoints([r2], DOMAIN_MIN, DOMAIN_MAX))
    all {
      isValidRange(r1),
      isValidRange(r2),
      setA' = setA,
      setB' = merged,
      lastOp' = "setB",
      lastResult' = merged,
      expectedPoints' = pts
    }

  // Intersect setA and setB
  action opIntersect: bool =
    val res = intersectRanges(setA, setB)
    val pts = rangePoints(setA, DOMAIN_MIN, DOMAIN_MAX)
      .intersect(rangePoints(setB, DOMAIN_MIN, DOMAIN_MAX))
    all {
      setA' = setA,
      setB' = setB,
      lastOp' = "intersect",
      lastResult' = res,
      expectedPoints' = pts
    }

  // Subtract setB from setA
  action opSubtract: bool =
    val res = subtractRanges(setA, setB)
    val pts = rangePoints(setA, DOMAIN_MIN, DOMAIN_MAX)
      .exclude(rangePoints(setB, DOMAIN_MIN, DOMAIN_MAX))
    all {
      setA' = res,
      setB' = setB,
      lastOp' = "subtract",
      lastResult' = res,
      expectedPoints' = pts
    }

  // === STEP ===
  action step = any {
    nondet s1 = DOMAIN.oneOf()
    nondet e1 = s1.to(DOMAIN_MAX).oneOf()
    nondet s2 = DOMAIN.oneOf()
    nondet e2 = s2.to(DOMAIN_MAX).oneOf()
    opMergeIntoA({ start: s1, end: e1 }, { start: s2, end: e2 }),

    nondet s3 = DOMAIN.oneOf()
    nondet e3 = s3.to(DOMAIN_MAX).oneOf()
    nondet s4 = DOMAIN.oneOf()
    nondet e4 = s4.to(DOMAIN_MAX).oneOf()
    opSetB({ start: s3, end: e3 }, { start: s4, end: e4 }),

    opIntersect,
    opSubtract
  }

  // === INVARIANTS ===

  // 1. All stored and result range lists are strictly canonical (valid, sorted, disjoint, non-adjacent)
  val inv_canonical: bool =
    isCanonical(setA) and isCanonical(setB) and isCanonical(lastResult)

  // 2. Explicit pairwise disjointness and sortedness on lastResult
  val inv_disjoint_and_sorted: bool =
    lastResult.indices().forall(i =>
      lastResult.indices().forall(j =>
        (i < j) implies (lastResult[i].end + 1 < lastResult[j].start)
      )
    )

  // 3. Merge idempotence: merging an already canonical list is a strict no-op
  val inv_merge_idempotent: bool =
    mergeRanges(setA) == setA and
    mergeRanges(setB) == setB and
    mergeRanges(lastResult) == lastResult

  // 4. Exact point-membership preservation vs mathematical set semantics
  val inv_exact_membership: bool =
    rangePoints(lastResult, DOMAIN_MIN, DOMAIN_MAX) == expectedPoints

  // 5. Boolean algebra identities: partition, self-difference, self-intersection
  val inv_algebraic_identities: bool =
    val inter = intersectRanges(setA, setB)
    val diff = subtractRanges(setA, setB)
    val ptsA = rangePoints(setA, DOMAIN_MIN, DOMAIN_MAX)
    val ptsB = rangePoints(setB, DOMAIN_MIN, DOMAIN_MAX)
    subtractRanges(setA, setA) == [] and
    intersectRanges(setA, setA) == setA and
    not(rangesOverlap(inter, diff)) and
    mergeRanges(inter.concat(diff)) == setA and
    rangePoints(mergeRanges(setA.concat(setB)), DOMAIN_MIN, DOMAIN_MAX) == ptsA.union(ptsB)

  val inv_all: bool =
    inv_canonical and
    inv_disjoint_and_sorted and
    inv_merge_idempotent and
    inv_exact_membership and
    inv_algebraic_identities
}
