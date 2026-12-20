//go:build darwin && arm64

package main

import (
	"testing"

	"github.com/tmc/apple/foundation"
	"github.com/tmc/apple/objc"
)

func requirePrivateVirtualization(t *testing.T) {
	t.Helper()
	ok, err := currentProcessHasEntitlement("com.apple.private.virtualization")
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Skip("requires com.apple.private.virtualization entitlement")
	}
}

func TestPrivateAPI_StateDescription(t *testing.T) {
	t.Skip("_stateDescription causes SIGTRAP on stopped VMs; use -integration for live VM tests")
}

func TestPrivateAPI_NameGetSet(t *testing.T) {
	requirePrivateVirtualization(t)
	_, privVM, queue := requireLiveVM(t)

	if !objc.RespondsToSelector(privVM.ID, objc.Sel("_name")) || !objc.RespondsToSelector(privVM.ID, objc.Sel("_setName:")) {
		t.Skip("_name accessors unavailable")
	}

	testName := "diagnostics-test-vm"
	var initialName, newName string
	queue.Sync(func() {
		nameID := objc.Send[objc.ID](privVM.ID, objc.Sel("_name"))
		initialName = foundation.NSStringFromID(nameID).String()
		objc.Send[objc.ID](privVM.ID, objc.Sel("_setName:"), objc.String(testName))
		nameID = objc.Send[objc.ID](privVM.ID, objc.Sel("_name"))
		newName = foundation.NSStringFromID(nameID).String()
	})
	t.Logf("_name: %q -> %q", initialName, newName)

	if newName != testName {
		t.Errorf("_name after Set_name(%q) = %q", testName, newName)
	}
}

func TestPrivateAPI_CrashContextMessage(t *testing.T) {
	requirePrivateVirtualization(t)
	_, privVM, queue := requireLiveVM(t)

	if !objc.RespondsToSelector(privVM.ID, objc.Sel("_crashContextMessage")) || !objc.RespondsToSelector(privVM.ID, objc.Sel("_setCrashContextMessage:")) {
		t.Skip("_crashContextMessage accessors unavailable")
	}

	testMsg := "test-crash-context-diagnostics"
	var initialMsg, newMsg string
	queue.Sync(func() {
		msgID := objc.Send[objc.ID](privVM.ID, objc.Sel("_crashContextMessage"))
		initialMsg = foundation.NSStringFromID(msgID).String()
		objc.Send[objc.ID](privVM.ID, objc.Sel("_setCrashContextMessage:"), objc.String(testMsg))
		msgID = objc.Send[objc.ID](privVM.ID, objc.Sel("_crashContextMessage"))
		newMsg = foundation.NSStringFromID(msgID).String()
	})
	t.Logf("_crashContextMessage: %q -> %q", initialMsg, newMsg)

	if newMsg != testMsg {
		t.Errorf("_crashContextMessage after Set = %q, want %q", newMsg, testMsg)
	}
}

func TestPrivateAPI_ServiceProcessIdentifier(t *testing.T) {
	t.Skip("_serviceProcessIdentifier causes SIGTRAP on stopped VMs; use -integration for live VM tests")
}

func TestPrivateAPI_ShouldSendHIDReports(t *testing.T) {
	t.Skip("_shouldSendHIDReports causes SIGTRAP on stopped VMs; use -integration for live VM tests")
}

func TestPrivateAPI_CanCreateCore(t *testing.T) {
	t.Skip("_canCreateCore causes SIGTRAP on stopped VMs; use -integration for live VM tests")
}

func TestPrivateAPI_DeviceArrays(t *testing.T) {
	t.Skip("device array accessors cause SIGTRAP on stopped VMs; use -integration for live VM tests")
}

func TestPrivateAPI_PublicState(t *testing.T) {
	t.Skip("State() causes SIGTRAP on stopped VMs; use -integration for live VM tests")
}

func TestPrivateAPI_DiagnosticsSummary(t *testing.T) {
	t.Skip("_stateDescription causes SIGTRAP on stopped VMs; use -integration for live VM tests")
}
