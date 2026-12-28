# Quint Formal Specifications

This directory contains [Quint](https://github.com/informalsystems/quint) formal specifications modeling BitBadges Chain's core state machines and safety invariants (against the 9-decimal `ubadge` / 18-decimal `abadge` production baseline).

## Specifications (15 Total)

| # | Spec | Module / Route | Combined Invariant | Key Properties Verified |
|---|------|----------------|--------------------|-------------------------|
| 1 | `tokenization/approval_hierarchy.qnt` | `x/tokenization` | `inv_all` | Three-layer approval hierarchy (collection → outgoing → incoming), override flags, non-negative balances, conservation |
| 2 | `tokenization/amount_limits.qnt` | `x/tokenization` | `inv_all` | Used transfer amounts never exceed approved limits, non-negative tracking, balance conservation |
| 3 | `tokenization/replay_protection.qnt` | `x/tokenization` | `inv_all` | Version-based replay protection; consumed version never exceeds approval version |
| 4 | `tokenization/supply_and_escrow_conservation.qnt` | `x/tokenization` + `x/bank` | `inv_all` | Standard/wrapper/backed supply conservation, wrapper & backed escrow solvency, safe collection deletion |
| 5 | `tokenization/primitives/range_algebra.qnt` | `x/tokenization` (primitive) | `inv_all` | Discrete interval algebra canonicality, disjointness, sortedness, merge idempotence, membership preservation |
| 6 | `tokenization/primitives/balance_matrix.qnt` | `x/tokenization` (primitive) | `inv_all` | 2D `(holder, tokenId, ownershipTime)` balance ledger conservation (`sum(holders) == Total`), non-negativity, `MaxSupplyPerId` bound |
| 7 | `tokenization/primitives/approval_engine.qnt` | `x/tokenization` (primitive) | `inv_all` | Three-layer approval resolution determinism, override semantics, explicit deny preservation, `mustPrioritize` enforcement |
| 8 | `tokenization/primitives/tracker_ledger.qnt` | `x/tokenization` (primitive) | `inv_all` | Quota tracker monotonic consumption (`MaxNumTransfers`, `ApprovalAmounts`), version bump / purge / leaf replay protection |
| 9 | `tokenization/primitives/permission_lattice.qnt` | `x/tokenization` (primitive) | `inv_all` | Monotonic permission freeze lattice, disjoint `permanentlyPermittedTimes`/`permanentlyForbiddenTimes`, immutable invariants |
| 10 | `tokenization/primitives/escrow_bridge.qnt` | `x/tokenization` + `x/bank` (primitive) | `inv_all` | Wrapper escrow-to-bank parity, backed escrow solvency, guarded `DeleteCollection` |
| 11 | `tokenization/primitives/composed_tokenization.qnt` | `x/tokenization` + `x/bank` (composed) | `inv_composed_all` | Joint composition of all 6 primitives with step-by-step ITF conformance replay against Go keepers |
| 12 | `gamm/balancer_amm_invariants.qnt` | `x/gamm` + `x/poolmanager` | `allInvariants` | Bank & LP supply conservation, positive reserves, constant-product non-decreasing on swaps (with swap + taker fees), no-free-lunch on join→exit round trips |
| 13 | `ibc_rate_limit/rate_limit_accounting.qnt` | `x/ibc-rate-limit` | `allInvariants` | Non-negative flows, outflow/net-outflow/per-address caps, single-refund-only (duplicate ack replay is a no-op), pending/finalized consistency across window rollovers |
| 14 | `managersplitter/role_delegation.qnt` | `x/managersplitter` + `x/tokenization` | `allInvariants` | Active splitter never deleted while managing a collection, admin set never empty while active, zero privilege escalation |
| 15 | `evm/precompile_atomicity.qnt` | `x/evm` + `x/precisebank` + precompiles | `allInvariants` | 9-decimal `ubadge` ↔ 18-decimal `abadge` ($10^9$) EVM/Cosmos parity, precisebank reserve solvency, token supply conservation, zero-leak nested subcall & tx revert atomicity |

## Running Specs Locally

`Makefile` automatically uses global `quint` if installed, or falls back to `npx -y @informalsystems/quint`.

### Type-check all 15 specs

```bash
make quint-check
```

### Run randomized invariant simulations across all 15 specs

```bash
make quint-run-all
```

Customize sample count or trace depth if desired:

```bash
make quint-run-all QUINT_SAMPLES=2000 QUINT_STEPS=40
```

### Run a single spec manually

```bash
npx -y @informalsystems/quint typecheck specs/quint/evm/precompile_atomicity.qnt
npx -y @informalsystems/quint run specs/quint/evm/precompile_atomicity.qnt \
  --invariant=allInvariants \
  --max-samples=1000 \
  --max-steps=30
```

### Full model checking (requires JDK 17+)

```bash
make quint-verify
```

## CI Integration

All 15 specifications are type-checked and simulated via `make quint-check` and `make quint-run-all` in `.github/workflows/guardrails-ondemand.yml`.
