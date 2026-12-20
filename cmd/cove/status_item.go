package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/dispatch"
	"github.com/tmc/apple/foundation"
	"github.com/tmc/apple/objc"
	"github.com/tmc/apple/objectivec"
	vz "github.com/tmc/apple/virtualization"
	"github.com/tmc/cove/internal/vmrun"
)

var statusItemDelegateSerial uint64

type VMStatusItemController struct {
	app         appkit.NSApplication
	statusBar   appkit.NSStatusBar
	statusItem  appkit.NSStatusItem
	menu        appkit.NSMenu
	name        string
	vm          vz.VZVirtualMachine
	vmQueue     dispatch.Queue
	rc          vmrun.RunConfig
	hc          vmrun.HostConfig
	screenshots vmScreenshotProvider
	gui         VMGUIController
	toolbar     *VMToolbar
	quit        func()

	mu         sync.Mutex
	window     appkit.NSWindow
	state      vz.VZVirtualMachineState
	delegateID objc.ID
}

func NewVMStatusItemController(app appkit.NSApplication, vm vz.VZVirtualMachine, queue dispatch.Queue, screenshots vmScreenshotProvider, window appkit.NSWindow, gui VMGUIController, toolbar *VMToolbar, quit func(), rc vmrun.RunConfig, hc vmrun.HostConfig) *VMStatusItemController {
	c := &VMStatusItemController{
		app:         app,
		name:        statusItemVMName(),
		vm:          vm,
		vmQueue:     queue,
		rc:          rc,
		hc:          hc,
		screenshots: screenshots,
		window:      window,
		gui:         gui,
		toolbar:     toolbar,
		quit:        quit,
		state:       vz.VZVirtualMachineState(vm.State()),
	}
	c.initOnMain()
	return c
}

func (c *VMStatusItemController) initOnMain() {
	c.registerDelegate()
	c.statusBar = appkit.GetNSStatusBarClass().SystemStatusBar()
	item := c.statusBar.StatusItemWithLength(appkit.VariableStatusItemLength)
	c.statusItem = appkit.NSStatusItemFromID(item.GetID())
	c.statusItem.SetAutosaveName(appkit.NSStatusItemAutosaveName(c.autosaveName()))
	c.statusItem.SetVisible(true)

	menu := appkit.NewMenuWithTitle(c.menuTitle())
	menu.SetDelegate(appkit.NSMenuDelegateObjectFromID(c.delegateID))
	c.menu = menu
	c.statusItem.SetMenu(&menu)

	c.refreshStatusItem()
}

func (c *VMStatusItemController) registerDelegate() {
	className := fmt.Sprintf("VMStatusItemDelegate_%d", atomic.AddUint64(&statusItemDelegateSerial, 1))
	cls, err := objc.RegisterClass(
		className,
		objc.GetClass("NSObject"),
		nil, nil,
		[]objc.MethodDef{
			{Cmd: objc.RegisterName("menuNeedsUpdate:"), Fn: c.handleMenuNeedsUpdate},
			{Cmd: objc.RegisterName("toggleWindow:"), Fn: c.handleToggleWindow},
			{Cmd: objc.RegisterName("toggleRunState:"), Fn: c.handleToggleRunState},
			{Cmd: objc.RegisterName("stopVM:"), Fn: c.handleStop},
			{Cmd: objc.RegisterName("restartVM:"), Fn: c.handleRestart},
			{Cmd: objc.RegisterName("bootRecovery:"), Fn: c.handleBootRecovery},
			{Cmd: objc.RegisterName("suspendVM:"), Fn: c.handleSuspend},
			{Cmd: objc.RegisterName("takeScreenshot:"), Fn: c.handleScreenshot},
			{Cmd: objc.RegisterName("quitVMRuntime:"), Fn: c.handleQuit},
		},
	)
	if err != nil {
		fmt.Printf("warning: could not register status item delegate: %v\n", err)
		return
	}
	c.delegateID = objc.Send[objc.ID](objc.ID(cls), objc.Sel("alloc"))
	c.delegateID = objc.Send[objc.ID](c.delegateID, objc.Sel("init"))
}

func (c *VMStatusItemController) autosaveName() string {
	return "com.cove.status." + c.name
}

func (c *VMStatusItemController) buttonTitle() string {
	const maxTitleRunes = 18
	prefix := statusItemStatePresentation(c.currentState()).Prefix
	nameWidth := maxTitleRunes - len([]rune(prefix))
	if nameWidth < 6 {
		nameWidth = 6
	}
	return prefix + truncateMiddle(c.name, nameWidth)
}

func (c *VMStatusItemController) tooltipForState(state vz.VZVirtualMachineState) string {
	p := statusItemStatePresentation(state)
	return fmt.Sprintf("cove %s — %s (%s)", c.name, p.Label, c.presentationMode())
}

func (c *VMStatusItemController) UpdateState(state vz.VZVirtualMachineState) {
	c.mu.Lock()
	c.state = state
	c.mu.Unlock()
	c.refreshStatusItem()
}

func (c *VMStatusItemController) currentState() vz.VZVirtualMachineState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

func statusItemSymbolName(state vz.VZVirtualMachineState) string {
	switch state {
	case vz.VZVirtualMachineStateRunning:
		return "shield.lefthalf.filled"
	case vz.VZVirtualMachineStatePaused:
		return "pause.circle"
	case vz.VZVirtualMachineStateStopped:
		return "stop.circle"
	case vz.VZVirtualMachineStateError:
		return "exclamationmark.triangle"
	case vz.VZVirtualMachineStateStarting,
		vz.VZVirtualMachineStateStopping,
		vz.VZVirtualMachineStatePausing,
		vz.VZVirtualMachineStateResuming,
		vz.VZVirtualMachineStateSaving,
		vz.VZVirtualMachineStateRestoring:
		return "arrow.triangle.2.circlepath"
	default:
		return "desktopcomputer"
	}
}

func (c *VMStatusItemController) isolationSummary() string {
	if c.hc.VMDir == "" {
		return "Sandboxed"
	}
	folders := LoadSharedFolders(c.hc.VMDir)
	if len(folders) == 0 {
		return "Sandboxed · no host shares"
	}
	var ro, rw int
	for _, f := range folders {
		if f.ReadOnly {
			ro++
		} else {
			rw++
		}
	}
	switch {
	case ro > 0 && rw > 0:
		return fmt.Sprintf("Sandboxed · VirtioFS %d :ro, %d :rw", ro, rw)
	case ro > 0:
		return fmt.Sprintf("Sandboxed · VirtioFS %d :ro", ro)
	default:
		return fmt.Sprintf("Sandboxed · VirtioFS %d :rw", rw)
	}
}

func (c *VMStatusItemController) refreshStatusItem() {
	if c.statusItem.ID == 0 {
		return
	}
	state := c.currentState()
	button := c.statusItem.Button()
	img := newTemplateSFSymbol(statusItemSymbolName(state), c.name)
	if img.ID == 0 {
		img = newTemplateSFSymbol("desktopcomputer", c.name)
	}
	if img.ID != 0 {
		button.SetImage(&img)
		button.SetImagePosition(appkit.NSImageLeading)
	} else {
		button.SetImagePosition(appkit.NSNoImage)
	}
	button.SetTitle(c.buttonTitle())
	button.SetToolTip(c.tooltipForState(state))
	c.menu.SetTitle(c.menuTitle())
}

func (c *VMStatusItemController) Shutdown() {
	if c.statusItem.ID == 0 || c.statusBar.ID == 0 {
		return
	}
	c.statusBar.RemoveStatusItem(c.statusItem)
	c.statusItem = appkit.NSStatusItem{}
	c.menu = appkit.NSMenu{}
}

func (c *VMStatusItemController) handleMenuNeedsUpdate(_ objc.ID, _ objc.SEL, menuID objc.ID) {
	menu := appkit.NSMenuFromID(menuID)
	objc.Send[struct{}](menu.ID, objc.Sel("removeAllItems"))

	c.mu.Lock()
	state := c.state
	window := c.window
	toolbar := c.toolbar
	c.mu.Unlock()
	if gui, ok := c.gui.(vmGUIWindowProvider); ok {
		window = gui.Window()
		toolbar = gui.Toolbar()
	}

	menu.SetTitle(c.menuTitle())
	header := appkit.NewMenuItemWithTitleActionKeyEquivalent("VM: "+c.name, 0, "")
	header.SetEnabled(false)
	if img := newTemplateSFSymbol("desktopcomputer", c.name); img.ID != 0 {
		header.SetImage(&img)
	}
	menu.AddItem(&header)

	presentation := statusItemStatePresentation(state)
	stateItem := appkit.NewMenuItemWithTitleActionKeyEquivalent("State: "+presentation.Label+" ("+c.presentationModeWithWindow(window)+")", 0, "")
	stateItem.SetEnabled(false)
	if img := newTemplateSFSymbol(statusItemSymbolName(state), presentation.Label); img.ID != 0 {
		stateItem.SetImage(&img)
	}
	menu.AddItem(&stateItem)

	isolationItem := appkit.NewMenuItemWithTitleActionKeyEquivalent("Isolation: "+c.isolationSummary(), 0, "")
	isolationItem.SetEnabled(false)
	if img := newTemplateSFSymbol("lock.shield", "Isolation"); img.ID != 0 {
		isolationItem.SetImage(&img)
	}
	menu.AddItem(&isolationItem)

	if provider, ok := c.screenshots.(interface{ clipboardStatus() clipboardSharingStatus }); ok {
		status := provider.clipboardStatus()
		item := appkit.NewMenuItemWithTitleActionKeyEquivalent("Clipboard: "+status.HostToGuestText+"; native "+status.Native, 0, "")
		item.SetEnabled(false)
		item.SetToolTip(status.Summary)
		if img := newTemplateSFSymbol("doc.on.clipboard", "Clipboard"); img.ID != 0 {
			item.SetImage(&img)
		}
		menu.AddItem(&item)
	}

	addToolbarMenuSeparator(menu)

	showTitle := "Show Window"
	if c.isWindowVisible(window) {
		showTitle = "Hide Window"
	}
	addToolbarMenuItem(menu, showTitle, "toggleWindow:", c.delegateID)

	runItem := appkit.NewMenuItemWithTitleActionKeyEquivalent(c.runStateTitle(state), objc.Sel("toggleRunState:"), "")
	runItem.SetTarget(objectivec.ObjectFromID(c.delegateID))
	runItem.SetEnabled(c.runStateEnabled(state))
	menu.AddItem(&runItem)

	stopItem := appkit.NewMenuItemWithTitleActionKeyEquivalent("Stop", objc.Sel("stopVM:"), "")
	stopItem.SetTarget(objectivec.ObjectFromID(c.delegateID))
	stopItem.SetEnabled(state == vz.VZVirtualMachineStateRunning || state == vz.VZVirtualMachineStatePaused)
	menu.AddItem(&stopItem)

	if !linuxMode {
		recoveryItem := appkit.NewMenuItemWithTitleActionKeyEquivalent("Boot to Recovery", objc.Sel("bootRecovery:"), "")
		recoveryItem.SetTarget(objectivec.ObjectFromID(c.delegateID))
		recoveryItem.SetEnabled(state == vz.VZVirtualMachineStateRunning || state == vz.VZVirtualMachineStatePaused || state == vz.VZVirtualMachineStateStopped)
		menu.AddItem(&recoveryItem)
	}

	addToolbarMenuSeparator(menu)

	screenshotItem := appkit.NewMenuItemWithTitleActionKeyEquivalent("Screenshot...", objc.Sel("takeScreenshot:"), "")
	screenshotItem.SetTarget(objectivec.ObjectFromID(c.delegateID))
	screenshotItem.SetEnabled(state == vz.VZVirtualMachineStateRunning)
	menu.AddItem(&screenshotItem)

	if toolbar != nil {
		sharedMenu := appkit.NewMenuWithTitle("Shared Folders")
		toolbar.populateSharedFolderMenu(sharedMenu)
		sharedItem := appkit.NewMenuItemWithTitleActionKeyEquivalent("Shared Folders", 0, "")
		sharedItem.SetSubmenu(&sharedMenu)
		sharedItem.SetEnabled(!c.stateBusy(state))
		menu.AddItem(&sharedItem)
	}

	addToolbarMenuSeparator(menu)

	suspendItem := appkit.NewMenuItemWithTitleActionKeyEquivalent("Suspend", objc.Sel("suspendVM:"), "")
	suspendItem.SetTarget(objectivec.ObjectFromID(c.delegateID))
	suspendItem.SetEnabled(canSaveRestore && activeBootSessionAllowsSuspend() && !c.stateBusy(state) && state != vz.VZVirtualMachineStateStopped)
	menu.AddItem(&suspendItem)

	restartItem := appkit.NewMenuItemWithTitleActionKeyEquivalent("Restart", objc.Sel("restartVM:"), "")
	restartItem.SetTarget(objectivec.ObjectFromID(c.delegateID))
	restartItem.SetEnabled(state == vz.VZVirtualMachineStateRunning)
	menu.AddItem(&restartItem)

	addToolbarMenuSeparator(menu)
	addToolbarMenuItem(menu, "Quit", "quitVMRuntime:", c.delegateID)
}

func (c *VMStatusItemController) stateBusy(state vz.VZVirtualMachineState) bool {
	return isVMStateBusy(state)
}

func (c *VMStatusItemController) runStateTitle(state vz.VZVirtualMachineState) string {
	return vmRunStateTitle(state)
}

func (c *VMStatusItemController) runStateEnabled(state vz.VZVirtualMachineState) bool {
	return vmRunStateEnabled(state)
}

func (c *VMStatusItemController) isWindowVisible(window appkit.NSWindow) bool {
	if c.gui != nil {
		return c.gui.Status().Headed
	}
	return window.ID != 0 && window.IsVisible() && !window.IsMiniaturized()
}

func (c *VMStatusItemController) presentationMode() string {
	c.mu.Lock()
	window := c.window
	c.mu.Unlock()
	return c.presentationModeWithWindow(window)
}

func (c *VMStatusItemController) presentationModeWithWindow(window appkit.NSWindow) string {
	if c.gui != nil {
		if c.gui.Status().Headed {
			return "window"
		}
		return "headless"
	}
	if window.ID != 0 && window.IsVisible() && !window.IsMiniaturized() {
		return "window"
	}
	if window.ID != 0 {
		return "window hidden"
	}
	return "headless"
}

func (c *VMStatusItemController) menuTitle() string {
	return "cove: " + c.name
}

func (c *VMStatusItemController) buttonStatePrefix(state vz.VZVirtualMachineState) string {
	return statusItemStatePresentation(state).Prefix
}

type statusItemPresentation struct {
	Prefix string
	Label  string
	Busy   bool
}

func statusItemStatePresentation(state vz.VZVirtualMachineState) statusItemPresentation {
	switch state {
	case vz.VZVirtualMachineStateRunning:
		return statusItemPresentation{Prefix: "Run:", Label: "running"}
	case vz.VZVirtualMachineStatePaused:
		return statusItemPresentation{Prefix: "Pau:", Label: "paused"}
	case vz.VZVirtualMachineStateStopped:
		return statusItemPresentation{Prefix: "Off:", Label: "stopped"}
	case vz.VZVirtualMachineStateStarting:
		return statusItemPresentation{Prefix: "Up:", Label: "starting", Busy: true}
	case vz.VZVirtualMachineStateStopping:
		return statusItemPresentation{Prefix: "Dn:", Label: "stopping", Busy: true}
	case vz.VZVirtualMachineStatePausing:
		return statusItemPresentation{Prefix: "Pau:", Label: "pausing", Busy: true}
	case vz.VZVirtualMachineStateResuming:
		return statusItemPresentation{Prefix: "Res:", Label: "resuming", Busy: true}
	case vz.VZVirtualMachineStateSaving:
		return statusItemPresentation{Prefix: "Sav:", Label: "saving", Busy: true}
	case vz.VZVirtualMachineStateRestoring:
		return statusItemPresentation{Prefix: "Res:", Label: "restoring", Busy: true}
	case vz.VZVirtualMachineStateError:
		return statusItemPresentation{Prefix: "Err:", Label: "error"}
	default:
		return statusItemPresentation{Prefix: "VM:", Label: vmStateName(state)}
	}
}

func statusItemVMName() string {
	if vmName != "" {
		return vmName
	}
	if vmDir != "" {
		name := filepath.Base(vmDir)
		if name != "" && name != "." && name != string(filepath.Separator) {
			return name
		}
	}
	return "default"
}

func truncateMiddle(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	head := (maxRunes - 3) / 2
	tail := maxRunes - 3 - head
	return string(runes[:head]) + "..." + string(runes[len(runes)-tail:])
}

func (c *VMStatusItemController) scheduleAction(fn func()) {
	foundation.GetTimerClass().ScheduledTimerWithTimeIntervalRepeatsBlock(0, false, func(_ *foundation.NSTimer) {
		fn()
	})
}

func (c *VMStatusItemController) handleToggleWindow(_ objc.ID, _ objc.SEL, _ objc.ID) {
	c.scheduleAction(c.toggleWindow)
}

func (c *VMStatusItemController) toggleWindow() {
	if c.gui != nil {
		status := c.gui.Status()
		go func() {
			var err error
			if status.Headed {
				err = c.gui.Close()
			} else {
				err = c.gui.Open()
			}
			if err != nil {
				action := "show"
				if status.Headed {
					action = "hide"
				}
				fmt.Fprintf(os.Stderr, "error: %s window: %v\n", action, err)
				return
			}
			c.scheduleAction(c.refreshStatusItem)
		}()
		return
	}

	c.mu.Lock()
	window := c.window
	c.mu.Unlock()
	if window.ID == 0 {
		return
	}
	if window.IsVisible() && !window.IsMiniaturized() {
		window.OrderOut(nil)
		c.app.Deactivate()
		c.refreshStatusItem()
		return
	}
	window.MakeKeyAndOrderFront(nil)
	c.app.Activate()
	c.refreshStatusItem()
}

func (c *VMStatusItemController) currentWindow() appkit.NSWindow {
	c.mu.Lock()
	window := c.window
	c.mu.Unlock()
	if gui, ok := c.gui.(vmGUIWindowProvider); ok && gui != nil {
		w := gui.Window()
		if w.ID != 0 {
			window = w
		}
	}
	return window
}

func (c *VMStatusItemController) handleToggleRunState(_ objc.ID, _ objc.SEL, _ objc.ID) {
	c.scheduleAction(func() {
		toggleVMStartPause("Status item", c.vm, c.vmQueue, c.currentWindow())
	})
}

func (c *VMStatusItemController) handleStop(_ objc.ID, _ objc.SEL, _ objc.ID) {
	c.scheduleAction(func() {
		requestVMStop("Status item", c.vm, c.vmQueue, c.currentWindow())
	})
}

func (c *VMStatusItemController) handleRestart(_ objc.ID, _ objc.SEL, _ objc.ID) {
	c.scheduleAction(func() {
		restartVM("Status item", c.vm, c.vmQueue, c.currentWindow())
	})
}

func (c *VMStatusItemController) handleBootRecovery(_ objc.ID, _ objc.SEL, _ objc.ID) {
	c.scheduleAction(func() {
		bootVMToRecovery("Status item", c.vm, c.vmQueue, c.hc.VMDir, c.currentWindow())
	})
}

func (c *VMStatusItemController) handleSuspend(_ objc.ID, _ objc.SEL, _ objc.ID) {
	c.scheduleAction(func() {
		requestVMSuspend("Status item", c.vm, c.vmQueue, c.rc, c.hc, c.currentWindow())
	})
}

func (c *VMStatusItemController) handleScreenshot(_ objc.ID, _ objc.SEL, _ objc.ID) {
	c.scheduleAction(func() {
		saveCurrentVMScreenshot("Status item", c.screenshots, c.currentWindow())
	})
}

func (c *VMStatusItemController) handleQuit(_ objc.ID, _ objc.SEL, _ objc.ID) {
	c.scheduleAction(func() {
		if c.quit != nil {
			c.quit()
			return
		}
		c.app.Terminate(nil)
	})
}
