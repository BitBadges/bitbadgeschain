package types

import "slices"

func getDuplicatesAndNonDuplicates(list1 []string, list2 []string) ([]string, []string) {
	duplicates := []string{}
	inListOneButNotTwo := []string{}

	if len(list1)*len(list2) <= 32 {
		for _, address := range list1 {
			if slices.Contains(list2, address) {
				duplicates = append(duplicates, address)
			} else {
				inListOneButNotTwo = append(inListOneButNotTwo, address)
			}
		}
		return duplicates, inListOneButNotTwo
	}

	// Create a map for O(1) lookup instead of O(n) nested loop
	list2Map := make(map[string]struct{}, len(list2))
	for _, address := range list2 {
		list2Map[address] = struct{}{}
	}

	for _, address := range list1 {
		if _, ok := list2Map[address]; ok {
			duplicates = append(duplicates, address)
		} else {
			inListOneButNotTwo = append(inListOneButNotTwo, address)
		}
	}

	return duplicates, inListOneButNotTwo
}

func filterInList(list1 []string, list2 []string, wantPresent bool) []string {
	out := []string{}
	if len(list1)*len(list2) <= 32 {
		for _, address := range list1 {
			if slices.Contains(list2, address) == wantPresent {
				out = append(out, address)
			}
		}
		return out
	}
	list2Map := make(map[string]struct{}, len(list2))
	for _, address := range list2 {
		list2Map[address] = struct{}{}
	}
	for _, address := range list1 {
		_, ok := list2Map[address]
		if ok == wantPresent {
			out = append(out, address)
		}
	}
	return out
}

func cloneStrings(src []string) []string {
	dst := make([]string, len(src))
	copy(dst, src)
	return dst
}

// Each address list has a list of addresses and a boolean whitelist.
// Four cases (toRemove.Whitelist, addressList.Whitelist):
//  1. (true, true) - Remove ABC from BCD
//     Removed - duplicates from toRemove.Addresses and addressList.Addresses (BC)
//     Remaining - non-duplicates from addressList.Addresses (D)
//  2. (false, true) - Remove All but ABC from BCD
//     Removed - non-duplicates from addressList.Addresses (D)
//     Remaining - duplicates from toRemove.Addresses and addressList.Addresses (BC)
//  3. (true, false) - Remove ABC from All but BCD
//     Removed - non-duplicates from toRemove.Addresses (A)
//     Remaining - everyone but combined list of toRemove.Addresses and addressList.Addresses (everyone but ABCD)
//  4. (false, false) - Remove All but ABC from All but BCD
//     Removed - everyone but combined list of toRemove.Addresses and addressList.Addresses (everyone but ABCD)
//     Remaining - non-duplicates from toRemove.Addresses (A)
func RemoveAddressListFromAddressList(listToRemove *AddressList, addressList *AddressList) (*AddressList, *AddressList) {
	// Validate input parameters
	if listToRemove == nil {
		panic("listToRemove cannot be nil")
	}
	if addressList == nil {
		panic("addressList cannot be nil")
	}

	// Zero-map fast path when either address slice is empty.
	if len(listToRemove.Addresses) == 0 || len(addressList.Addresses) == 0 {
		return removeAddressListEmptyFastPath(listToRemove, addressList)
	}

	// Zero-map 1x1 fast path (common case for single-address / single-approvalId permissions).
	if len(listToRemove.Addresses) == 1 && len(addressList.Addresses) == 1 {
		a := listToRemove.Addresses[0]
		b := addressList.Addresses[0]
		if a == b {
			switch {
			case listToRemove.Whitelist && addressList.Whitelist:
				return &AddressList{Whitelist: true, Addresses: []string{}}, &AddressList{Whitelist: true, Addresses: []string{a}}
			case !listToRemove.Whitelist && addressList.Whitelist:
				return &AddressList{Whitelist: true, Addresses: []string{a}}, &AddressList{Whitelist: true, Addresses: []string{}}
			case listToRemove.Whitelist && !addressList.Whitelist:
				return &AddressList{Whitelist: false, Addresses: []string{a}}, &AddressList{Whitelist: true, Addresses: []string{}}
			default:
				return &AddressList{Whitelist: true, Addresses: []string{}}, &AddressList{Whitelist: false, Addresses: []string{a}}
			}
		}
		switch {
		case listToRemove.Whitelist && addressList.Whitelist:
			return &AddressList{Whitelist: true, Addresses: []string{b}}, &AddressList{Whitelist: true, Addresses: []string{}}
		case !listToRemove.Whitelist && addressList.Whitelist:
			return &AddressList{Whitelist: true, Addresses: []string{}}, &AddressList{Whitelist: true, Addresses: []string{b}}
		case listToRemove.Whitelist && !addressList.Whitelist:
			return &AddressList{Whitelist: false, Addresses: []string{b, a}}, &AddressList{Whitelist: true, Addresses: []string{a}}
		default:
			return &AddressList{Whitelist: true, Addresses: []string{a}}, &AddressList{Whitelist: false, Addresses: []string{b, a}}
		}
	}

	removed := &AddressList{}
	remaining := &AddressList{}

	switch {
	case listToRemove.Whitelist && addressList.Whitelist:
		duplicates := filterInList(listToRemove.Addresses, addressList.Addresses, true)
		inListButNotToRemove := filterInList(addressList.Addresses, listToRemove.Addresses, false)
		handleCase1(removed, remaining, duplicates, inListButNotToRemove)
	case !listToRemove.Whitelist && addressList.Whitelist:
		duplicates := filterInList(listToRemove.Addresses, addressList.Addresses, true)
		inListButNotToRemove := filterInList(addressList.Addresses, listToRemove.Addresses, false)
		handleCase2(removed, remaining, duplicates, inListButNotToRemove)
	case listToRemove.Whitelist && !addressList.Whitelist:
		duplicates, inToRemoveButNotList := getDuplicatesAndNonDuplicates(listToRemove.Addresses, addressList.Addresses)
		inListButNotToRemove := filterInList(addressList.Addresses, listToRemove.Addresses, false)
		handleCase3(removed, remaining, duplicates, inToRemoveButNotList, inListButNotToRemove)
	case !listToRemove.Whitelist && !addressList.Whitelist:
		duplicates, inToRemoveButNotList := getDuplicatesAndNonDuplicates(listToRemove.Addresses, addressList.Addresses)
		inListButNotToRemove := filterInList(addressList.Addresses, listToRemove.Addresses, false)
		handleCase4(removed, remaining, duplicates, inToRemoveButNotList, inListButNotToRemove)
	}

	return remaining, removed
}

// removedAddressListOnly computes only the removed AddressList of
// RemoveAddressListFromAddressList(toRemove, base) and whether it is non-empty,
// skipping all remaining-list allocations when only the overlap is needed.
func removedAddressListOnly(toRemove, base *AddressList) (*AddressList, bool) {
	if toRemove == nil {
		panic("listToRemove cannot be nil")
	}
	if base == nil {
		panic("addressList cannot be nil")
	}
	if isEmptyBlacklist(toRemove) && isEmptyBlacklist(base) {
		return &AddressList{Whitelist: false}, true
	}
	toRemoveLen := len(toRemove.Addresses)
	baseLen := len(base.Addresses)
	if toRemoveLen == 0 || baseLen == 0 {
		if toRemoveLen == 0 && baseLen == 0 {
			if !toRemove.Whitelist && !base.Whitelist {
				return &AddressList{Whitelist: false}, true
			}
			return nil, false
		}
		if toRemoveLen == 0 {
			if toRemove.Whitelist {
				return nil, false
			}
			return &AddressList{Whitelist: base.Whitelist, Addresses: cloneStrings(base.Addresses)}, true
		}
		// baseLen == 0 && toRemoveLen > 0
		if base.Whitelist {
			return nil, false
		}
		return &AddressList{Whitelist: toRemove.Whitelist, Addresses: cloneStrings(toRemove.Addresses)}, true
	}

	switch {
	case toRemove.Whitelist && base.Whitelist:
		dups := filterInList(toRemove.Addresses, base.Addresses, true)
		if len(dups) == 0 {
			return nil, false
		}
		return &AddressList{Whitelist: true, Addresses: dups}, true
	case !toRemove.Whitelist && base.Whitelist:
		rem := filterInList(base.Addresses, toRemove.Addresses, false)
		if len(rem) == 0 {
			return nil, false
		}
		return &AddressList{Whitelist: true, Addresses: rem}, true
	case toRemove.Whitelist && !base.Whitelist:
		rem := filterInList(toRemove.Addresses, base.Addresses, false)
		if len(rem) == 0 {
			return nil, false
		}
		return &AddressList{Whitelist: true, Addresses: rem}, true
	default:
		duplicates, inToRemoveButNotList := getDuplicatesAndNonDuplicates(toRemove.Addresses, base.Addresses)
		inListButNotToRemove := filterInList(base.Addresses, toRemove.Addresses, false)
		removed := &AddressList{Whitelist: false}
		if total := len(inListButNotToRemove) + len(inToRemoveButNotList) + len(duplicates); total > 0 {
			combined := make([]string, 0, total)
			combined = append(combined, inListButNotToRemove...)
			combined = append(combined, inToRemoveButNotList...)
			combined = append(combined, duplicates...)
			removed.Addresses = combined
		}
		return removed, true
	}
}

// hasAddressListRemainder reports whether the remaining AddressList returned by
// RemoveAddressListFromAddressList(toRemove, base) is non-empty, without allocating
// any output AddressList or string slices.
func hasAddressListRemainder(toRemove, base *AddressList) bool {
	switch {
	case toRemove.Whitelist && !base.Whitelist:
		// Case 3: remaining is always a blacklist (never empty).
		return true
	case toRemove.Whitelist && base.Whitelist:
		// Case 1: remaining is base \ toRemove.
		if len(base.Addresses) == 0 {
			return false
		}
		if len(toRemove.Addresses) == 0 {
			return true
		}
		if len(toRemove.Addresses)*len(base.Addresses) <= 64 {
			for _, b := range base.Addresses {
				if !slices.Contains(toRemove.Addresses, b) {
					return true
				}
			}
			return false
		}
		set := make(map[string]struct{}, len(toRemove.Addresses))
		for _, a := range toRemove.Addresses {
			set[a] = struct{}{}
		}
		for _, b := range base.Addresses {
			if _, ok := set[b]; !ok {
				return true
			}
		}
		return false
	case !toRemove.Whitelist && base.Whitelist:
		// Case 2: remaining is toRemove ∩ base.
		if len(toRemove.Addresses) == 0 || len(base.Addresses) == 0 {
			return false
		}
		if len(toRemove.Addresses)*len(base.Addresses) <= 64 {
			for _, a := range toRemove.Addresses {
				if slices.Contains(base.Addresses, a) {
					return true
				}
			}
			return false
		}
		set := make(map[string]struct{}, len(base.Addresses))
		for _, b := range base.Addresses {
			set[b] = struct{}{}
		}
		for _, a := range toRemove.Addresses {
			if _, ok := set[a]; ok {
				return true
			}
		}
		return false
	default:
		// Case 4 (!toRemove.Whitelist && !base.Whitelist): remaining is toRemove \ base.
		if len(toRemove.Addresses) == 0 {
			return false
		}
		if len(base.Addresses) == 0 {
			return true
		}
		if len(toRemove.Addresses)*len(base.Addresses) <= 64 {
			for _, a := range toRemove.Addresses {
				if !slices.Contains(base.Addresses, a) {
					return true
				}
			}
			return false
		}
		set := make(map[string]struct{}, len(base.Addresses))
		for _, b := range base.Addresses {
			set[b] = struct{}{}
		}
		for _, a := range toRemove.Addresses {
			if _, ok := set[a]; !ok {
				return true
			}
		}
		return false
	}
}

func removeAddressListEmptyFastPath(listToRemove, addressList *AddressList) (*AddressList, *AddressList) {
	toRemoveLen := len(listToRemove.Addresses)
	addrListLen := len(addressList.Addresses)

	if toRemoveLen == 0 && addrListLen == 0 {
		switch {
		case addressList.Whitelist:
			// Cases 1 (T,T) and 2 (F,T): both empty whitelists
			return &AddressList{Whitelist: true, Addresses: []string{}}, &AddressList{Whitelist: true, Addresses: []string{}}
		case listToRemove.Whitelist:
			// Case 3 (T,F): remaining is blacklist(nil), removed is whitelist([])
			return &AddressList{Whitelist: false}, &AddressList{Whitelist: true, Addresses: []string{}}
		default:
			// Case 4 (F,F): remaining is whitelist([]), removed is blacklist(nil)
			return &AddressList{Whitelist: true, Addresses: []string{}}, &AddressList{Whitelist: false}
		}
	}

	if toRemoveLen == 0 {
		// addressList.Addresses is non-empty; duplicates=[], inToRemoveButNotList=[], inListButNotToRemove=copy(addressList.Addresses)
		addrCopy := cloneStrings(addressList.Addresses)
		switch {
		case listToRemove.Whitelist && addressList.Whitelist:
			return &AddressList{Whitelist: true, Addresses: addrCopy}, &AddressList{Whitelist: true, Addresses: []string{}}
		case !listToRemove.Whitelist && addressList.Whitelist:
			return &AddressList{Whitelist: true, Addresses: []string{}}, &AddressList{Whitelist: true, Addresses: addrCopy}
		case listToRemove.Whitelist && !addressList.Whitelist:
			return &AddressList{Whitelist: false, Addresses: addrCopy}, &AddressList{Whitelist: true, Addresses: []string{}}
		default:
			return &AddressList{Whitelist: true, Addresses: []string{}}, &AddressList{Whitelist: false, Addresses: addrCopy}
		}
	}

	// addrListLen == 0 && toRemoveLen > 0: duplicates=[], inListButNotToRemove=[], inToRemoveButNotList=copy(listToRemove.Addresses)
	switch {
	case addressList.Whitelist:
		// Cases 1 (T,T) and 2 (F,T): both remaining and removed are empty whitelists
		return &AddressList{Whitelist: true, Addresses: []string{}}, &AddressList{Whitelist: true, Addresses: []string{}}
	case listToRemove.Whitelist:
		// Case 3 (T,F): distinct non-aliased copies for remaining and removed
		return &AddressList{Whitelist: false, Addresses: cloneStrings(listToRemove.Addresses)}, &AddressList{Whitelist: true, Addresses: cloneStrings(listToRemove.Addresses)}
	default:
		// Case 4 (F,F): distinct non-aliased copies for remaining and removed
		return &AddressList{Whitelist: true, Addresses: cloneStrings(listToRemove.Addresses)}, &AddressList{Whitelist: false, Addresses: cloneStrings(listToRemove.Addresses)}
	}
}

// Case 1: (true, true) - Remove ABC from BCD
func handleCase1(removed, remaining *AddressList, duplicates, inListButNotToRemove []string) {
	removed.Whitelist = true
	removed.Addresses = duplicates

	remaining.Whitelist = true
	remaining.Addresses = inListButNotToRemove
}

// Case 2: (false, true) - Remove All but ABC from BCD
func handleCase2(removed, remaining *AddressList, duplicates, inListButNotToRemove []string) {
	removed.Whitelist = true
	removed.Addresses = inListButNotToRemove

	remaining.Whitelist = true
	remaining.Addresses = duplicates
}

// Case 3: (true, false) - Remove ABC from All but BCD
func handleCase3(removed, remaining *AddressList, duplicates, inToRemoveButNotList, inListButNotToRemove []string) {
	removed.Whitelist = true
	removed.Addresses = inToRemoveButNotList

	remaining.Whitelist = false
	if total := len(inListButNotToRemove) + len(inToRemoveButNotList) + len(duplicates); total > 0 {
		combined := make([]string, 0, total)
		combined = append(combined, inListButNotToRemove...)
		combined = append(combined, inToRemoveButNotList...)
		combined = append(combined, duplicates...)
		remaining.Addresses = combined
	}
}

// Case 4: (false, false) - Remove All but ABC from All but BCD
func handleCase4(removed, remaining *AddressList, duplicates, inToRemoveButNotList, inListButNotToRemove []string) {
	removed.Whitelist = false
	if total := len(inListButNotToRemove) + len(inToRemoveButNotList) + len(duplicates); total > 0 {
		combined := make([]string, 0, total)
		combined = append(combined, inListButNotToRemove...)
		combined = append(combined, inToRemoveButNotList...)
		combined = append(combined, duplicates...)
		removed.Addresses = combined
	}

	remaining.Whitelist = true
	remaining.Addresses = inToRemoveButNotList
}
