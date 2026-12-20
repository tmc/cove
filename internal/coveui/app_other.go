//go:build !(darwin && arm64)

package coveui

import "errors"

// ErrUnsupported is returned when the native SwiftUI interface is invoked on
// a platform other than darwin/arm64.
var ErrUnsupported = errors.New("coveui: native swiftui requires darwin/arm64")

// Run launches the native Cove interface. On platforms other than darwin/arm64
// it returns ErrUnsupported.
func Run() error {
	return ErrUnsupported
}
