//go:build darwin

package main

import (
	"fmt"
	"sync"

	"github.com/tmc/apple/corefoundation"
	"github.com/tmc/apple/security"
)

var (
	appSandboxEntitlementOnce sync.Once
	appSandboxEntitlementOK   bool
)

func appleAppSandboxEntitlement() bool {
	appSandboxEntitlementOnce.Do(func() {
		appSandboxEntitlementOK, _ = currentProcessHasEntitlement("com.apple.security.app-sandbox")
	})
	return appSandboxEntitlementOK
}

func currentProcessHasEntitlement(name string) (bool, error) {
	task := security.SecTaskCreateFromSelf(0)
	if task == 0 {
		return false, fmt.Errorf("create security task")
	}
	defer cfReleaseHandle(uintptr(task))

	key := corefoundation.CFStringCreateWithCString(0, name, corefoundation.CFStringEncoding(kCFStringEncodingUTF8))
	if key == 0 {
		return false, fmt.Errorf("create entitlement key %q", name)
	}
	defer cfReleaseHandle(uintptr(key))

	value := security.SecTaskCopyValueForEntitlement(task, key, nil)
	if value == nil {
		return false, nil
	}
	defer corefoundation.CFRelease(value)
	if corefoundation.CFGetTypeID(value) != corefoundation.CFBooleanGetTypeID() {
		return false, nil
	}
	return corefoundation.CFBooleanGetValue(corefoundation.CFBooleanRef(uintptr(value))), nil
}
