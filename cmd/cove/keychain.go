// keychain.go — Native macOS keychain access via github.com/tmc/apple/security
// and github.com/tmc/apple/corefoundation.
//
// Used by gateway_token.go to store the cove serve master token as a generic
// password without shelling out to /usr/bin/security.

package main

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"github.com/tmc/apple/corefoundation"
	"github.com/tmc/apple/security"
)

const (
	kCFStringEncodingUTF8 uint32 = uint32(corefoundation.KCFStringEncodingUTF8)

	errSecSuccess       int32 = 0
	errSecItemNotFound  int32 = -25300
	errSecDuplicateItem int32 = -25299
	errSecAuthFailed    int32 = -25293
	errSecNotAvailable  int32 = -25291
	errSecUserCanceled  int32 = -128
)

// errKeychainNotFound is returned by KeychainGetGenericPassword when no item exists.
var errKeychainNotFound = errors.New("keychain item not found")

// errKeychainUnavailable signals the keychain subsystem isn't usable in this process.
var errKeychainUnavailable = errors.New("keychain unavailable")

var (
	keychainKeysOnce sync.Once
	secKeyClass      corefoundation.CFStringRef
	secKeyService    corefoundation.CFStringRef
	secKeyAccount    corefoundation.CFStringRef
	secKeyLabel      corefoundation.CFStringRef
	secKeyDesc       corefoundation.CFStringRef
	secKeyValueData  corefoundation.CFStringRef
	secKeyReturnData corefoundation.CFStringRef
	secClassGenPass  corefoundation.CFStringRef
)

func initKeychainKeys() {
	keychainKeysOnce.Do(func() {
		makeKey := func(s string) corefoundation.CFStringRef {
			if s == "" {
				return 0
			}
			return corefoundation.CFStringCreateWithCString(0, s, corefoundation.CFStringEncoding(corefoundation.KCFStringEncodingUTF8))
		}
		secKeyClass = makeKey(security.KSecClass)
		secKeyService = makeKey(security.KSecAttrService)
		secKeyAccount = makeKey(security.KSecAttrAccount)
		secKeyLabel = makeKey(security.KSecAttrLabel)
		secKeyDesc = makeKey(security.KSecAttrDescription)
		secKeyValueData = makeKey(security.KSecValueData)
		secKeyReturnData = makeKey(security.KSecReturnData)
		secClassGenPass = makeKey(security.KSecClassGenericPassword)
	})
}

func keychainAvailableNative() bool {
	initKeychainKeys()
	return secKeyClass != 0 && secKeyService != 0 && secKeyAccount != 0 &&
		secKeyValueData != 0 && secKeyReturnData != 0 && secClassGenPass != 0 &&
		corefoundation.KCFBooleanTrue != 0
}

// cfTypeRef converts an opaque CoreFoundation uintptr handle to CFTypeRef
// without triggering go vet's unsafeptr check.
func cfTypeRef(u uintptr) corefoundation.CFTypeRef {
	return *(*corefoundation.CFTypeRef)(unsafe.Pointer(&u))
}

func cfReleaseHandle(u uintptr) {
	if u != 0 {
		corefoundation.CFRelease(cfTypeRef(u))
	}
}

// newCFString creates a CFStringRef from a Go string. Caller must cfReleaseHandle it.
func newCFString(s string) (corefoundation.CFStringRef, error) {
	ref := corefoundation.CFStringCreateWithCString(0, s, corefoundation.CFStringEncoding(corefoundation.KCFStringEncodingUTF8))
	if ref == 0 {
		return 0, fmt.Errorf("CFStringCreateWithCString returned nil for %q", s)
	}
	return ref, nil
}

// newCFData creates a CFDataRef from a byte slice. Caller must CFRelease it.
func newCFData(b []byte) corefoundation.CFDataRef {
	if len(b) == 0 {
		return corefoundation.CFDataCreate(0, nil, 0)
	}
	return corefoundation.CFDataCreate(0, b, len(b))
}

// newCFDict builds a CFDictionaryRef from parallel key/value uintptr slices.
// Caller must CFRelease the returned ref.
func newCFDict(keys, values []uintptr) corefoundation.CFDictionaryRef {
	if len(keys) != len(values) || len(keys) == 0 {
		return 0
	}
	keyCB := corefoundation.KCFTypeDictionaryKeyCallBacks
	valCB := corefoundation.KCFTypeDictionaryValueCallBacks
	return corefoundation.CFDictionaryCreate(
		0,
		unsafe.Pointer(&keys[0]),
		unsafe.Pointer(&values[0]),
		len(keys),
		&keyCB,
		&valCB,
	)
}

// cfDataBytes extracts a copy of bytes from a CFDataRef.
func cfDataBytes(dataRef corefoundation.CFDataRef) []byte {
	if dataRef == 0 {
		return nil
	}
	length := corefoundation.CFDataGetLength(dataRef)
	if length <= 0 {
		return []byte{}
	}
	ptr := corefoundation.CFDataGetBytePtr(dataRef)
	if ptr == nil {
		return nil
	}
	out := make([]byte, length)
	copy(out, unsafe.Slice(ptr, length))
	return out
}

// KeychainSetGenericPassword stores a generic password. If an item with the same
// service+account already exists it is updated. Label and description are visible
// in Keychain Access and in macOS access prompts.
func KeychainSetGenericPassword(service, account, label, description string, data []byte) error {
	if !keychainAvailableNative() {
		return errKeychainUnavailable
	}

	svcRef, err := newCFString(service)
	if err != nil {
		return errKeychainUnavailable
	}
	defer cfReleaseHandle(uintptr(svcRef))

	accRef, err := newCFString(account)
	if err != nil {
		return errKeychainUnavailable
	}
	defer cfReleaseHandle(uintptr(accRef))

	lblRef, err := newCFString(label)
	if err != nil {
		return errKeychainUnavailable
	}
	defer cfReleaseHandle(uintptr(lblRef))

	descRef, err := newCFString(description)
	if err != nil {
		return errKeychainUnavailable
	}
	defer cfReleaseHandle(uintptr(descRef))

	dataRef := newCFData(data)
	if dataRef == 0 {
		return errKeychainUnavailable
	}
	defer cfReleaseHandle(uintptr(dataRef))

	keys := []uintptr{uintptr(secKeyClass), uintptr(secKeyService), uintptr(secKeyAccount), uintptr(secKeyLabel), uintptr(secKeyDesc), uintptr(secKeyValueData)}
	vals := []uintptr{uintptr(secClassGenPass), uintptr(svcRef), uintptr(accRef), uintptr(lblRef), uintptr(descRef), uintptr(dataRef)}
	dict := newCFDict(keys, vals)
	if dict == 0 {
		return errKeychainUnavailable
	}
	defer cfReleaseHandle(uintptr(dict))

	status := security.SecItemAdd(dict, nil)
	if status == errSecDuplicateItem {
		return keychainUpdate(svcRef, accRef, dataRef)
	}
	if status != errSecSuccess {
		return keychainStatusError("SecItemAdd", status)
	}
	return nil
}

// keychainUpdate calls SecItemUpdate to replace the data of an existing item.
func keychainUpdate(svcRef, accRef corefoundation.CFStringRef, dataRef corefoundation.CFDataRef) error {
	queryKeys := []uintptr{uintptr(secKeyClass), uintptr(secKeyService), uintptr(secKeyAccount)}
	queryVals := []uintptr{uintptr(secClassGenPass), uintptr(svcRef), uintptr(accRef)}
	query := newCFDict(queryKeys, queryVals)
	if query == 0 {
		return errKeychainUnavailable
	}
	defer cfReleaseHandle(uintptr(query))

	updateKeys := []uintptr{uintptr(secKeyValueData)}
	updateVals := []uintptr{uintptr(dataRef)}
	update := newCFDict(updateKeys, updateVals)
	if update == 0 {
		return errKeychainUnavailable
	}
	defer cfReleaseHandle(uintptr(update))

	status := security.SecItemUpdate(query, update)
	if status != errSecSuccess {
		return keychainStatusError("SecItemUpdate", status)
	}
	return nil
}

// KeychainGetGenericPassword retrieves stored data. Returns errKeychainNotFound if
// absent, or errKeychainUnavailable for any other error.
func KeychainGetGenericPassword(service, account string) ([]byte, error) {
	if !keychainAvailableNative() {
		return nil, errKeychainUnavailable
	}

	svcRef, err := newCFString(service)
	if err != nil {
		return nil, errKeychainUnavailable
	}
	defer cfReleaseHandle(uintptr(svcRef))

	accRef, err := newCFString(account)
	if err != nil {
		return nil, errKeychainUnavailable
	}
	defer cfReleaseHandle(uintptr(accRef))

	keys := []uintptr{uintptr(secKeyClass), uintptr(secKeyService), uintptr(secKeyAccount), uintptr(secKeyReturnData)}
	vals := []uintptr{uintptr(secClassGenPass), uintptr(svcRef), uintptr(accRef), uintptr(corefoundation.KCFBooleanTrue)}
	query := newCFDict(keys, vals)
	if query == 0 {
		return nil, errKeychainUnavailable
	}
	defer cfReleaseHandle(uintptr(query))

	var result corefoundation.CFTypeRef
	status := security.SecItemCopyMatching(query, &result)
	if status == errSecItemNotFound {
		return nil, errKeychainNotFound
	}
	if status != errSecSuccess {
		return nil, keychainStatusError("SecItemCopyMatching", status)
	}
	if result == nil {
		return nil, errKeychainUnavailable
	}
	defer corefoundation.CFRelease(result)

	return cfDataBytes(corefoundation.CFDataRef(result)), nil
}

// KeychainDeleteGenericPassword removes the item. Idempotent — returns nil if absent.
func KeychainDeleteGenericPassword(service, account string) error {
	if !keychainAvailableNative() {
		return errKeychainUnavailable
	}

	svcRef, err := newCFString(service)
	if err != nil {
		return errKeychainUnavailable
	}
	defer cfReleaseHandle(uintptr(svcRef))

	accRef, err := newCFString(account)
	if err != nil {
		return errKeychainUnavailable
	}
	defer cfReleaseHandle(uintptr(accRef))

	keys := []uintptr{uintptr(secKeyClass), uintptr(secKeyService), uintptr(secKeyAccount)}
	vals := []uintptr{uintptr(secClassGenPass), uintptr(svcRef), uintptr(accRef)}
	query := newCFDict(keys, vals)
	if query == 0 {
		return errKeychainUnavailable
	}
	defer cfReleaseHandle(uintptr(query))

	status := security.SecItemDelete(query)
	if status == errSecItemNotFound {
		return nil
	}
	if status != errSecSuccess {
		return keychainStatusError("SecItemDelete", status)
	}
	return nil
}

func keychainStatusError(op string, status int32) error {
	switch status {
	case errSecAuthFailed, errSecUserCanceled, errSecNotAvailable:
		return errKeychainUnavailable
	default:
		return fmt.Errorf("%s: OSStatus %d", op, status)
	}
}
