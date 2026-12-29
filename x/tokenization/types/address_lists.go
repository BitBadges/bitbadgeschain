package types

func getDuplicatesAndNonDuplicates(list1 []string, list2 []string) ([]string, []string) {
	duplicates := []string{}
	inListOneButNotTwo := []string{}

	// Create a map for O(1) lookup instead of O(n) nested loop
	list2Map := make(map[string]bool, len(list2))
	for _, address := range list2 {
		list2Map[address] = true
	}

	for _, address := range list1 {
		// Check if address is in list2 using map lookup
		if list2Map[address] {
			duplicates = append(duplicates, address)
		} else {
			inListOneButNotTwo = append(inListOneButNotTwo, address)
		}
	}

	return duplicates, inListOneButNotTwo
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

	duplicates, inToRemoveButNotList := getDuplicatesAndNonDuplicates(listToRemove.Addresses, addressList.Addresses)
	_, inListButNotToRemove := getDuplicatesAndNonDuplicates(addressList.Addresses, listToRemove.Addresses)

	removed := &AddressList{}
	remaining := &AddressList{}

	switch {
	case listToRemove.Whitelist && addressList.Whitelist:
		handleCase1(removed, remaining, duplicates, inListButNotToRemove)
	case !listToRemove.Whitelist && addressList.Whitelist:
		handleCase2(removed, remaining, duplicates, inListButNotToRemove)
	case listToRemove.Whitelist && !addressList.Whitelist:
		handleCase3(removed, remaining, duplicates, inToRemoveButNotList, inListButNotToRemove)
	case !listToRemove.Whitelist && !addressList.Whitelist:
		handleCase4(removed, remaining, duplicates, inToRemoveButNotList, inListButNotToRemove)
	}

	return remaining, removed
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
