# Pure-Go Primitives Extraction Blueprint for `x/tokenization`

## 1. Purpose & Design Philosophy

`x/tokenization` currently interleaves pure domain algebra (interval arithmetic, 2D balance accounting, 3-layer approval resolution, quota/version tracking, monotonic permission freeze lattices, and wrapper/backed escrow conversion math) with Cosmos SDK store I/O, gas metering, event emission, and cross-module keeper calls across `x/tokenization/keeper/` and `x/tokenization/types/`.

This blueprint defines a **zero-behavior-change, formally verified extraction roadmap** that decomposes `x/tokenization` into **6 pure-Go domain primitive packages** under `x/tokenization/primitives/`, each backed 1-to-1 by a type-checked, invariant-proven Quint specification under `specs/quint/tokenization/primitives/` and continuously cross-checked against the real Go keeper via the **Go ↔ Quint ITF Conformance Bridge** (`testing/quint_conformance/`).

### Extraction Invariants
1. **Zero SDK / Store Coupling in `x/tokenization/primitives/*`**: Every primitive package depends only on the Go standard library (and `cosmossdk.io/math` where arbitrary-precision unsigned integers are required). No `sdk.Context`, no `KVStore`, no `BankKeeper`, no event manager.
2. **Exact Mathematical Parity with Quint**: Every primitive's data structures, guards, and transitions mirror its paired Quint `_core` module (`range_algebra_core`, `balance_matrix_core`, `approval_engine_core`, `tracker_ledger_core`, `permission_lattice_core`, `escrow_bridge_core`).
3. **100% Production Behavior Preservation**: Each extraction step replaces internal keeper/types logic with thin adapters calling `x/tokenization/primitives/*`, verified immediately by:
   - `make quint-check` & `make quint-run-all` (formal model invariants)
   - `make quint-conformance` (step-by-step ITF trace replay against `app.Setup(false)` + `TokenizationKeeper` + `BankKeeper`)
   - `make test-tokenization` & `make test-guardrails` (full existing unit, invariant, and E2E suites)

---

## 2. Six-Primitive Mapping: Quint Spec → Existing Code → Target Pure-Go Package

| # | Quint Formal Primitive | Existing Production Sources | Target Pure-Go Package | Core Formal Invariants Proven |
|---|---|---|---|---|
| **1** | [`range_algebra.qnt`](primitives/range_algebra.qnt) | `x/tokenization/types/uint_ranges.go` (`SortUintRangesAndMerge`, `RemoveUintRangeFromUintRange`, `RemoveUintRangesFromUintRanges`, `SearchUintRangesForUint`, `AssertRangesDoNotOverlapAtAll`, `InvertUintRanges`) | `x/tokenization/primitives/ranges` | Canonicality (`start <= end`, strictly sorted, disjoint, non-adjacent), merge idempotence, exact discrete point-membership preservation, boolean partition (`(A ∩ B) ⊔ (A \ B) == A`) |
| **2** | [`balance_matrix.qnt`](primitives/balance_matrix.qnt) | `x/tokenization/types/balances.go`, `x/tokenization/keeper/balance_utils.go`, `x/tokenization/keeper/transfers.go` (`HandleTransfer` L416–433, `TotalAddress` update L260–279), `x/tokenization/keeper/post_transfer_invariants.go` (`checkMaxSupplyPerIdInvariant`) | `x/tokenization/primitives/ledger` | Exact conservation `∑(holders) == Total` across every `(tokenId, time)` cell, strict non-negativity, `Mint`/`Total` never persisted as holder balances, `MaxSupplyPerId` bound |
| **3** | [`approval_engine.qnt`](primitives/approval_engine.qnt) | `x/tokenization/keeper/approved_transfers.go` (`DeductAndGetUserApprovals`, `FilterApprovalsWithPrioritizedHandling`), `x/tokenization/keeper/approved_transfers_utils.go`, `x/tokenization/keeper/transfers.go` (`HandleTransfer` L314–414) | `x/tokenization/primitives/approvals` | 3-layer `Collection → Outgoing → Incoming` soundness, no unauthorized transfer resolves to `ALLOWED`, first-match determinism, explicit deny preserved unless override flag is set, `mustPrioritize` & special transfer flags (`allowSpecialWrapping`, `allowBackedMinting`) enforced |
| **4** | [`tracker_ledger.qnt`](primitives/tracker_ledger.qnt) | `x/tokenization/keeper/approved_transfers.go` (`GetMaxPossible`, `GetApprovalTrackerFromStoreAndResetIfNeeded`, `UpdateApprovalTracker`), `x/tokenization/keeper/transfer_utils.go` (`HandleAutoDeletions`), `x/tokenization/keeper/msg_server_purge_approvals.go`, `x/tokenization/keeper/msg_server_update_user_approved_transfers.go` (`IncrementApprovalVersion`), `x/tokenization/keeper/challenges.go` | `x/tokenization/primitives/trackers` | Monotonic consumption within a version, `sum(perAddr) == overall`, hard cap enforcement (`MaxNumTransfers`, `ApprovalAmounts`), zero replay after version bump / `PurgeApprovals` / Merkle leaf consumption |
| **5** | [`permission_lattice.qnt`](primitives/permission_lattice.qnt) | `x/tokenization/keeper/permissions_validate_updates.go` (`ValidatePermissionsUpdate`, `ValidateActionPermissionUpdate`, `ValidateCollectionApprovalPermissionsUpdate`), `x/tokenization/types/universal_permissions.go`, `x/tokenization/types/validate_basic_permissions.go`, `x/tokenization/keeper/update_checks.go`, `x/tokenization/keeper/update_checks_helpers.go` (`NoForcefulPostMintTransfers`), `x/tokenization/keeper/msg_server_universal_update_collection.go` (`ErrInvariantsImmutable`) | `x/tokenization/primitives/permissions` | Disjointness of `permanentlyPermittedTimes` and `permanentlyForbiddenTimes`, monotonic irreversibility (frozen time ranges can never be shrunk or flipped), immutable collection invariants (`noForcefulPostMint`, `disablePoolCreation`) after creation |
| **6** | [`escrow_bridge.qnt`](primitives/escrow_bridge.qnt) | `x/tokenization/keeper/transfer_wrap.go` (`HandleSpecialAddressWrapping`, `HandleSpecialAddressBacking`), `x/tokenization/keeper/transfer_wrap_utils.go` (`calculateConversionMultiplier`, `validateSpecialAddressTransfer`), `x/tokenization/keeper/msg_server_delete_collection.go` (escrow & circulating guards L38–81) | `x/tokenization/primitives/escrow` | Wrapper exact parity (`wrapperEscrow * wrapRatio == bankSupply(wrappedDenom)`), backed solvency (`bankEscrow >= circulating * backRatio`), native bank coin conservation, guarded `DeleteCollection` (zero stranded escrow/circulating supply) |

All 6 primitives compose together in [`composed_tokenization.qnt`](primitives/composed_tokenization.qnt), which additionally proves cross-primitive coupling invariants (`ledger[WrapperEscrow][1] == escrow.wrapperEscrow` and `ledger.Total[id] == tracker.overallAmount["mint", 0, id]`).

---

## 3. Concrete Target Pure-Go Package APIs

### 3.1 `x/tokenization/primitives/ranges`
- **Types**: `Range { Start, End sdkmath.Uint }`, `RangeSet []Range`
- **Functions**:
  - `Canonicalize(in []Range, mergeIntersecting bool) (RangeSet, error)` ← replaces `SortUintRangesAndMerge`
  - `IsCanonical(rs RangeSet) bool`
  - `Contains(rs RangeSet, point sdkmath.Uint) bool` ← binary search, replaces `SearchUintRangesForUint`
  - `Intersect(a, b RangeSet) RangeSet`
  - `Subtract(base, remove RangeSet) (remaining RangeSet, removed RangeSet)` ← replaces `RemoveUintRangesFromUintRanges`
  - `Overlaps(a, b RangeSet) bool` ← replaces `AssertRangesDoNotOverlapAtAll`
  - `IsSubset(sub, sup RangeSet) bool` ← direct monotonic check for `primitives/permissions`
- **Gas-meter boundary**: Keeper/types wrappers consume gas before invoking pure `ranges.*` operations, keeping `ranges` 100% pure and benchmarkable in isolation.

### 3.2 `x/tokenization/primitives/ledger`
- **Types**: `Balance { Amount sdkmath.Uint; TokenIDs, OwnershipTimes ranges.RangeSet }`, `Delta { From, To string; Balances []Balance; IsMint, IsSpecialBackedFrom, IsSpecialBackedTo bool }`
- **Functions**:
  - `Add(a, b []Balance) ([]Balance, error)`
  - `Subtract(from, sub []Balance) ([]Balance, error)`
  - `ApplyDelta(fromBal, toBal, totalBal []Balance, d Delta, maxSupplyPerID sdkmath.Uint) (nextFrom, nextTo, nextTotal []Balance, err error)`
  - `VerifyConservation(holders map[string][]Balance, total []Balance, maxSupplyPerID sdkmath.Uint) error`
- **Extraction target**: `x/tokenization/types/balances.go` delegates interval splitting/merging to `primitives/ranges` and balance arithmetic to `primitives/ledger`; `post_transfer_invariants.go:checkMaxSupplyPerIdInvariant` delegates directly to `ledger.CheckMaxSupply`.

### 3.3 `x/tokenization/primitives/approvals`
- **Types**: `Request`, `CollectionRule`, `UserRule`, `AutoApproveFlags`, `Resolution`, `Decision` (`Allowed` / `Denied`)
- **Functions**:
  - `FilterAndOrder(rules []CollectionRule, prioritizedIDs []string, onlyPrioritized bool) []CollectionRule` ← extracts `FilterApprovalsWithPrioritizedHandling`
  - `ResolveCollectionLayer(rules []CollectionRule, req Request) (matched *CollectionRule, userChecks []LayerCheck, err error)`
  - `ResolveUserLayer(rules []UserRule, flags AutoApproveFlags, req Request, isOutgoing bool) (Decision, error)`
  - `ResolveThreeLayer(...) Resolution`
- **Extraction target**: `approved_transfers.go` separates pure matching/override/priority resolution into `primitives/approvals` while keeping stateful side-effect checkers (coin transfers, EVM queries, dynamic store reads) as explicit keeper hooks invoked inside `evmcompat.AtomicContext`.

### 3.4 `x/tokenization/primitives/trackers`
- **Types**: `QuotaLimits`, `TrackerCounters`, `TrackerKey { Level, Approver, ApprovalID, TrackerID, TrackerType, Actor string; Version uint64 }`
- **Functions**:
  - `CheckAndConsumeNumTransfers(curr, max uint64) (next uint64, err error)`
  - `CheckAndConsumeAmounts(curr, req, max []ledger.Balance) (next []ledger.Balance, err error)`
  - `NextVersion(curr uint64, changed bool) uint64` ← codifies `IncrementApprovalVersion` semantics
  - `CanPurge(transferTimes ranges.RangeSet, now uint64, isSelf, allowCounterparty, allowExpired bool) bool` ← extracts `canPurgeUserApproval`
  - `CheckAndMarkLeaf(used map[LeafKey]bool, key LeafKey) error`

### 3.5 `x/tokenization/primitives/permissions`
- **Types**: `Slot { Permitted, Forbidden ranges.RangeSet }`, `CollectionInvariants { NoCustomOwnershipTimes, NoForcefulPostMint, DisablePoolCreation bool; MaxSupplyPerID sdkmath.Uint }`
- **Functions**:
  - `ValidateSlot(s Slot) error` (canonicality + `!ranges.Overlaps(Permitted, Forbidden)`)
  - `ValidateMonotonicUpdate(oldSlot, newSlot Slot) error` (`ranges.IsSubset(old.Permitted, new.Permitted) && ranges.IsSubset(old.Forbidden, new.Forbidden)`)
  - `IsPermittedAt(s Slot, currTime uint64) bool`
  - `ValidateNoForcefulApproval(inv CollectionInvariants, isMintOnlyFrom, overrideOut, overrideIn bool) error` ← extracts `update_checks_helpers.go:376–395`
  - `ValidateInvariantsImmutable(isCreate bool, hasInvariantsUpdate bool) error`

### 3.6 `x/tokenization/primitives/escrow`
- **Types**: `ConversionRate { SideAAmount sdkmath.Uint; SideB []ledger.Balance }`, `Direction` (`Wrap`, `Unwrap`, `Unback`, `Back`)
- **Functions**:
  - `ExactMultiplier(transferBalances []ledger.Balance, sideB []ledger.Balance) (sdkmath.Uint, error)` ← extracts `calculateConversionMultiplier`
  - `ComputeBankCoinAmount(multiplier, sideAAmount sdkmath.Uint) (sdkmath.Int, error)` (with `MaxBitLen` overflow guard from `transfer_wrap.go:138`)
  - `ValidateSpecialInitiator(dir Direction, from, to, initiator string) error` ← extracts `validateSpecialAddressTransfer`
  - `CheckDeleteGuards(wrapperEscrowNonZero, backedCirculatingNonZero, aliasSupplyNonZero, mintEscrowNonZero bool) error` ← extracts `msg_server_delete_collection.go:38–81`
  - `VerifyWrapperParity(escrowTokens, wrapRatio, wrappedBankSupply sdkmath.Uint) error`
  - `VerifyBackedSolvency(escrowBankCoins, circulatingTokens, backRatio sdkmath.Uint) error`

---

## 4. Phased Zero-Risk Refactor Execution Order

Extract strictly bottom-up along the dependency DAG so every PR is small, self-contained, and continuously guarded:

1. **Phase 1 — `primitives/ranges`**: Extract from `types/uint_ranges.go`. Zero external dependencies. Keep all existing `types.*` signatures as thin 1-line forwarding wrappers.
2. **Phase 2 — `primitives/permissions`**: Depends only on `primitives/ranges`. Extract monotonic freeze validation & `NoForcefulPostMint` checks from `permissions_validate_updates.go` and `update_checks_helpers.go`.
3. **Phase 3 — `primitives/ledger`**: Depends only on `primitives/ranges`. Extract balance arithmetic and `MaxSupplyPerId` verification from `types/balances.go` and `keeper/post_transfer_invariants.go`.
4. **Phase 4 — `primitives/escrow`**: Depends on `primitives/ranges` and `primitives/ledger`. Extract conversion multiplier, initiator checks, and `DeleteCollection` escrow guards from `transfer_wrap.go`, `transfer_wrap_utils.go`, and `msg_server_delete_collection.go`.
5. **Phase 5 — `primitives/trackers`**: Depends on `primitives/ranges` and `primitives/ledger`. Extract quota checking, version increment rules, and purge eligibility from `approved_transfers.go` and `msg_server_purge_approvals.go`.
6. **Phase 6 — `primitives/approvals`**: Depends on `primitives/ranges`, `primitives/ledger`, `primitives/permissions`, `primitives/trackers`. Extract pure 3-layer approval matching and override resolution from `approved_transfers.go` and `transfers.go`.

### Verification Gate on Every Phase
```bash
make quint-check           # Typecheck all 15 Quint specs (8 domain + 7 composable primitives)
make quint-run-all         # Randomized invariant checks across all 15 Quint specs
make quint-conformance     # Step-by-step Go <-> Quint ITF trace replay against real AppKeeper
QUINT_LIVE=1 make quint-conformance  # Fresh random Quint traces replayed live against Go
make test-tokenization     # Full x/tokenization unit test suite
make test-guardrails       # Global state-machine invariants + cross-module E2E + fuzz corpora
```

---

## 5. How the Go ↔ Quint ITF Conformance Bridge Works

`testing/quint_conformance/` turns the Quint formal model into an **executable differential oracle** for the real production chain:

1. Quint simulates `specs/quint/tokenization/primitives/composed_tokenization.qnt` while proving `inv_composed_all` holds at every step and emits an **ADR-015 ITF JSON trace** (`#meta`, `vars`, `states[]`).
2. `testing/quint_conformance/itf.go` parses ADR-015 primitives (`#bigint`, `#map`, `#tup`, records, lists) in pure Go.
3. `testing/quint_conformance/conformance_test.go` boots a real `app.Setup(false)` chain with `TokenizationKeeper` and `BankKeeper`, then replays every transition `i = 1..N` inside `ctx.CacheContext()` (matching BaseApp transaction rollback atomicity) and asserts:
   - **Exact outcome parity**: Quint `ok == true` ⇔ Go `err == nil`; Quint `ok == false` ⇔ Go `err != nil`.
   - **Exact state parity**: Every holder balance, `TotalAddress`, `WrapperEscrow`, wrapped bank balances & supply, native `ubadge` balances, `BackedEscrow` bank coins, `CollectionStats.Balances`, `"mint"` tracker `NumTransfers` & `Amounts` (overall + per-recipient), and canonical `CanDeleteCollection.PermanentlyForbiddenTimes` ranges match bit-for-bit.
   - **Global chain invariants**: `AssertTokenizationSupplyConservation`, `AssertBackedAndWrapperEscrowSolvency`, and `AssertBankSupplyConservation` pass after every single step.
