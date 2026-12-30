package keeper

import (
	"encoding/json"
	"strconv"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

// appendJSONString appends s encoded identically to encoding/json.Marshal(s)
// (including HTML escaping of '<', '>', '&', control characters, and non-ASCII
// sequences). Pure printable ASCII without special characters is written directly
// with zero allocations.
func appendJSONString(dst []byte, s string) []byte {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c >= 0x80 || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' {
			bz, err := json.Marshal(s)
			if err != nil {
				return append(dst, `""`...)
			}
			return append(dst, bz...)
		}
	}
	dst = append(dst, '"')
	dst = append(dst, s...)
	dst = append(dst, '"')
	return dst
}

// appendUintJSON appends u encoded identically to encoding/json.Marshal(u).
func appendUintJSON(dst []byte, u sdkmath.Uint) ([]byte, error) {
	if u.IsNil() {
		bz, err := u.MarshalJSON()
		if err != nil {
			return nil, err
		}
		return append(dst, bz...), nil
	}
	dst = append(dst, '"')
	if bi := u.BigIntMut(); bi.IsUint64() {
		dst = strconv.AppendUint(dst, bi.Uint64(), 10)
	} else {
		dst = bi.Append(dst, 10)
	}
	dst = append(dst, '"')
	return dst, nil
}

func marshalUintJSON(u sdkmath.Uint) (string, error) {
	var stack [32]byte
	buf, err := appendUintJSON(stack[:0], u)
	if err != nil {
		return "", err
	}
	return string(buf), nil
}

func appendUintRangeJSON(dst []byte, r *types.UintRange) ([]byte, error) {
	if r == nil {
		return append(dst, "null"...), nil
	}
	var err error
	dst = append(dst, `{"start":`...)
	dst, err = appendUintJSON(dst, r.Start)
	if err != nil {
		return nil, err
	}
	dst = append(dst, `,"end":`...)
	dst, err = appendUintJSON(dst, r.End)
	if err != nil {
		return nil, err
	}
	dst = append(dst, '}')
	return dst, nil
}

func appendUintRangesJSON(dst []byte, ranges []*types.UintRange) ([]byte, error) {
	if ranges == nil {
		return append(dst, "null"...), nil
	}
	dst = append(dst, '[')
	var err error
	for i, r := range ranges {
		if i > 0 {
			dst = append(dst, ',')
		}
		dst, err = appendUintRangeJSON(dst, r)
		if err != nil {
			return nil, err
		}
	}
	dst = append(dst, ']')
	return dst, nil
}

func appendBalanceJSON(dst []byte, b *types.Balance) ([]byte, error) {
	if b == nil {
		return append(dst, "null"...), nil
	}
	var err error
	dst = append(dst, `{"amount":`...)
	dst, err = appendUintJSON(dst, b.Amount)
	if err != nil {
		return nil, err
	}
	if len(b.OwnershipTimes) > 0 {
		dst = append(dst, `,"ownershipTimes":`...)
		dst, err = appendUintRangesJSON(dst, b.OwnershipTimes)
		if err != nil {
			return nil, err
		}
	}
	if len(b.TokenIds) > 0 {
		dst = append(dst, `,"tokenIds":`...)
		dst, err = appendUintRangesJSON(dst, b.TokenIds)
		if err != nil {
			return nil, err
		}
	}
	dst = append(dst, '}')
	return dst, nil
}

func appendBalancesJSON(dst []byte, balances []*types.Balance) ([]byte, error) {
	if balances == nil {
		return append(dst, "null"...), nil
	}
	dst = append(dst, '[')
	var err error
	for i, b := range balances {
		if i > 0 {
			dst = append(dst, ',')
		}
		dst, err = appendBalanceJSON(dst, b)
		if err != nil {
			return nil, err
		}
	}
	dst = append(dst, ']')
	return dst, nil
}

func marshalBalancesJSON(balances []*types.Balance) (string, error) {
	if balances == nil {
		return "null", nil
	}
	if len(balances) == 0 {
		return "[]", nil
	}
	var stack [256]byte
	var buf []byte
	if est := len(balances) * 128; est <= len(stack) {
		buf = stack[:0]
	} else {
		buf = make([]byte, 0, est)
	}
	var err error
	buf, err = appendBalancesJSON(buf, balances)
	if err != nil {
		return "", err
	}
	return string(buf), nil
}

func marshalCoinTransfersJSON(cts []CoinTransfers) string {
	if cts == nil {
		return "null"
	}
	if len(cts) == 0 {
		return "[]"
	}
	var stack [256]byte
	var buf []byte
	if est := len(cts) * 192; est <= len(stack) {
		buf = stack[:0]
	} else {
		buf = make([]byte, 0, est)
	}
	buf = append(buf, '[')
	for i := range cts {
		if i > 0 {
			buf = append(buf, ',')
		}
		ct := &cts[i]
		buf = append(buf, `{"From":`...)
		buf = appendJSONString(buf, ct.From)
		buf = append(buf, `,"To":`...)
		buf = appendJSONString(buf, ct.To)
		buf = append(buf, `,"Amount":`...)
		buf = appendJSONString(buf, ct.Amount)
		buf = append(buf, `,"Denom":`...)
		buf = appendJSONString(buf, ct.Denom)
		if ct.IsProtocolFee {
			buf = append(buf, `,"IsProtocolFee":true}`...)
		} else {
			buf = append(buf, `,"IsProtocolFee":false}`...)
		}
	}
	buf = append(buf, ']')
	return string(buf)
}

func marshalApprovalsUsedJSON(aus []ApprovalsUsed) string {
	if aus == nil {
		return "null"
	}
	if len(aus) == 0 {
		return "[]"
	}
	var stack [256]byte
	var buf []byte
	if est := len(aus) * 160; est <= len(stack) {
		buf = stack[:0]
	} else {
		buf = make([]byte, 0, est)
	}
	buf = append(buf, '[')
	for i := range aus {
		if i > 0 {
			buf = append(buf, ',')
		}
		au := &aus[i]
		buf = append(buf, `{"ApprovalId":`...)
		buf = appendJSONString(buf, au.ApprovalId)
		buf = append(buf, `,"ApprovalLevel":`...)
		buf = appendJSONString(buf, au.ApprovalLevel)
		buf = append(buf, `,"ApproverAddress":`...)
		buf = appendJSONString(buf, au.ApproverAddress)
		buf = append(buf, `,"Version":`...)
		buf = appendJSONString(buf, au.Version)
		buf = append(buf, '}')
	}
	buf = append(buf, ']')
	return string(buf)
}

func appendApprovalIdentifierDetailsJSON(dst []byte, d *types.ApprovalIdentifierDetails) ([]byte, error) {
	if d == nil {
		return append(dst, "null"...), nil
	}
	var err error
	dst = append(dst, '{')
	wroteField := false
	if d.ApprovalId != "" {
		dst = append(dst, `"approvalId":`...)
		dst = appendJSONString(dst, d.ApprovalId)
		wroteField = true
	}
	if d.ApprovalLevel != "" {
		if wroteField {
			dst = append(dst, ',')
		}
		dst = append(dst, `"approvalLevel":`...)
		dst = appendJSONString(dst, d.ApprovalLevel)
		wroteField = true
	}
	if d.ApproverAddress != "" {
		if wroteField {
			dst = append(dst, ',')
		}
		dst = append(dst, `"approverAddress":`...)
		dst = appendJSONString(dst, d.ApproverAddress)
		wroteField = true
	}
	if wroteField {
		dst = append(dst, ',')
	}
	dst = append(dst, `"version":`...)
	dst, err = appendUintJSON(dst, d.Version)
	if err != nil {
		return nil, err
	}
	dst = append(dst, '}')
	return dst, nil
}

// tryMarshalMsgTransferTokensJSON fast-encodes *types.MsgTransferTokens identically to
// encoding/json.Marshal(msg) when no complex proof/precalculation sub-objects are present.
// Returns ("", false, nil) to fall back to encoding/json.Marshal otherwise.
func tryMarshalMsgTransferTokensJSON(msg *types.MsgTransferTokens) (string, bool, error) {
	if msg == nil {
		return "null", true, nil
	}
	for _, tr := range msg.Transfers {
		if tr == nil {
			continue
		}
		if tr.PrecalculateBalancesFromApproval != nil || len(tr.MerkleProofs) > 0 || len(tr.EthSignatureProofs) > 0 {
			return "", false, nil
		}
	}

	var stack [512]byte
	var buf []byte
	est := 96 + len(msg.Creator) + len(msg.Transfers)*256
	if est <= len(stack) {
		buf = stack[:0]
	} else {
		buf = make([]byte, 0, est)
	}

	var err error
	buf = append(buf, '{')
	wroteTop := false
	if msg.Creator != "" {
		buf = append(buf, `"creator":`...)
		buf = appendJSONString(buf, msg.Creator)
		wroteTop = true
	}
	if wroteTop {
		buf = append(buf, ',')
	}
	buf = append(buf, `"collectionId":`...)
	buf, err = appendUintJSON(buf, msg.CollectionId)
	if err != nil {
		return "", false, err
	}
	if len(msg.Transfers) > 0 {
		buf = append(buf, `,"transfers":[`...)
		for i, tr := range msg.Transfers {
			if i > 0 {
				buf = append(buf, ',')
			}
			if tr == nil {
				buf = append(buf, "null"...)
				continue
			}
			buf = append(buf, '{')
			wrote := false
			if tr.From != "" {
				buf = append(buf, `"from":`...)
				buf = appendJSONString(buf, tr.From)
				wrote = true
			}
			if len(tr.ToAddresses) > 0 {
				if wrote {
					buf = append(buf, ',')
				}
				buf = append(buf, `"toAddresses":[`...)
				for j, addr := range tr.ToAddresses {
					if j > 0 {
						buf = append(buf, ',')
					}
					buf = appendJSONString(buf, addr)
				}
				buf = append(buf, ']')
				wrote = true
			}
			if len(tr.Balances) > 0 {
				if wrote {
					buf = append(buf, ',')
				}
				buf = append(buf, `"balances":`...)
				buf, err = appendBalancesJSON(buf, tr.Balances)
				if err != nil {
					return "", false, err
				}
				wrote = true
			}
			if tr.Memo != "" {
				if wrote {
					buf = append(buf, ',')
				}
				buf = append(buf, `"memo":`...)
				buf = appendJSONString(buf, tr.Memo)
				wrote = true
			}
			if len(tr.PrioritizedApprovals) > 0 {
				if wrote {
					buf = append(buf, ',')
				}
				buf = append(buf, `"prioritizedApprovals":[`...)
				for j, pa := range tr.PrioritizedApprovals {
					if j > 0 {
						buf = append(buf, ',')
					}
					buf, err = appendApprovalIdentifierDetailsJSON(buf, pa)
					if err != nil {
						return "", false, err
					}
				}
				buf = append(buf, ']')
				wrote = true
			}
			if tr.OnlyCheckPrioritizedCollectionApprovals {
				if wrote {
					buf = append(buf, ',')
				}
				buf = append(buf, `"onlyCheckPrioritizedCollectionApprovals":true`...)
				wrote = true
			}
			if tr.OnlyCheckPrioritizedIncomingApprovals {
				if wrote {
					buf = append(buf, ',')
				}
				buf = append(buf, `"onlyCheckPrioritizedIncomingApprovals":true`...)
				wrote = true
			}
			if tr.OnlyCheckPrioritizedOutgoingApprovals {
				if wrote {
					buf = append(buf, ',')
				}
				buf = append(buf, `"onlyCheckPrioritizedOutgoingApprovals":true`...)
			}
			buf = append(buf, '}')
		}
		buf = append(buf, ']')
	}
	buf = append(buf, '}')
	return string(buf), true, nil
}
