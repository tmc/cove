package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/corefoundation"
	"github.com/tmc/apple/foundation"
	"github.com/tmc/apple/objc"
	"github.com/tmc/apple/objectivec"
	vz "github.com/tmc/apple/virtualization"
	controlpb "github.com/tmc/cove/proto/controlpb"
)

var copyDropClassCount atomic.Uint64

func newCopyDropVMView(vmDirectory string) vz.VZVirtualMachineView {
	var busy bool
	accept := func(self, sender objc.ID) uint64 {
		view := vz.VZVirtualMachineViewFromID(self)
		if busy || view.VirtualMachine().State() != vz.VZVirtualMachineStateRunning || len(copyDropPaths(sender)) == 0 {
			return 0
		}
		return uint64(appkit.NSDragOperationCopy)
	}
	cls, err := objc.RegisterClass(fmt.Sprintf("CoveCopyDropView_%d", copyDropClassCount.Add(1)), objc.GetClass("VZVirtualMachineView"), nil, nil, []objc.MethodDef{
		{Cmd: objc.RegisterName("draggingEntered:"), Fn: func(self objc.ID, _ objc.SEL, sender objc.ID) uint64 { return accept(self, sender) }},
		{Cmd: objc.RegisterName("draggingUpdated:"), Fn: func(self objc.ID, _ objc.SEL, sender objc.ID) uint64 { return accept(self, sender) }},
		{Cmd: objc.RegisterName("prepareForDragOperation:"), Fn: func(self objc.ID, _ objc.SEL, sender objc.ID) bool { return accept(self, sender) != 0 }},
		{Cmd: objc.RegisterName("performDragOperation:"), Fn: func(self objc.ID, _ objc.SEL, sender objc.ID) bool {
			if accept(self, sender) == 0 {
				return false
			}
			paths := copyDropPaths(sender)
			window := appkit.NSWindowFromID(objc.Send[objc.ID](self, objc.Sel("window")))
			busy = true
			startCopyDrop(window, vmDirectory, paths, func() { busy = false })
			return true
		}},
	})
	if err != nil {
		return vz.NewVZVirtualMachineView()
	}
	id := objc.Send[objc.ID](objc.Send[objc.ID](objc.ID(cls), objc.Sel("alloc")), objc.Sel("init"))
	view := vz.VZVirtualMachineViewFromID(id)
	vmViewAsNSView(view).RegisterForDraggedTypes([]string{"public.file-url", "NSFilenamesPboardType"})
	return view
}

func copyDropPaths(sender objc.ID) []string {
	pb := objc.Send[objc.ID](sender, objc.Sel("draggingPasteboard"))
	classes := foundation.NewArrayWithObject(objectivec.ObjectFromID(objc.ID(objc.GetClass("NSURL"))))
	urls := objc.Send[objc.ID](pb, objc.Sel("readObjectsForClasses:options:"), classes.ID, objc.ID(0))
	var paths []string
	for _, u := range objc.NSArrayToSlice(urls) {
		if !objc.Send[bool](u, objc.Sel("isFileURL")) {
			continue
		}
		p := objc.IDToString(objc.Send[objc.ID](u, objc.Sel("path")))
		if filepath.IsAbs(p) && filepath.Base(p) != string(filepath.Separator) {
			paths = append(paths, p)
		}
	}
	return paths
}

func copyDropDestinations(folder string, paths []string) []string {
	used := make(map[string]bool)
	dests := make([]string, len(paths))
	for i, hostPath := range paths {
		base := filepath.Base(filepath.Clean(hostPath))
		name := base
		ext := filepath.Ext(base)
		for n := 2; used[name]; n++ {
			name = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(base, ext), n, ext)
		}
		used[name] = true
		dests[i] = path.Join("~/Downloads", folder, name)
	}
	return dests
}

type copyDropHUD struct {
	container   appkit.NSView
	titleLabel  appkit.NSTextField
	detailLabel appkit.NSTextField
	spinner     appkit.NSProgressIndicator
	cancelBtn   appkit.NSButton
	dismissed   bool
}

var (
	copyDropCancelMu    sync.Mutex
	copyDropCancelFuncs = map[objc.ID]func(){}
	copyDropCancelOnce  sync.Once
	copyDropCancelObj   objc.ID
)

func copyDropCancelTarget() objc.ID {
	copyDropCancelOnce.Do(func() {
		cls, err := objc.RegisterClass(
			"CoveCopyDropCancelDelegate",
			objc.GetClass("NSObject"),
			nil, nil,
			[]objc.MethodDef{
				{Cmd: objc.RegisterName("cancelCopyDrop:"), Fn: handleCopyDropCancel},
			},
		)
		if err != nil {
			return
		}
		copyDropCancelObj = objc.Send[objc.ID](objc.Send[objc.ID](objc.ID(cls), objc.Sel("alloc")), objc.Sel("init"))
	})
	return copyDropCancelObj
}

func handleCopyDropCancel(_ objc.ID, _ objc.SEL, sender objc.ID) {
	copyDropCancelMu.Lock()
	fn := copyDropCancelFuncs[sender]
	delete(copyDropCancelFuncs, sender)
	copyDropCancelMu.Unlock()
	if fn != nil {
		fn()
	}
}

func showCopyDropHUD(window appkit.NSWindow, title, detail string, onCancel func()) *copyDropHUD {
	if window.ID == 0 {
		return nil
	}
	contentViewID := objc.Send[objc.ID](window.ID, objc.Sel("contentView"))
	if contentViewID == 0 {
		return nil
	}
	contentView := appkit.NSViewFromID(contentViewID)
	bounds := contentView.Bounds()

	hudWidth := 360.0
	if maxW := bounds.Size.Width - 32.0; maxW > 200.0 && hudWidth > maxW {
		hudWidth = maxW
	}
	hudHeight := 68.0
	margin := 18.0
	hudFrame := corefoundation.CGRect{
		Origin: corefoundation.CGPoint{
			X: bounds.Size.Width - hudWidth - margin,
			Y: margin,
		},
		Size: corefoundation.CGSize{Width: hudWidth, Height: hudHeight},
	}

	container := appkit.NewViewWithFrame(hudFrame)
	styleDeepHarborCard(container, coveColorSurfaceRaised.withAlpha(0.90), coveColorAccent.withAlpha(0.42), coveCornerRadiusCard, coveBorderWidthSubtle)
	objc.Send[objc.ID](container.ID, objc.Sel("setAutoresizingMask:"), uint(1|8))

	backdrop := newHUDVisualEffectView(corefoundation.CGRect{
		Origin: corefoundation.CGPoint{X: 0, Y: 0},
		Size:   hudFrame.Size,
	})
	objc.Send[objc.ID](backdrop.ID, objc.Sel("setAutoresizingMask:"), uint(2|16))
	container.AddSubview(&backdrop.NSView)

	spinner := newDeepHarborSpinner(corefoundation.CGRect{
		Origin: corefoundation.CGPoint{X: 14, Y: (hudHeight - 16) / 2},
		Size:   corefoundation.CGSize{Width: 16, Height: 16},
	})
	container.AddSubview(&spinner.NSView)

	fontClass := appkit.GetNSFontClass()
	textX := 40.0
	cancelWidth := 62.0
	textWidth := hudWidth - textX - cancelWidth - 16.0

	titleLabel := appkit.NewTextFieldLabelWithString(title)
	titleLabel.SetFont(fontClass.SystemFontOfSizeWeight(12.5, 0.25))
	objc.Send[objc.ID](titleLabel.ID, objc.Sel("setTextColor:"), nsColorDisplayP3(coveColorContent.withAlpha(0.96)))
	objc.Send[objc.ID](titleLabel.ID, objc.Sel("setBezeled:"), false)
	objc.Send[objc.ID](titleLabel.ID, objc.Sel("setDrawsBackground:"), false)
	objc.Send[objc.ID](titleLabel.ID, objc.Sel("setEditable:"), false)
	objc.Send[objc.ID](titleLabel.ID, objc.Sel("setLineBreakMode:"), int(5))
	titleLabel.SetFrame(corefoundation.CGRect{
		Origin: corefoundation.CGPoint{X: textX, Y: 36},
		Size:   corefoundation.CGSize{Width: textWidth, Height: 18},
	})
	container.AddSubview(&titleLabel.NSView)

	detailLabel := appkit.NewTextFieldLabelWithString(detail)
	detailLabel.SetFont(fontClass.SystemFontOfSizeWeight(11.5, 0.0))
	objc.Send[objc.ID](detailLabel.ID, objc.Sel("setTextColor:"), nsColorDisplayP3(coveColorContentSecondary))
	objc.Send[objc.ID](detailLabel.ID, objc.Sel("setBezeled:"), false)
	objc.Send[objc.ID](detailLabel.ID, objc.Sel("setDrawsBackground:"), false)
	objc.Send[objc.ID](detailLabel.ID, objc.Sel("setEditable:"), false)
	objc.Send[objc.ID](detailLabel.ID, objc.Sel("setLineBreakMode:"), int(5))
	detailLabel.SetFrame(corefoundation.CGRect{
		Origin: corefoundation.CGPoint{X: textX, Y: 14},
		Size:   corefoundation.CGSize{Width: textWidth, Height: 18},
	})
	container.AddSubview(&detailLabel.NSView)

	var cancelBtn appkit.NSButton
	if target := copyDropCancelTarget(); target != 0 && onCancel != nil {
		cancelBtn = appkit.NewButtonWithTitleTargetAction("Cancel", objectivec.ObjectFromID(target), objc.Sel("cancelCopyDrop:"))
		cancelBtn.SetFont(fontClass.SystemFontOfSizeWeight(11.5, 0.0))
		cancelBtn.SetFrame(corefoundation.CGRect{
			Origin: corefoundation.CGPoint{X: hudWidth - cancelWidth - 10, Y: (hudHeight - 24) / 2},
			Size:   corefoundation.CGSize{Width: cancelWidth, Height: 24},
		})
		objc.Send[objc.ID](cancelBtn.ID, objc.Sel("setBezelStyle:"), int(1))
		copyDropCancelMu.Lock()
		copyDropCancelFuncs[cancelBtn.ID] = onCancel
		copyDropCancelMu.Unlock()
		container.AddSubview(&cancelBtn.NSView)
	}

	contentView.AddSubview(&container)
	return &copyDropHUD{
		container:   container,
		titleLabel:  titleLabel,
		detailLabel: detailLabel,
		spinner:     spinner,
		cancelBtn:   cancelBtn,
	}
}

func (h *copyDropHUD) update(title, detail string) {
	if h == nil || h.dismissed {
		return
	}
	if title != "" {
		objc.Send[objc.ID](h.titleLabel.ID, objc.Sel("setStringValue:"), objc.String(title))
	}
	if detail != "" {
		objc.Send[objc.ID](h.detailLabel.ID, objc.Sel("setStringValue:"), objc.String(detail))
	}
}

func (h *copyDropHUD) finish(title, detail string, border coveColor, dismissAfterSec float64) {
	if h == nil || h.dismissed {
		return
	}
	h.spinner.StopAnimation(nil)
	if h.cancelBtn.ID != 0 {
		copyDropCancelMu.Lock()
		delete(copyDropCancelFuncs, h.cancelBtn.ID)
		copyDropCancelMu.Unlock()
		objc.Send[struct{}](h.cancelBtn.ID, objc.Sel("setHidden:"), true)
	}
	if layer := objc.Send[objc.ID](h.container.ID, objc.Sel("layer")); layer != 0 {
		objc.Send[objc.ID](layer, objc.Sel("setBorderColor:"), cgColorDisplayP3(border))
	}
	h.update(title, detail)
	foundation.GetTimerClass().ScheduledTimerWithTimeIntervalRepeatsBlock(dismissAfterSec, false, func(_ *foundation.NSTimer) {
		h.dismiss()
	})
}

func (h *copyDropHUD) dismiss() {
	if h == nil || h.dismissed {
		return
	}
	h.dismissed = true
	h.spinner.StopAnimation(nil)
	if h.cancelBtn.ID != 0 {
		copyDropCancelMu.Lock()
		delete(copyDropCancelFuncs, h.cancelBtn.ID)
		copyDropCancelMu.Unlock()
	}
	objc.Send[struct{}](h.container.ID, objc.Sel("removeFromSuperview"))
}

func startCopyDrop(window appkit.NSWindow, vmDirectory string, paths []string, finished func()) {
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		finished()
		reportGUIError(window, "Could not copy files", err)
		return
	}
	folder := fmt.Sprintf("Cove-%x", nonce)
	destinations := copyDropDestinations(folder, paths)
	ctx, cancel := context.WithCancel(context.Background())

	var hud *copyDropHUD
	hud = showCopyDropHUD(
		window,
		"Copying to guest Downloads",
		"Connecting to the signed-in guest user…",
		func() {
			cancel()
			hud.dismiss()
		},
	)

	go func() {
		defer cancel()
		client := NewControlClient(filepath.Join(vmDirectory, "control.sock"))
		var copyErr error
		for i, p := range paths {
			if ctx.Err() != nil {
				copyErr = ctx.Err()
				break
			}
			dest := destinations[i]
			req := &controlpb.ControlRequest{Type: "agent-cp-stream", Command: &controlpb.ControlRequest_AgentCp{AgentCp: &controlpb.AgentCopyCommand{HostPath: p, GuestPath: dest, ToGuest: true}}}
			resp, err := client.SendRequestProgressCtx(ctx, req, func(status string) {
				DispatchAsyncMain(func() {
					hud.update(
						fmt.Sprintf("Copying %d of %d — %s", i+1, len(paths), filepath.Base(p)),
						status,
					)
				})
			})
			if err != nil {
				copyErr = err
				break
			}
			if !resp.Success {
				copyErr = errors.New(resp.Error)
				break
			}
		}
		DispatchAsyncMain(func() {
			finished()
			if copyErr != nil {
				if errors.Is(copyErr, context.Canceled) {
					hud.dismiss()
					return
				}
				hud.finish(
					"Copy did not finish",
					fmt.Sprintf("%v (Downloads/%s)", copyErr, folder),
					coveColorDanger.withAlpha(0.75),
					5.5,
				)
				return
			}
			noun := "files"
			if len(paths) == 1 {
				noun = "file"
			}
			hud.finish(
				"Files copied",
				fmt.Sprintf("%d %s saved in Downloads/%s", len(paths), noun, folder),
				coveColorSuccess.withAlpha(0.75),
				3.2,
			)
		})
	}()
}
