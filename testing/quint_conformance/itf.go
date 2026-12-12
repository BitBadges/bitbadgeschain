//go:build test
// +build test

package quintconformance

import (
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"strconv"
)

// ITFTrace represents Quint's official Informal Trace Format (ADR-015) JSON document.
type ITFTrace struct {
	Meta   ITFMeta           `json:"#meta"`
	Vars   []string          `json:"vars"`
	States []json.RawMessage `json:"states"`
}

// ITFMeta holds trace-level metadata emitted by Quint.
type ITFMeta struct {
	Format            string `json:"format"`
	FormatDescription string `json:"format-description"`
	Source            string `json:"source"`
	Status            string `json:"status"`
	Description       string `json:"description"`
}

// RangeSnapshot represents a discrete interval [Start, End] from range_algebra_core.
type RangeSnapshot struct {
	Start int64
	End   int64
}

// ActionSnapshot represents the `lastAction` record emitted at every step of composed_tokenization.qnt.
type ActionSnapshot struct {
	Seq        int64
	ActionTag  string
	Initiator  string
	From       string
	To         string
	TokenID    int64
	Amount     int64
	Approved   bool
	Ok         bool
	RangeStart int64
	RangeEnd   int64
}

// LedgerSnapshot captures the 2D balance matrix (holder -> tokenId -> amount) and TotalAddress.
type LedgerSnapshot struct {
	// Holders maps holderName -> tokenId -> amount (for timeSlot=1).
	Holders        map[string]map[int64]int64
	Total          map[int64]int64
	MaxSupplyPerID int64
}

// EscrowSnapshot captures wrapper + backed escrow balances and deletion flags.
type EscrowSnapshot struct {
	WrapperEscrow       int64
	WrappedBankBalances map[string]int64
	WrapRatio           int64
	WrapDeleted         bool
	BackedBalances      map[string]int64
	BackedCirculating   int64
	BackedEscrowBank    int64
	BackRatio           int64
	BackedDeleted       bool
	NativeBank          map[string]int64
}

// TrackerSnapshot captures the "mint" approval's overall and per-recipient count & amount trackers.
type TrackerSnapshot struct {
	MintOverallCount  int64
	MintPerToCount    map[string]int64
	MintOverallAmount map[int64]int64
	MintPerToAmount   map[string]map[int64]int64
}

// PermSnapshot captures the permission lattice state for Collection 1.
type PermSnapshot struct {
	CanDeleteForbidden  []RangeSnapshot
	CanDeletePermitted  []RangeSnapshot
	NoForcefulPostMint  bool
	DisablePoolCreation bool
}

// ComposedState is the complete decoded Quint state at a single step of composed_tokenization.qnt.
type ComposedState struct {
	LastAction   ActionSnapshot
	Ledger       LedgerSnapshot
	Escrow       EscrowSnapshot
	Tracker      TrackerSnapshot
	Perms        PermSnapshot
	UserOutgoing map[string]map[string]bool // owner -> counterparty -> allowed
	UserIncoming map[string]map[string]bool // recipient -> counterparty -> allowed
}

// LoadITFTrace reads and validates a Quint ITF JSON file from disk.
func LoadITFTrace(path string) (*ITFTrace, []ComposedState, error) {
	bz, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read ITF trace %s: %w", path, err)
	}
	var trace ITFTrace
	if err := json.Unmarshal(bz, &trace); err != nil {
		return nil, nil, fmt.Errorf("unmarshal ITF trace %s: %w", path, err)
	}
	if trace.Meta.Format != "ITF" {
		return nil, nil, fmt.Errorf("unexpected ITF #meta.format=%q (want \"ITF\")", trace.Meta.Format)
	}
	if len(trace.States) == 0 {
		return nil, nil, fmt.Errorf("ITF trace %s contains zero states", path)
	}

	states := make([]ComposedState, 0, len(trace.States))
	for i, raw := range trace.States {
		st, err := decodeComposedState(raw)
		if err != nil {
			return nil, nil, fmt.Errorf("decode ITF state[%d]: %w", i, err)
		}
		if st.LastAction.Seq != int64(i) {
			return nil, nil, fmt.Errorf("ITF state[%d] has non-contiguous seq=%d", i, st.LastAction.Seq)
		}
		states = append(states, st)
	}
	return &trace, states, nil
}

// === ADR-015 ITF PRIMITIVE DECODERS ===

func decodeITFInt64(raw json.RawMessage) (int64, error) {
	// Quint encodes integers as {"#bigint": "123"}, though plain JSON numbers may also appear.
	var obj struct {
		BigInt string `json:"#bigint"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil && obj.BigInt != "" {
		bi, ok := new(big.Int).SetString(obj.BigInt, 10)
		if !ok {
			return 0, fmt.Errorf("invalid #bigint %q", obj.BigInt)
		}
		if !bi.IsInt64() {
			return 0, fmt.Errorf("#bigint %q overflows int64", obj.BigInt)
		}
		return bi.Int64(), nil
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err == nil {
		return n, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strconv.ParseInt(s, 10, 64)
	}
	return 0, fmt.Errorf("cannot decode ITF int from %s", string(raw))
}

func decodeITFString(raw json.RawMessage) (string, error) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", fmt.Errorf("decode ITF string from %s: %w", string(raw), err)
	}
	return s, nil
}

func decodeITFBool(raw json.RawMessage) (bool, error) {
	var b bool
	if err := json.Unmarshal(raw, &b); err != nil {
		return false, fmt.Errorf("decode ITF bool from %s: %w", string(raw), err)
	}
	return b, nil
}

func decodeITFMap(raw json.RawMessage) ([][2]json.RawMessage, error) {
	var obj struct {
		Entries [][2]json.RawMessage `json:"#map"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("decode ITF #map from %s: %w", string(raw), err)
	}
	return obj.Entries, nil
}

func decodeITFTuple(raw json.RawMessage) ([]json.RawMessage, error) {
	var obj struct {
		Elems []json.RawMessage `json:"#tup"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("decode ITF #tup from %s: %w", string(raw), err)
	}
	return obj.Elems, nil
}

func decodeITFStringIntMap(raw json.RawMessage) (map[string]int64, error) {
	entries, err := decodeITFMap(raw)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(entries))
	for _, kv := range entries {
		k, err := decodeITFString(kv[0])
		if err != nil {
			return nil, err
		}
		v, err := decodeITFInt64(kv[1])
		if err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, nil
}

func decodeITFPairBoolMap(raw json.RawMessage) (map[string]map[string]bool, error) {
	entries, err := decodeITFMap(raw)
	if err != nil {
		return nil, err
	}
	out := make(map[string]map[string]bool)
	for _, kv := range entries {
		tup, err := decodeITFTuple(kv[0])
		if err != nil || len(tup) != 2 {
			return nil, fmt.Errorf("expected 2-tuple key in bool map, got %s", string(kv[0]))
		}
		k1, err := decodeITFString(tup[0])
		if err != nil {
			return nil, err
		}
		k2, err := decodeITFString(tup[1])
		if err != nil {
			return nil, err
		}
		v, err := decodeITFBool(kv[1])
		if err != nil {
			return nil, err
		}
		if out[k1] == nil {
			out[k1] = make(map[string]bool)
		}
		out[k1][k2] = v
	}
	return out, nil
}

func decodeRangeList(raw json.RawMessage) ([]RangeSnapshot, error) {
	var elems []struct {
		Start json.RawMessage `json:"start"`
		End   json.RawMessage `json:"end"`
	}
	if err := json.Unmarshal(raw, &elems); err != nil {
		return nil, fmt.Errorf("decode range list: %w", err)
	}
	out := make([]RangeSnapshot, 0, len(elems))
	for _, el := range elems {
		s, err := decodeITFInt64(el.Start)
		if err != nil {
			return nil, err
		}
		e, err := decodeITFInt64(el.End)
		if err != nil {
			return nil, err
		}
		out = append(out, RangeSnapshot{Start: s, End: e})
	}
	return out, nil
}

func decodeComposedState(raw json.RawMessage) (ComposedState, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return ComposedState{}, err
	}

	var st ComposedState
	var err error

	if st.LastAction, err = decodeAction(top["lastAction"]); err != nil {
		return ComposedState{}, fmt.Errorf("lastAction: %w", err)
	}
	if st.Ledger, err = decodeLedger(top["ledger"]); err != nil {
		return ComposedState{}, fmt.Errorf("ledger: %w", err)
	}
	if st.Escrow, err = decodeEscrow(top["escrow"]); err != nil {
		return ComposedState{}, fmt.Errorf("escrow: %w", err)
	}
	if st.Tracker, err = decodeTracker(top["tracker"]); err != nil {
		return ComposedState{}, fmt.Errorf("tracker: %w", err)
	}
	if st.Perms, err = decodePerms(top["perms"]); err != nil {
		return ComposedState{}, fmt.Errorf("perms: %w", err)
	}
	if st.UserOutgoing, err = decodeITFPairBoolMap(top["userOutgoing"]); err != nil {
		return ComposedState{}, fmt.Errorf("userOutgoing: %w", err)
	}
	if st.UserIncoming, err = decodeITFPairBoolMap(top["userIncoming"]); err != nil {
		return ComposedState{}, fmt.Errorf("userIncoming: %w", err)
	}
	return st, nil
}

func decodeAction(raw json.RawMessage) (ActionSnapshot, error) {
	var obj struct {
		Seq        json.RawMessage `json:"seq"`
		ActionTag  string          `json:"actionTag"`
		Initiator  string          `json:"initiator"`
		From       string          `json:"from"`
		To         string          `json:"to"`
		TokenID    json.RawMessage `json:"tokenId"`
		Amount     json.RawMessage `json:"amount"`
		Approved   bool            `json:"approved"`
		Ok         bool            `json:"ok"`
		RangeStart json.RawMessage `json:"rangeStart"`
		RangeEnd   json.RawMessage `json:"rangeEnd"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ActionSnapshot{}, err
	}
	seq, err := decodeITFInt64(obj.Seq)
	if err != nil {
		return ActionSnapshot{}, err
	}
	tid, err := decodeITFInt64(obj.TokenID)
	if err != nil {
		return ActionSnapshot{}, err
	}
	amt, err := decodeITFInt64(obj.Amount)
	if err != nil {
		return ActionSnapshot{}, err
	}
	rs, err := decodeITFInt64(obj.RangeStart)
	if err != nil {
		return ActionSnapshot{}, err
	}
	re, err := decodeITFInt64(obj.RangeEnd)
	if err != nil {
		return ActionSnapshot{}, err
	}
	return ActionSnapshot{
		Seq:        seq,
		ActionTag:  obj.ActionTag,
		Initiator:  obj.Initiator,
		From:       obj.From,
		To:         obj.To,
		TokenID:    tid,
		Amount:     amt,
		Approved:   obj.Approved,
		Ok:         obj.Ok,
		RangeStart: rs,
		RangeEnd:   re,
	}, nil
}

func decodeCellMap(raw json.RawMessage) (map[int64]int64, error) {
	entries, err := decodeITFMap(raw)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(entries))
	for _, kv := range entries {
		tup, err := decodeITFTuple(kv[0])
		if err != nil || len(tup) != 2 {
			return nil, fmt.Errorf("expected (tokenId, timeSlot) tuple, got %s", string(kv[0]))
		}
		tid, err := decodeITFInt64(tup[0])
		if err != nil {
			return nil, err
		}
		amt, err := decodeITFInt64(kv[1])
		if err != nil {
			return nil, err
		}
		out[tid] = amt
	}
	return out, nil
}

func decodeLedger(raw json.RawMessage) (LedgerSnapshot, error) {
	var obj struct {
		Holders        json.RawMessage `json:"holders"`
		Total          json.RawMessage `json:"total"`
		MaxSupplyPerID json.RawMessage `json:"maxSupplyPerId"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return LedgerSnapshot{}, err
	}
	holderEntries, err := decodeITFMap(obj.Holders)
	if err != nil {
		return LedgerSnapshot{}, err
	}
	holders := make(map[string]map[int64]int64, len(holderEntries))
	for _, kv := range holderEntries {
		h, err := decodeITFString(kv[0])
		if err != nil {
			return LedgerSnapshot{}, err
		}
		cm, err := decodeCellMap(kv[1])
		if err != nil {
			return LedgerSnapshot{}, err
		}
		holders[h] = cm
	}
	total, err := decodeCellMap(obj.Total)
	if err != nil {
		return LedgerSnapshot{}, err
	}
	maxSupply, err := decodeITFInt64(obj.MaxSupplyPerID)
	if err != nil {
		return LedgerSnapshot{}, err
	}
	return LedgerSnapshot{
		Holders:        holders,
		Total:          total,
		MaxSupplyPerID: maxSupply,
	}, nil
}

func decodeEscrow(raw json.RawMessage) (EscrowSnapshot, error) {
	var obj struct {
		WrapperEscrow       json.RawMessage `json:"wrapperEscrow"`
		WrappedBankBalances json.RawMessage `json:"wrappedBankBalances"`
		WrapRatio           json.RawMessage `json:"wrapRatio"`
		WrapDeleted         bool            `json:"wrapDeleted"`
		BackedBalances      json.RawMessage `json:"backedBalances"`
		BackedCirculating   json.RawMessage `json:"backedCirculating"`
		BackedEscrowBank    json.RawMessage `json:"backedEscrowBank"`
		BackRatio           json.RawMessage `json:"backRatio"`
		BackedDeleted       bool            `json:"backedDeleted"`
		NativeBank          json.RawMessage `json:"nativeBank"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return EscrowSnapshot{}, err
	}
	wEsc, err := decodeITFInt64(obj.WrapperEscrow)
	if err != nil {
		return EscrowSnapshot{}, err
	}
	wBank, err := decodeITFStringIntMap(obj.WrappedBankBalances)
	if err != nil {
		return EscrowSnapshot{}, err
	}
	wRatio, err := decodeITFInt64(obj.WrapRatio)
	if err != nil {
		return EscrowSnapshot{}, err
	}
	bBal, err := decodeITFStringIntMap(obj.BackedBalances)
	if err != nil {
		return EscrowSnapshot{}, err
	}
	bCirc, err := decodeITFInt64(obj.BackedCirculating)
	if err != nil {
		return EscrowSnapshot{}, err
	}
	bEsc, err := decodeITFInt64(obj.BackedEscrowBank)
	if err != nil {
		return EscrowSnapshot{}, err
	}
	bRatio, err := decodeITFInt64(obj.BackRatio)
	if err != nil {
		return EscrowSnapshot{}, err
	}
	nBank, err := decodeITFStringIntMap(obj.NativeBank)
	if err != nil {
		return EscrowSnapshot{}, err
	}
	return EscrowSnapshot{
		WrapperEscrow:       wEsc,
		WrappedBankBalances: wBank,
		WrapRatio:           wRatio,
		WrapDeleted:         obj.WrapDeleted,
		BackedBalances:      bBal,
		BackedCirculating:   bCirc,
		BackedEscrowBank:    bEsc,
		BackRatio:           bRatio,
		BackedDeleted:       obj.BackedDeleted,
		NativeBank:          nBank,
	}, nil
}

func decodeTracker(raw json.RawMessage) (TrackerSnapshot, error) {
	var obj struct {
		OverallCount  json.RawMessage `json:"overallCount"`
		PerAddrCount  json.RawMessage `json:"perAddrCount"`
		OverallAmount json.RawMessage `json:"overallAmount"`
		PerAddrAmount json.RawMessage `json:"perAddrAmount"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return TrackerSnapshot{}, err
	}

	out := TrackerSnapshot{
		MintPerToCount:    make(map[string]int64),
		MintOverallAmount: make(map[int64]int64),
		MintPerToAmount:   make(map[string]map[int64]int64),
	}

	ocEntries, err := decodeITFMap(obj.OverallCount)
	if err != nil {
		return TrackerSnapshot{}, err
	}
	for _, kv := range ocEntries {
		tup, err := decodeITFTuple(kv[0])
		if err != nil || len(tup) != 2 {
			return TrackerSnapshot{}, fmt.Errorf("overallCount key: %s", string(kv[0]))
		}
		aid, _ := decodeITFString(tup[0])
		ver, _ := decodeITFInt64(tup[1])
		cnt, err := decodeITFInt64(kv[1])
		if err != nil {
			return TrackerSnapshot{}, err
		}
		if aid == "mint" && ver == 0 {
			out.MintOverallCount = cnt
		}
	}

	acEntries, err := decodeITFMap(obj.PerAddrCount)
	if err != nil {
		return TrackerSnapshot{}, err
	}
	for _, kv := range acEntries {
		tup, err := decodeITFTuple(kv[0])
		if err != nil || len(tup) != 3 {
			return TrackerSnapshot{}, fmt.Errorf("perAddrCount key: %s", string(kv[0]))
		}
		aid, _ := decodeITFString(tup[0])
		ver, _ := decodeITFInt64(tup[1])
		actor, _ := decodeITFString(tup[2])
		cnt, err := decodeITFInt64(kv[1])
		if err != nil {
			return TrackerSnapshot{}, err
		}
		if aid == "mint" && ver == 0 {
			out.MintPerToCount[actor] = cnt
		}
	}

	oaEntries, err := decodeITFMap(obj.OverallAmount)
	if err != nil {
		return TrackerSnapshot{}, err
	}
	for _, kv := range oaEntries {
		tup, err := decodeITFTuple(kv[0])
		if err != nil || len(tup) != 3 {
			return TrackerSnapshot{}, fmt.Errorf("overallAmount key: %s", string(kv[0]))
		}
		aid, _ := decodeITFString(tup[0])
		ver, _ := decodeITFInt64(tup[1])
		tid, _ := decodeITFInt64(tup[2])
		amt, err := decodeITFInt64(kv[1])
		if err != nil {
			return TrackerSnapshot{}, err
		}
		if aid == "mint" && ver == 0 {
			out.MintOverallAmount[tid] = amt
		}
	}

	aaEntries, err := decodeITFMap(obj.PerAddrAmount)
	if err != nil {
		return TrackerSnapshot{}, err
	}
	for _, kv := range aaEntries {
		tup, err := decodeITFTuple(kv[0])
		if err != nil || len(tup) != 4 {
			return TrackerSnapshot{}, fmt.Errorf("perAddrAmount key: %s", string(kv[0]))
		}
		aid, _ := decodeITFString(tup[0])
		ver, _ := decodeITFInt64(tup[1])
		actor, _ := decodeITFString(tup[2])
		tid, _ := decodeITFInt64(tup[3])
		amt, err := decodeITFInt64(kv[1])
		if err != nil {
			return TrackerSnapshot{}, err
		}
		if aid == "mint" && ver == 0 {
			if out.MintPerToAmount[actor] == nil {
				out.MintPerToAmount[actor] = make(map[int64]int64)
			}
			out.MintPerToAmount[actor][tid] = amt
		}
	}

	return out, nil
}

func decodePerms(raw json.RawMessage) (PermSnapshot, error) {
	var obj struct {
		CanDelete struct {
			Permitted json.RawMessage `json:"permitted"`
			Forbidden json.RawMessage `json:"forbidden"`
		} `json:"canDelete"`
		NoForcefulPostMint  bool `json:"noForcefulPostMint"`
		DisablePoolCreation bool `json:"disablePoolCreation"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return PermSnapshot{}, err
	}
	forb, err := decodeRangeList(obj.CanDelete.Forbidden)
	if err != nil {
		return PermSnapshot{}, err
	}
	perm, err := decodeRangeList(obj.CanDelete.Permitted)
	if err != nil {
		return PermSnapshot{}, err
	}
	return PermSnapshot{
		CanDeleteForbidden:  forb,
		CanDeletePermitted:  perm,
		NoForcefulPostMint:  obj.NoForcefulPostMint,
		DisablePoolCreation: obj.DisablePoolCreation,
	}, nil
}
