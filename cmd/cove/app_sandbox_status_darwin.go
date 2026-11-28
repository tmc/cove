//go:build darwin

package main

import (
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
		if corefoundation.KCFBooleanTrue == 0 {
			return
		}
		task := security.SecTaskCreateFromSelf(0)
		if task == 0 {
			return
		}
		defer cfReleaseHandle(uintptr(task))

		key := corefoundation.CFStringCreateWithCString(0, "com.apple.security.app-sandbox", corefoundation.CFStringEncoding(kCFStringEncodingUTF8))
		if key == 0 {
			return
		}
		defer cfReleaseHandle(uintptr(key))

		value := security.SecTaskCopyValueForEntitlement(task, key, nil)
		if value == nil {
			return
		}
		defer corefoundation.CFRelease(value)

		appSandboxEntitlementOK = value == cfTypeRef(uintptr(corefoundation.KCFBooleanTrue))
	})
	return appSandboxEntitlementOK
}
