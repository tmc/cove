// Package coveui implements the native macOS SwiftUI interface for Cove in pure Go.
//
// It requires zero cgo (CGO_ENABLED=0) and zero Swift toolchain by driving
// AppKit and SwiftUI directly through [github.com/tmc/swiftui].
//
// Design tokens (Display-P3 themes, corner radii, stroke widths, and
// [MaterialStyle] definitions) live in tokens_gen.go. Fleet discovery scans
// VM bundles under [DefaultVMsDir] via [ScanVMs]. Call [Run] on the main
// goroutine on darwin/arm64 to start the native interface.
package coveui
