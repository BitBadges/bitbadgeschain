#!/usr/bin/env bash
# 4-validator coordinated upgrade: FROM -> TO.
#
# The single-validator rehearsal proves the handler and the operator
# experience. It cannot prove consensus: one validator is consensus, so a
# nondeterministic result is invisible. Four independent processes, each with
# its own state and Go runtime, must agree on the app hash at every checkpoint
# (before the upgrade, in a block that provably contains a transaction, at the
# upgrade height, after it, and in a post-upgrade transaction block).
set -euo pipefail
# shellcheck source=../lib/common.sh
. "$(dirname "$0")/../lib/common.sh"

CHAIN_ID=bitbadges-mv-1
N=4
KR=(--keyring-backend test)
PROPOSE="$(dirname "$0")/../propose.sh"

home(){ echo "/root/.n$1"; }
rpc(){  echo $((26657 + $1 * 10)); }
p2p(){  echo $((26656 + $1 * 10)); }

step "1. Initialise a $N-validator genesis with the FROM binary"
rm -rf /root/.n*
for i in $(seq 0 $((N-1))); do
  "$FROM_BIN" init "node$i" --home "$(home "$i")" --chain-id "$CHAIN_ID" >/dev/null 2>&1
done
# One shared keyring holds the account keys; each node signs its gentx with
# its own priv_validator_key, which is what makes them distinct validators.
for i in $(seq 0 $((N-1))); do
  "$FROM_BIN" keys add "val$i" "${KR[@]}" --home "$(home 0)" >/dev/null 2>&1
done
G0=$(home 0)/config/genesis.json
if [ "$UPGRADE_NAME" = "v37" ]; then
  # Match mainnet v36 genesis: bond/mint/gov/evm all use 9-decimal ubadge.
  genesis_json_set "$G0" '.app_state.staking.params.bond_denom="ubadge"
    | .app_state.staking.params.key_rotation_fee.denom="ubadge"
    | .app_state.mint.params.mint_denom="ubadge"
    | .app_state.gov.params.min_deposit[0].denom="ubadge"
    | .app_state.gov.params.expedited_min_deposit[0].denom="ubadge"
    | .app_state.evm.params.evm_denom="ubadge"
    | .app_state.evm.params.extended_denom_options.extended_denom="abadge"
    | .app_state.feemarket.params.base_fee="10.000000000000000000"
    | .app_state.feemarket.params.min_gas_price="10.000000000000000000"
    | .app_state.bank.denom_metadata=[{"description":"The native token of BitBadges Chain","denom_units":[{"denom":"ubadge","exponent":0,"aliases":[]},{"denom":"badge","exponent":9,"aliases":[]}],"base":"ubadge","display":"badge","name":"Badge","symbol":"BADGE","uri":"","uri_hash":""}]'
fi
BOND_DENOM=$(jq -r '.app_state.staking.params.bond_denom' "$G0")
DEPOSIT_DENOM=$(jq -r '.app_state.gov.params.min_deposit[0].denom' "$G0")
FUNDS="100000000000000${BOND_DENOM}"
[ "$BOND_DENOM" = ubadge ] || FUNDS="$FUNDS,100000000000000ubadge"
[ "$DEPOSIT_DENOM" = "$BOND_DENOM" ] || [ "$DEPOSIT_DENOM" = ubadge ] || FUNDS="$FUNDS,100000000000000${DEPOSIT_DENOM}"
for i in $(seq 0 $((N-1))); do
  "$FROM_BIN" genesis add-genesis-account "val$i" "$FUNDS" --home "$(home 0)" "${KR[@]}" >/dev/null 2>&1
done
genesis_json_set "$G0" '.app_state.gov.params.voting_period="20s"
  | .app_state.gov.params.expedited_voting_period="15s"
  | .app_state.gov.params.max_deposit_period="30s"
  | .app_state.gov.params.min_deposit[0].amount="1"
  | .app_state.gov.params.expedited_min_deposit[0].amount="2"'

mkdir -p "$(home 0)/config/gentx"
for i in $(seq 0 $((N-1))); do
  if [ "$i" -ne 0 ]; then
    cp "$G0" "$(home "$i")/config/genesis.json"
    cp -r "$(home 0)/keyring-test" "$(home "$i")/"
  fi
  "$FROM_BIN" genesis gentx "val$i" "50000000000${BOND_DENOM}" --fees "2000000${BOND_DENOM}" --home "$(home "$i")" \
    --chain-id "$CHAIN_ID" "${KR[@]}" >/dev/null 2>&1
  if [ "$i" -ne 0 ]; then cp "$(home "$i")"/config/gentx/*.json "$(home 0)/config/gentx/"; fi
done
"$FROM_BIN" genesis collect-gentxs --home "$(home 0)" >/dev/null 2>&1
"$FROM_BIN" genesis validate-genesis --home "$(home 0)" >/dev/null 2>&1 || die "genesis invalid"
VALCOUNT=$(jq '.app_state.genutil.gen_txs | length' "$G0")
check "genesis carries $N gentxs" [ "$VALCOUNT" = "$N" ]
for i in $(seq 1 $((N-1))); do cp "$G0" "$(home "$i")/config/genesis.json"; done

step "2. Wire ports and peers"
PEERS=""
for i in $(seq 0 $((N-1))); do
  ID=$("$FROM_BIN" comet show-node-id --home "$(home "$i")" 2>/dev/null)
  [ -n "$PEERS" ] && PEERS="$PEERS,"
  PEERS="$PEERS$ID@127.0.0.1:$(p2p "$i")"
done
for i in $(seq 0 $((N-1))); do
  C=$(home "$i")/config/config.toml
  A=$(home "$i")/config/app.toml
  sed -i "s|^laddr = \"tcp://127.0.0.1:26657\"|laddr = \"tcp://0.0.0.0:$(rpc "$i")\"|" "$C"
  sed -i "s|^laddr = \"tcp://0.0.0.0:26656\"|laddr = \"tcp://0.0.0.0:$(p2p "$i")\"|" "$C"
  sed -i "s|^persistent_peers = \".*\"|persistent_peers = \"$PEERS\"|" "$C"
  # All four share 127.0.0.1, which CometBFT rejects by default.
  sed -i 's|^allow_duplicate_ip = false|allow_duplicate_ip = true|' "$C"
  sed -i 's|^addr_book_strict = true|addr_book_strict = false|' "$C"
  sed -i 's|^pprof_laddr = ".*"|pprof_laddr = ""|' "$C"
  python3 - "$A" "$i" <<'PY'
import re,sys
p,i=sys.argv[1],int(sys.argv[2])
s=open(p).read()
def sec(name,key,val,s):
    m=re.search(r'(?ms)^\['+re.escape(name)+r'\].*?(?=^\[|\Z)',s)
    if not m: return s
    b=re.sub(r'(?m)^'+re.escape(key)+r'\s*=.*$',f'{key} = {val}',m.group(0))
    return s[:m.start()]+b+s[m.end():]
s=sec('grpc','address',f'"127.0.0.1:{9090+i}"',s)
s=sec('grpc-web','address',f'"127.0.0.1:{9091+i*10}"',s)
s=sec('api','address',f'"tcp://127.0.0.1:{1317+i}"',s)
s=sec('api','enable','true',s)
s=sec('json-rpc','address',f'"127.0.0.1:{8545+i*10}"',s)
s=sec('json-rpc','ws-address',f'"127.0.0.1:{8546+i*10}"',s)
open(p,'w').write(s)
PY
  sed -i 's|^minimum-gas-prices = .*|minimum-gas-prices = "10ubadge"|' "$A"
  mkdir -p "$(home "$i")/cosmovisor/genesis/bin" "$(home "$i")/cosmovisor/upgrades/$UPGRADE_NAME/bin"
  cp "$FROM_BIN" "$(home "$i")/cosmovisor/genesis/bin/bitbadgeschaind"
  cp "$TO_BIN" "$(home "$i")/cosmovisor/upgrades/$UPGRADE_NAME/bin/bitbadgeschaind"
done
grn "peers: $PEERS"

step "3. Start all $N validators under cosmovisor"
export DAEMON_NAME=bitbadgeschaind DAEMON_ALLOW_DOWNLOAD_BINARIES=false \
       DAEMON_RESTART_AFTER_UPGRADE=true UNSAFE_SKIP_BACKUP=true
PIDS=()
for i in $(seq 0 $((N-1))); do
  DAEMON_HOME=$(home "$i") "$CV" run start --home "$(home "$i")" \
    > "$LOG_DIR/mv-node$i.log" 2>&1 &
  PIDS+=($!)
done
height_of(){ curl -s --max-time 5 "http://127.0.0.1:$(rpc "$1")/status" 2>/dev/null | jq -r '.result.sync_info.latest_block_height // empty' 2>/dev/null || true; }
apphash_at(){ curl -s --max-time 5 "http://127.0.0.1:$(rpc "$1")/block?height=$2" 2>/dev/null | jq -r '.result.block.header.app_hash // empty' 2>/dev/null || true; }
NODE0="tcp://127.0.0.1:$(rpc 0)"
API0="http://127.0.0.1:1317"

active_denom(){
  curl -s --max-time 5 "$API0/cosmos/staking/v1beta1/params" | jq -r '.params.bond_denom // "ubadge"' 2>/dev/null || echo ubadge
}

# fee_flags: the gas price & active native denom the chain demands right now, read from node0.
fee_flags(){
  local mgp denom
  denom=$(active_denom)
  mgp=$(curl -s --max-time 5 "$API0/cosmos/evm/feemarket/v1/params" | jq -r '.params.min_gas_price // "0"' 2>/dev/null || echo 0)
  echo "--gas-prices $(python3 -c 'import sys; from decimal import Decimal; print(format(max(Decimal(sys.argv[1] or 0), Decimal(10)), "f"))' "$mgp")${denom}"
}

for _ in $(seq 1 90); do
  H=$(height_of 0); [ -n "${H:-}" ] && [ "$H" -ge 3 ] 2>/dev/null && break; sleep 2
done
[ -n "${H:-}" ] || { tail -20 "$LOG_DIR/mv-node0.log"; die "network never started"; }
UP=0; for i in $(seq 0 $((N-1))); do [ -n "$(height_of "$i")" ] && UP=$((UP+1)); done
check "all $N validators are online and syncing" [ "$UP" = "$N" ]
grn "network producing blocks at height $H"

compare_apphashes(){
  local label=$1 h=$2 base="" ok=1
  for i in $(seq 0 $((N-1))); do
    local a; a=$(apphash_at "$i" "$h")
    if [ -z "$a" ]; then ylw "     node$i had no block $h"; ok=0; continue; fi
    if [ -z "$base" ]; then base=$a; elif [ "$a" != "$base" ]; then
      red "     DIVERGENCE at height $h: node$i=$a vs node0=$base"; ok=0
    fi
  done
  if [ "$ok" = 1 ] && [ -n "$base" ]; then
    grn "  PASS  $label: all $N agree at height $h (${base:0:16}...)"
  else
    red "  FAIL  $label: app hashes differ or missing at height $h"; FAILED=$((FAILED+1))
  fi
}

# send_and_confirm <label> <bin> <amount> -- asserts the transfer executed
# with code 0 and sets TX_HEIGHT to its block. Uses a global on purpose: a
# command substitution would swallow the PASS/FAIL output and the FAILED count.
TX_HEIGHT=""
send_and_confirm(){
  local label=$1 bin=$2 amount=$3 out code h txh fees denom
  TX_HEIGHT=""
  denom=$(active_denom)
  read -r -a fees <<<"$(fee_flags)"
  ylw "     paying ${fees[*]} (denom=$denom)"
  out=$("$bin" tx bank send "$A0" "$A1" "${amount}${denom}" --from val0 "${KR[@]}" \
    --home "$(home 0)" --node "$NODE0" --chain-id "$CHAIN_ID" \
    --gas auto --gas-adjustment 1.5 "${fees[@]}" -y 2>&1) || true
  txh=$(tx_hash_of "$out" || true)
  if [ -z "$txh" ]; then
    red "  FAIL  $label: transfer was never submitted"; echo "$out" | tail -3
    FAILED=$((FAILED+1)); return
  fi
  sleep 6
  local q; q=$("$bin" query tx "$txh" --home "$(home 0)" --node "$NODE0" --output json 2>/dev/null)
  code=$(jq -r '.code // "?"' <<<"$q"); h=$(jq -r '.height // empty' <<<"$q")
  if [ "$code" != 0 ] || [ -z "$h" ]; then
    red "  FAIL  $label: transfer did not execute (code=$code height=$h)"
    FAILED=$((FAILED+1)); return
  fi
  grn "  PASS  $label: executed in block $h (code 0)"
  TX_HEIGHT=$h
}
A0=$("$FROM_BIN" keys show val0 -a "${KR[@]}" --home "$(home 0)")
A1=$("$FROM_BIN" keys show val1 -a "${KR[@]}" --home "$(home 0)")

step "4. Pre-upgrade determinism"
compare_apphashes "pre-upgrade" 3

step "5. Real transaction traffic, pre-upgrade"
send_and_confirm "pre-upgrade transfer" "$FROM_BIN" 1000
[ -n "$TX_HEIGHT" ] && compare_apphashes "block containing the pre-upgrade tx" "$TX_HEIGHT"

step "6. Propose and pass the $UPGRADE_NAME upgrade"
PROPOSE_OUT=$("$PROPOSE" --name "$UPGRADE_NAME" --home "$(home 0)" --from val0 --voters val1,val2,val3 \
  --bin "$FROM_BIN" --node "$NODE0" --chain-id "$CHAIN_ID" --keyring-backend test \
  --deposit "10${DEPOSIT_DENOM}" --gas-prices 10ubadge --height +30)
echo "$PROPOSE_OUT"
UPGRADE_HEIGHT=$(sed -n 's/^UPGRADE_HEIGHT=//p' <<<"$PROPOSE_OUT")
PID_=$(sed -n 's/^PROPOSAL_ID=//p' <<<"$PROPOSE_OUT")
sleep 22
STATUS=$("$FROM_BIN" query gov proposal "$PID_" --home "$(home 0)" --node "$NODE0" --output json 2>/dev/null | jq -r '.proposal.status')
check "proposal $PID_ passed with all $N voting" [ "$STATUS" = "PROPOSAL_STATUS_PASSED" ]
grn "upgrade height $UPGRADE_HEIGHT (current $(height_of 0))"

step "7. Coordinated upgrade - no intervention"
DEADLINE=$((SECONDS + 600))
while [ $SECONDS -lt $DEADLINE ]; do
  CH=$(height_of 0)
  [ -n "${CH:-}" ] && [ "$CH" -gt $((UPGRADE_HEIGHT + 8)) ] 2>/dev/null && break
  sleep 5
done

step "8. Results"
for i in $(seq 0 $((N-1))); do ylw "  node$i height: $(height_of "$i")"; done
ALIVE=0; for i in $(seq 0 $((N-1))); do
  h=$(height_of "$i"); [ -n "$h" ] && [ "$h" -gt "$UPGRADE_HEIGHT" ] 2>/dev/null && ALIVE=$((ALIVE+1))
done
check "all $N validators resumed past the upgrade height" [ "$ALIVE" = "$N" ]
compare_apphashes "at the upgrade height" "$UPGRADE_HEIGHT"
compare_apphashes "post-upgrade"          "$((UPGRADE_HEIGHT + 5))"
APPLIED=0; HOOKED=0
for i in $(seq 0 $((N-1))); do
  grep -q "applying upgrade \"$UPGRADE_NAME\"" "$LOG_DIR/mv-node$i.log" && APPLIED=$((APPLIED+1))
  grep -q 'pre-upgrade' "$LOG_DIR/mv-node$i.log" && HOOKED=$((HOOKED+1))
done
check "all $N applied the $UPGRADE_NAME handler" [ "$APPLIED" = "$N" ]
check "all $N ran the pre-upgrade hook" [ "$HOOKED" = "$N" ]

step "9. Post-upgrade transactions, rewards/commission withdrawal & full state export audit"
send_and_confirm "post-upgrade transfer" "$TO_BIN" 500
[ -n "$TX_HEIGHT" ] && compare_apphashes "block containing the post-upgrade tx" "$TX_HEIGHT"

# Verify validator commission & delegator rewards withdrawal works cleanly post-upgrade in active denom
VAL0_OPER=$("$TO_BIN" keys show val0 --bech val -a "${KR[@]}" --home "$(home 0)")
read -r -a POST_FEES <<<"$(fee_flags)"
WOUT=$("$TO_BIN" tx distribution withdraw-rewards "$VAL0_OPER" --commission --from val0 "${KR[@]}" \
  --home "$(home 0)" --node "$NODE0" --chain-id "$CHAIN_ID" \
  --gas auto --gas-adjustment 1.5 "${POST_FEES[@]}" -y 2>&1) || true
WTXH=$(tx_hash_of "$WOUT" || true)
sleep 6
WCODE=$("$TO_BIN" query tx "${WTXH:-none}" --home "$(home 0)" --node "$NODE0" --output json 2>/dev/null | jq -r '.code // "?"')
WH=$( "$TO_BIN" query tx "${WTXH:-none}" --home "$(home 0)" --node "$NODE0" --output json 2>/dev/null | jq -r '.height // empty')
check "post-upgrade validator commission+rewards withdrawal succeeded (code=$WCODE)" [ "$WCODE" = "0" ]
[ -n "$WH" ] && compare_apphashes "block containing post-upgrade commission withdrawal" "$WH"

# Verify mint annual_provisions & inflation are positive post-upgrade
MINT_PROV=$(curl -s --max-time 5 "$API0/cosmos/mint/v1beta1/annual_provisions" | jq -r '.annual_provisions // "0"')
ylw "  post-upgrade mint annual_provisions: $MINT_PROV"
check "mint annual_provisions is positive post-upgrade" python3 -c 'import sys; from decimal import Decimal; sys.exit(0 if Decimal(sys.argv[1]) > 0 else 1)' "$MINT_PROV"

for p in "${PIDS[@]}"; do kill -TERM "$p" 2>/dev/null || true; done
# Cosmovisor spawns bitbadgeschaind as a child process that holds the LevelDB LOCK.
pkill -TERM -f bitbadgeschaind 2>/dev/null || true
wait 2>/dev/null || true
for _ in $(seq 1 30); do
  pgrep -f bitbadgeschaind >/dev/null 2>&1 || break
  sleep 1
done
pkill -KILL -f bitbadgeschaind 2>/dev/null || true
sleep 1

# Full exported genesis audit for v37: confirm 0 legacy ubadge outside historical gov proposals
# and verify key migrated module invariants across the exported state.
if [ "$UPGRADE_NAME" = "v37" ]; then
  step "10. Full post-upgrade state export sweep (node0)"
  EXPORT_FILE="$LOG_DIR/mv-node0-post-v37-export.json"
  "$TO_BIN" export --home "$(home 0)" --output-document "$EXPORT_FILE" 2>"$LOG_DIR/mv-node0-export.err" || {
    tail -20 "$LOG_DIR/mv-node0-export.err"
    die "post-v37 state export failed"
  }
  LEFTOVER=$(python3 - "$EXPORT_FILE" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1]))
app = doc["app_state"]
hits = []
def walk(obj, path):
    if isinstance(obj, dict):
        for k, v in obj.items():
            # Historical passed gov proposals carry immutable original Any-packed messages
            if path == "app_state.gov" and k == "proposals":
                continue
            walk(v, f"{path}.{k}" if path else k)
    elif isinstance(obj, list):
        for i, v in enumerate(obj):
            walk(v, f"{path}[{i}]")
    elif isinstance(obj, str) and "ubadge" in obj:
        hits.append(f"{path}={obj[:80]}")
walk(doc, "")
assert app["staking"]["params"]["bond_denom"] == "abadge", f"bad bond_denom: {app['staking']['params']['bond_denom']}"
assert app["mint"]["params"]["mint_denom"] == "abadge", f"bad mint_denom: {app['mint']['params']['mint_denom']}"
assert "precisebank" not in app, "precisebank module should be retired from exported state"
assert any(c["denom"] == "abadge" and int(c["amount"]) > 0 for c in app["bank"]["supply"]), "missing positive abadge supply"
assert not any(c["denom"] == "ubadge" for c in app["bank"]["supply"]), "ubadge supply still present"
print(len(hits))
for h in hits[:20]:
    sys.stderr.write("  LEFTOVER: " + h + "\n")
PY
)
  check "post-v37 full state export has 0 legacy ubadge references outside gov proposals & valid module invariants (got $LEFTOVER)" [ "$LEFTOVER" = "0" ]
fi

summary "ALL CHECKS PASSED - $N validators agreed on every app hash through the upgrade"
exit "$FAILED"
