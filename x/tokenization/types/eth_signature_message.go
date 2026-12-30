package types

import (
	"strconv"
	"strings"
)

func decimalDigitCount(n int) int {
	if n < 10 {
		return 1
	}
	if n < 100 {
		return 2
	}
	if n < 1000 {
		return 3
	}
	d := 4
	for v := n / 10000; v > 0; v /= 10 {
		d++
	}
	return d
}

func encodeETHSignatureWithPrefix(prefix string, fields ...string) string {
	totalLen := len(prefix)
	for _, field := range fields {
		totalLen += decimalDigitCount(len(field)) + 1 + len(field)
	}
	var out strings.Builder
	out.Grow(totalLen)
	out.WriteString(prefix)
	var numBuf [20]byte
	for _, field := range fields {
		out.Write(strconv.AppendInt(numBuf[:0], int64(len(field)), 10))
		out.WriteByte(':')
		out.WriteString(field)
	}
	return out.String()
}

func ETHSignatureChallengeMessage(chainID, nonce, initiator, collectionID, approver, level, approvalID, challengeID string) string {
	return encodeETHSignatureWithPrefix("BitBadges ETH Signature Challenge v2\n", chainID, nonce, initiator, collectionID, approver, level, approvalID, challengeID)
}

func ETHSignatureChallengeMessageBound(chainID, nonce, initiator, collectionID, approver, level, approvalID, challengeID, transferDigest string) string {
	return encodeETHSignatureWithPrefix("BitBadges ETH Signature Challenge v3\n", chainID, nonce, initiator, collectionID, approver, level, approvalID, challengeID, transferDigest)
}

func MerkleLeafSignatureMessage(chainID, leaf, initiator, collectionID, approver, approvalLevel, approvalID, challengeTrackerID string) string {
	return encodeETHSignatureWithPrefix("bitbadges-merkle-leaf-v1\n", chainID, leaf, initiator, collectionID, approver, approvalLevel, approvalID, challengeTrackerID)
}

func ETHSignatureTrackerScope(collectionID, approver, level, approvalID, challengeID, nonce string) string {
	return encodeETHSignatureWithPrefix("BitBadges ETH Signature Tracker v2\n", collectionID, approver, level, approvalID, challengeID, nonce)
}
