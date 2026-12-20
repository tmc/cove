//go:build darwin && arm64

package coveui

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	ui "github.com/tmc/swiftui"
)

// ErrUnsupported is returned on platforms without native SwiftUI support.
var ErrUnsupported = errors.New("coveui: native swiftui requires darwin/arm64")

// SwiftUIColor converts a Cove Display-P3 RGBA token into a SwiftUI Color.
func (c RGBA) SwiftUIColor() ui.Color {
	return ui.ColorRGBA(c.R, c.G, c.B, c.A)
}

const (
	tabDisplay = iota
	tabConsole
	tabSnapshots
	tabShares
)

var tabLabels = []struct {
	id    int
	title string
	icon  string
}{
	{tabDisplay, "Display", "display"},
	{tabConsole, "Console", "terminal"},
	{tabSnapshots, "Snapshots", "camera.metering.matrix"},
	{tabShares, "Shares", "folder.badge.gearshape"},
}

const (
	appearanceDark = iota
	appearanceLight
)

type coveApp struct {
	ns            *ui.Namespace
	appearance    *ui.State[int]
	selectedTab   *ui.State[int]
	selectedVM    *ui.State[string]
	vms           *ui.State[[]VMInfo]
	showPalette   *ui.State[bool]
	statusMessage *ui.State[string]
}

func newCoveApp() *coveApp {
	app := &coveApp{
		ns:            ui.NewNamespace(),
		appearance:    ui.NewState(appearanceDark),
		selectedTab:   ui.NewState(tabDisplay),
		selectedVM:    ui.NewState(""),
		vms:           ui.NewStateFunc([]VMInfo(nil), nil),
		showPalette:   ui.NewState(false),
		statusMessage: ui.NewState(""),
	}
	app.refreshFleet()
	return app
}

func (a *coveApp) close() {
	if a.ns != nil {
		_ = a.ns.Close()
	}
}

func (a *coveApp) theme() Theme {
	if a.appearance.Get() == appearanceLight {
		return SeafoamLight
	}
	return DeepHarbor
}

func (a *coveApp) toggleAppearance() {
	if a.appearance.Get() == appearanceLight {
		a.appearance.Set(appearanceDark)
		a.statusMessage.Set("Switched appearance to Dark")
		return
	}
	a.appearance.Set(appearanceLight)
	a.statusMessage.Set("Switched appearance to Light")
}

func (a *coveApp) refreshFleet() {
	vms, err := ScanVMs(DefaultVMsDir())
	if err != nil {
		a.statusMessage.Set(fmt.Sprintf("Scan error: %v", err))
		return
	}
	a.vms.Set(vms)
	cur := a.selectedVM.Get()
	found := false
	for _, vm := range vms {
		if vm.Name == cur {
			found = true
			break
		}
	}
	if !found && len(vms) > 0 {
		a.selectedVM.Set(vms[0].Name)
	}
	a.statusMessage.Set(fmt.Sprintf("Discovered %d VMs in %s", len(vms), DefaultVMsDir()))
}

func (a *coveApp) activeVM() (VMInfo, bool) {
	vms := a.vms.Get()
	name := a.selectedVM.Get()
	for _, vm := range vms {
		if vm.Name == name {
			return vm, true
		}
	}
	if len(vms) > 0 {
		return vms[0], true
	}
	return VMInfo{}, false
}

func (a *coveApp) launchVM(name string) {
	if name == "" {
		return
	}
	coveBin := resolveCoveBinary()
	a.statusMessage.Set(fmt.Sprintf("Launching %s via %s…", name, coveBin))
	go func() {
		cmd := exec.Command(coveBin, "run", name)
		if err := cmd.Start(); err != nil {
			a.statusMessage.Set(fmt.Sprintf("Launch failed: %v", err))
			return
		}
		a.statusMessage.Set(fmt.Sprintf("Started %s (pid %d)", name, cmd.Process.Pid))
	}()
}

func resolveCoveBinary() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidate := filepath.Join(home, "go", "bin", "cove")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	if p, err := exec.LookPath("cove"); err == nil {
		return p
	}
	return "cove"
}

func (a *coveApp) openSettings() {
	_ = ui.OpenWindow("settings")
}

// Run launches the native Cove SwiftUI application on the main thread.
func Run() error {
	var runErr error
	ui.Main(func() {
		app := newCoveApp()
		defer app.close()

		runErr = ui.Run(ui.App{
			StandardMenus: true,
			Windows: []ui.WindowConfig{{
				ID:       "main",
				Title:    "Cove",
				Width:    1180,
				Height:   740,
				Centered: true,
				Render:   func() ui.Viewable { return app.mainView() },
			}},
			Settings: &ui.SettingsConfig{
				Title:  "Cove Settings",
				Width:  480,
				Height: 340,
				Render: func() ui.Viewable { return app.settingsView() },
			},
			MenuBar: &ui.MenuBarConfig{
				Label:       "Cove",
				SystemImage: "desktopcomputer",
				Width:       260,
				Content:     app.menuBarView(),
			},
		})
	})
	return runErr
}

func (a *coveApp) menuBarView() ui.View {
	return ui.DynamicView(a.vms, func(vms []VMInfo) ui.View {
		running := 0
		for _, vm := range vms {
			if vm.Running {
				running++
			}
		}
		return ui.VStack(
			ui.HStack(
				ui.ImageSystem("shield.lefthalf.filled").ImageScale(ui.ImageScaleMedium),
				ui.Text("Cove Fleet").Font(ui.FontHeadline),
				ui.Spacer(),
				ui.Textf("%d/%d", running, len(vms)).Font(ui.FontCaption).Monospaced(true),
			),
			ui.Divider(),
			ui.Button("Open Cove Window", func() {
				_ = ui.OpenWindow("main")
			}).ButtonStyle(ui.ButtonStyleBorderedProminent).FillWidth(),
			ui.Button("Refresh Fleet", a.refreshFleet).ButtonStyle(ui.ButtonStyleBordered).FillWidth(),
			ui.Button("Settings…", a.openSettings).ButtonStyle(ui.ButtonStyleBorderless).FillWidth(),
		).Spacing(8).Padding(12)
	})
}

func (a *coveApp) applySurface(v ui.View, radius float64, glassID string) ui.View {
	g := ui.GlassRegular().Interactive(true).Shape(ui.GlassShapeRoundedRectangle, radius)
	return v.WhenAvailable(
		ui.FeatureLiquidGlass,
		func(in ui.View) ui.View {
			return in.GlassEffectWith(g).GlassEffectID(glassID, a.ns)
		},
		func(in ui.View) ui.View {
			return in.BackgroundStyle(ui.BackgroundRegularMaterial).CornerRadius(radius)
		},
	)
}

func (a *coveApp) mainView() ui.View {
	th := a.theme()

	workspace := ui.HStack(
		a.sidebar(th),
		ui.Divider(),
		a.detailPane(th),
	).Spacing(0).FillSize()

	body := workspace.WhenAvailable(
		ui.FeatureLiquidGlass,
		func(in ui.View) ui.View {
			return ui.GlassEffectContainerSpaced(12, in)
		},
		nil,
	)

	root := ui.ZStack(
		ui.Rectangle().ForegroundStyle(th.Canvas.SwiftUIColor()).FillSize(),
		body,
	).FillSize()

	if th.IsDark {
		root = root.ColorScheme(ui.ColorSchemeDark)
	} else {
		root = root.ColorScheme(ui.ColorSchemeLight)
	}
	return root
}

func (a *coveApp) sidebar(th Theme) ui.View {
	vms := a.vms.Get()
	running := 0
	for _, vm := range vms {
		if vm.Running {
			running++
		}
	}
	slaLabel := fmt.Sprintf("%d/%d macOS", running, len(vms))
	if len(vms) == 0 {
		slaLabel = "0/0 macOS"
	}

	header := ui.HStack(
		ui.ImageSystem("shield.lefthalf.filled").
			ImageScale(ui.ImageScaleLarge).
			ForegroundStyle(th.Accent.SwiftUIColor()),
		ui.VStack(
			ui.Text("Cove").
				Font(ui.FontHeadline).
				FontWeight(ui.WeightBold).
				ForegroundStyle(th.Content.SwiftUIColor()),
			ui.Text("Virtualization Fleet").
				Font(ui.FontCaption2).
				ForegroundStyle(th.ContentSecondary.SwiftUIColor()),
		).Alignment(ui.HorizontalLeading).Spacing(1),
		ui.Spacer(),
		ui.Button("⌘K", func() {
			ui.ToggleState(a.showPalette)
		}).ButtonStyle(ui.ButtonStyleBordered).Help("Toggle Command Palette"),
	)

	slaBadge := ui.HStack(
		ui.Circle().
			ForegroundStyle(th.Success.SwiftUIColor()).
			FrameSize(7, 7),
		ui.Text(slaLabel).
			Font(ui.FontCaption).
			FontWeight(ui.WeightSemibold).
			ForegroundStyle(th.SuccessOnContainer.SwiftUIColor()).
			Monospaced(true),
		ui.Spacer(),
		ui.Text("Apple Silicon").
			Font(ui.FontCaption2).
			ForegroundStyle(th.ContentTertiary.SwiftUIColor()),
	).Spacing(6).Padding(8).
		BackgroundColor(th.SuccessContainer.SwiftUIColor()).
		CornerRadius(CornerRadiusCompact).
		Overlay(ui.RoundedRectangle(CornerRadiusCompact).Stroke(th.SuccessBorder.SwiftUIColor(), StrokeWidthHairline))

	selectedName := a.selectedVM.Get()
	vmRows := make([]ui.Viewable, 0, max(len(vms), 1))
	if len(vms) == 0 {
		vmRows = append(vmRows,
			ui.Text("No .covevm bundles found in ~/.vz/vms").
				Font(ui.FontCaption).
				ForegroundStyle(th.ContentSecondary.SwiftUIColor()).
				Padding(10),
		)
	} else {
		for _, vm := range vms {
			vm := vm
			isSelected := vm.Name == selectedName

			dotColor := th.ContentTertiary.SwiftUIColor()
			if vm.Running {
				dotColor = th.Success.SwiftUIColor()
			}

			shieldIcon := "checkmark.shield.fill"
			shieldColor := th.Success.SwiftUIColor()
			if vm.ReadWriteShares > 0 {
				shieldIcon = "exclamationmark.shield.fill"
				shieldColor = th.Warning.SwiftUIColor()
			}

			rowContent := ui.HStack(
				ui.Circle().ForegroundStyle(dotColor).FrameSize(8, 8),
				ui.VStack(
					ui.Text(vm.Name).
						Font(ui.FontCallout).
						FontWeight(ui.WeightSemibold).
						ForegroundStyle(th.Content.SwiftUIColor()).
						LineLimit(1),
					ui.Textf("%d vCPU · %d GB", vm.CPU, vm.MemoryGB).
						Font(ui.FontCaption2).
						ForegroundStyle(th.ContentSecondary.SwiftUIColor()).
						Monospaced(true),
				).Alignment(ui.HorizontalLeading).Spacing(2),
				ui.Spacer(),
				ui.ImageSystem(shieldIcon).
					ImageScale(ui.ImageScaleSmall).
					ForegroundStyle(shieldColor),
			).Spacing(8).Padding(10).FillWidth()

			bg := th.Control.SwiftUIColor()
			borderColor := th.StrokeSubtle.SwiftUIColor()
			if isSelected {
				bg = th.Selection.SwiftUIColor()
				borderColor = th.AccentBorder.SwiftUIColor()
			}

			row := ui.ButtonView(
				rowContent.
					BackgroundColor(bg).
					CornerRadius(CornerRadiusCompact).
					Overlay(ui.RoundedRectangle(CornerRadiusCompact).Stroke(borderColor, StrokeWidthSubtle)),
				func() {
					a.selectedVM.Set(vm.Name)
				},
			).ButtonStyle(ui.ButtonStyleBorderless).FillWidth()

			vmRows = append(vmRows, row)
		}
	}

	footer := ui.HStack(
		ui.ImageSystem("externaldrive").
			ImageScale(ui.ImageScaleSmall).
			ForegroundStyle(th.ContentTertiary.SwiftUIColor()),
		ui.Text("~/.vz/vms").
			Font(ui.FontCaption2).
			Monospaced(true).
			ForegroundStyle(th.ContentSecondary.SwiftUIColor()),
		ui.Spacer(),
		ui.ButtonView(
			ui.ImageSystem(func() string {
				if th.IsDark {
					return "moon.fill"
				}
				return "sun.max.fill"
			}()).
				ImageScale(ui.ImageScaleSmall).
				ForegroundStyle(th.ContentSecondary.SwiftUIColor()).
				Padding(4),
			a.toggleAppearance,
		).ButtonStyle(ui.ButtonStyleBorderless).Help("Toggle Dark / Light Appearance"),
	).Spacing(6).PaddingEdges(ui.EdgeHorizontal, 4).PaddingEdges(ui.EdgeVertical, 4)

	sidebarContent := ui.VStack(
		header,
		slaBadge,
		ui.Text("VM FLEET").
			Font(ui.FontCaption2).
			FontWeight(ui.WeightSemibold).
			ForegroundStyle(th.ContentTertiary.SwiftUIColor()).
			FillWidthAligned(ui.AlignLeading),
		ui.ScrollView(
			ui.VStack(vmRows...).Spacing(6).FillWidth(),
		).FillHeight(),
		ui.Divider(),
		footer,
	).Spacing(10).Padding(14).FrameWidth(260).FillHeight()

	return sidebarContent.BackgroundColor(th.SurfaceSubtle.SwiftUIColor())
}

func (a *coveApp) detailPane(th Theme) ui.View {
	vm, hasVM := a.activeVM()

	items := []ui.Viewable{
		a.topTabBar(th, vm, hasVM),
		a.safetyStrip(th, vm, hasVM),
	}

	if a.showPalette.Get() {
		items = append(items, a.commandPalette(th, vm, hasVM))
	}

	items = append(items, a.viewportCard(th, vm, hasVM))

	if msg := a.statusMessage.Get(); msg != "" {
		items = append(items,
			ui.HStack(
				ui.ImageSystem("info.circle").
					ImageScale(ui.ImageScaleSmall).
					ForegroundStyle(th.ContentTertiary.SwiftUIColor()),
				ui.Text(msg).
					Font(ui.FontCaption2).
					ForegroundStyle(th.ContentSecondary.SwiftUIColor()).
					LineLimit(1),
				ui.Spacer(),
				ui.Text("Apple Virtualization · Sandboxed").
					Font(ui.FontCaption2).
					ForegroundStyle(th.ContentTertiary.SwiftUIColor()),
			).Spacing(6),
		)
	}

	return ui.VStack(items...).Spacing(12).Padding(16).FillSize()
}

func (a *coveApp) topTabBar(th Theme, vm VMInfo, hasVM bool) ui.View {
	curTab := a.selectedTab.Get()
	tabButtons := make([]ui.Viewable, 0, len(tabLabels))
	for _, tab := range tabLabels {
		tab := tab
		active := curTab == tab.id
		fg := th.ContentSecondary.SwiftUIColor()
		bg := th.Control.SwiftUIColor()
		border := th.StrokeSubtle.SwiftUIColor()
		if active {
			fg = th.AccentOnContainer.SwiftUIColor()
			bg = th.AccentContainer.SwiftUIColor()
			border = th.AccentBorder.SwiftUIColor()
		}
		pill := ui.ButtonView(
			ui.HStack(
				ui.ImageSystem(tab.icon).ImageScale(ui.ImageScaleSmall),
				ui.Text(tab.title).Font(ui.FontCallout).FontWeight(ui.WeightMedium),
			).Spacing(6).PaddingEdges(ui.EdgeHorizontal, 12).PaddingEdges(ui.EdgeVertical, 6).
				ForegroundStyle(fg).
				BackgroundColor(bg).
				CornerRadius(CornerRadiusTabSelection).
				Overlay(ui.RoundedRectangle(CornerRadiusTabSelection).Stroke(border, StrokeWidthSubtle)),
			func() {
				a.selectedTab.Set(tab.id)
			},
		).ButtonStyle(ui.ButtonStyleBorderless)
		tabButtons = append(tabButtons, pill)
	}

	bar := ui.HStack(
		ui.HStack(tabButtons...).Spacing(6),
		ui.Spacer(),
		ui.Button("Refresh", a.refreshFleet).ButtonStyle(ui.ButtonStyleBordered),
		ui.Button("Launch VM", func() {
			if hasVM {
				a.launchVM(vm.Name)
			}
		}).ButtonStyle(ui.ButtonStyleBorderedProminent).Disabled(!hasVM),
		ui.Button("Settings", a.openSettings).ButtonStyle(ui.ButtonStyleBordered),
	).Spacing(8).Padding(10).FillWidth()

	return a.applySurface(bar, CornerRadiusCard, "cove-topbar")
}

func (a *coveApp) safetyStrip(th Theme, vm VMInfo, hasVM bool) ui.View {
	if !hasVM {
		return ui.HStack(
			a.badge("Sandboxed", "checkmark.shield.fill", th.SuccessContainer, th.SuccessOnContainer, th.SuccessBorder),
			a.badge("No VM Selected", "tray", th.Control, th.ContentSecondary, th.StrokeSubtle),
			ui.Spacer(),
		).Spacing(8).View
	}

	badges := []ui.Viewable{
		a.badge("Sandboxed", "checkmark.shield.fill", th.SuccessContainer, th.SuccessOnContainer, th.SuccessBorder),
		a.badge(fmt.Sprintf("VirtioFS :ro (%d)", vm.ReadOnlyShares), "lock.doc", th.InfoContainer, th.InfoOnContainer, th.InfoBorder),
	}

	if vm.ReadWriteShares > 0 {
		badges = append(badges,
			a.badge(fmt.Sprintf("VirtioFS :rw (%d)", vm.ReadWriteShares), "exclamationmark.triangle.fill", th.WarningContainer, th.WarningOnContainer, th.WarningBorder),
		)
	} else {
		badges = append(badges,
			a.badge("VirtioFS :rw (0)", "folder", th.Control, th.ContentSecondary, th.StrokeSubtle),
		)
	}

	if vm.Agent.Verified {
		badges = append(badges,
			a.badge("Agent VM", "bolt.shield.fill", th.AccentContainer, th.AccentOnContainer, th.AccentBorder),
		)
	}

	if vm.ParentVM != "" {
		badges = append(badges,
			a.badge("Parent: "+vm.ParentVM, "arrow.triangle.branch", th.ControlOnOverlay, th.ContentSecondary, th.Stroke),
		)
	}

	badges = append(badges, ui.Spacer())
	return ui.HStack(badges...).Spacing(8).FillWidth()
}

func (a *coveApp) badge(label, icon string, bg, fg, border RGBA) ui.View {
	return ui.HStack(
		ui.ImageSystem(icon).ImageScale(ui.ImageScaleSmall),
		ui.Text(label).Font(ui.FontCaption).FontWeight(ui.WeightMedium),
	).Spacing(5).
		PaddingEdges(ui.EdgeHorizontal, 9).
		PaddingEdges(ui.EdgeVertical, 5).
		ForegroundStyle(fg.SwiftUIColor()).
		BackgroundColor(bg.SwiftUIColor()).
		CornerRadius(CornerRadiusMicro).
		Overlay(ui.RoundedRectangle(CornerRadiusMicro).Stroke(border.SwiftUIColor(), StrokeWidthHairline))
}

func (a *coveApp) commandPalette(th Theme, vm VMInfo, hasVM bool) ui.View {
	navButtons := make([]ui.Viewable, 0, len(tabLabels))
	for _, tab := range tabLabels {
		tab := tab
		style := ui.ButtonStyleBordered
		if a.selectedTab.Get() == tab.id {
			style = ui.ButtonStyleBorderedProminent
		}
		navButtons = append(navButtons,
			ui.Button(tab.title, func() {
				a.selectedTab.Set(tab.id)
				a.showPalette.Set(false)
			}).ButtonStyle(style),
		)
	}

	panel := ui.VStack(
		ui.HStack(
			ui.ImageSystem("command").ForegroundStyle(th.Accent.SwiftUIColor()),
			ui.Text("Quick Actions").
				Font(ui.FontHeadline).
				ForegroundStyle(th.Content.SwiftUIColor()),
			ui.Spacer(),
			ui.Button("Close", func() { a.showPalette.Set(false) }).ButtonStyle(ui.ButtonStyleBorderless),
		),
		ui.HStack(
			ui.Text("View:").Font(ui.FontCaption).ForegroundStyle(th.ContentSecondary.SwiftUIColor()).FrameWidth(62),
			ui.HStack(navButtons...).Spacing(6),
			ui.Spacer(),
		),
		ui.HStack(
			ui.Text("Actions:").Font(ui.FontCaption).ForegroundStyle(th.ContentSecondary.SwiftUIColor()).FrameWidth(62),
			ui.Button("Launch Selected VM", func() {
				if hasVM {
					a.launchVM(vm.Name)
					a.showPalette.Set(false)
				}
			}).ButtonStyle(ui.ButtonStyleBorderedProminent).Disabled(!hasVM),
			ui.Button("Refresh Fleet", func() {
				a.refreshFleet()
				a.showPalette.Set(false)
			}).ButtonStyle(ui.ButtonStyleBordered),
			ui.Button("Toggle Dark / Light", func() {
				a.toggleAppearance()
				a.showPalette.Set(false)
			}).ButtonStyle(ui.ButtonStyleBordered),
			ui.Button("Settings", func() {
				a.showPalette.Set(false)
				a.openSettings()
			}).ButtonStyle(ui.ButtonStyleBordered),
			ui.Spacer(),
		).Spacing(6),
	).Spacing(8).Padding(12).FillWidth()

	return a.applySurface(panel, CornerRadiusCard, "cove-palette").
		Overlay(ui.RoundedRectangle(CornerRadiusCard).Stroke(th.AccentBorder.SwiftUIColor(), StrokeWidthSubtle))
}

func (a *coveApp) viewportCard(th Theme, vm VMInfo, hasVM bool) ui.View {
	var content ui.View
	if !hasVM {
		content = ui.VStack(
			ui.Spacer(),
			ui.ImageSystem("desktopcomputer").ImageScale(ui.ImageScaleLarge).ForegroundStyle(th.ContentTertiary.SwiftUIColor()),
			ui.Text("No Virtual Machines Discovered").
				Font(ui.FontTitle3).
				FontWeight(ui.WeightSemibold).
				ForegroundStyle(th.Content.SwiftUIColor()),
			ui.Text("Create a VM with `cove create` or click Refresh to scan ~/.vz/vms.").
				Font(ui.FontCallout).
				ForegroundStyle(th.ContentSecondary.SwiftUIColor()),
			ui.Spacer(),
		).Spacing(10).FillSize()
	} else {
		switch a.selectedTab.Get() {
		case tabConsole:
			content = a.consoleTabView(th, vm)
		case tabSnapshots:
			content = a.snapshotsTabView(th, vm)
		case tabShares:
			content = a.sharesTabView(th, vm)
		default:
			content = a.displayTabView(th, vm)
		}
	}

	card := content.Padding(20).FillSize()
	return a.applySurface(card, CornerRadiusCard, "cove-viewport").
		Overlay(ui.RoundedRectangle(CornerRadiusCard).Stroke(th.AccentLine.SwiftUIColor(), StrokeWidthStandard))
}

func (a *coveApp) displayTabView(th Theme, vm VMInfo) ui.View {
	stateText := "Stopped"
	stateBg := th.ControlOnOverlay
	stateFg := th.ContentSecondary
	stateBorder := th.Stroke
	if vm.Running {
		stateText = "Running"
		stateBg = th.SuccessContainer
		stateFg = th.SuccessOnContainer
		stateBorder = th.SuccessBorder
	}

	return ui.VStack(
		ui.HStack(
			ui.VStack(
				ui.Text(vm.Name).
					Font(ui.FontTitle2).
					FontWeight(ui.WeightBold).
					ForegroundStyle(th.Content.SwiftUIColor()),
				ui.Textf("%s Guest · Apple Virtualization", vm.GuestOS).
					Font(ui.FontSubheadline).
					ForegroundStyle(th.ContentSecondary.SwiftUIColor()),
			).Alignment(ui.HorizontalLeading).Spacing(4),
			ui.Spacer(),
			a.badge(stateText, "circle.fill", stateBg, stateFg, stateBorder),
		),
		ui.Divider(),
		ui.HStack(
			a.metricTile(th, "cpu", "vCPU Cores", fmt.Sprintf("%d", vm.CPU)),
			a.metricTile(th, "memorychip", "Memory", fmt.Sprintf("%d GB", vm.MemoryGB)),
			a.metricTile(th, "folder", "VirtioFS Shares", fmt.Sprintf("%d", len(vm.Volumes))),
		).Spacing(12),
		ui.VStack(
			a.detailRow(th, "Bundle Path", vm.BundlePath),
			a.detailRow(th, "Guest OS", vm.GuestOS),
			a.detailRow(th, "Parent VM", nonEmpty(vm.ParentVM, "None (standalone)")),
			a.detailRow(th, "Control Socket", filepath.Join(vm.BundlePath, "control.sock")),
		).Spacing(8).Padding(14).
			BackgroundColor(th.SurfaceRaised.SwiftUIColor()).
			CornerRadius(CornerRadiusCompact).
			Overlay(ui.RoundedRectangle(CornerRadiusCompact).Stroke(th.StrokeSubtle.SwiftUIColor(), StrokeWidthHairline)),
		ui.Spacer(),
		ui.HStack(
			ui.Button("Launch "+vm.Name, func() {
				a.launchVM(vm.Name)
			}).ButtonStyle(ui.ButtonStyleBorderedProminent),
			ui.Button("Refresh State", a.refreshFleet).ButtonStyle(ui.ButtonStyleBordered),
			ui.Spacer(),
		).Spacing(10),
	).Spacing(14).FillSize()
}

func (a *coveApp) consoleTabView(th Theme, vm VMInfo) ui.View {
	verifiedText := "Unverified"
	if vm.Agent.Verified {
		verifiedText = "Verified"
	}
	features := "None"
	if len(vm.Agent.Features) > 0 {
		features = strings.Join(vm.Agent.Features, ", ")
	}

	return ui.VStack(
		ui.HStack(
			ui.ImageSystem("terminal").ForegroundStyle(th.Accent.SwiftUIColor()).ImageScale(ui.ImageScaleLarge),
			ui.Textf("vsock://%s", vm.Name).
				Font(ui.FontTitle3).
				FontWeight(ui.WeightBold).
				Monospaced(true).
				ForegroundStyle(th.Content.SwiftUIColor()),
			ui.Spacer(),
			a.badge("Agent: "+verifiedText, "bolt.shield.fill", th.AccentContainer, th.AccentOnContainer, th.AccentBorder),
		).Spacing(8),
		ui.Divider(),
		ui.VStack(
			a.detailRow(th, "Endpoint", fmt.Sprintf("vsock://%s", vm.Name)),
			a.detailRow(th, "Platform", nonEmpty(vm.Agent.Platform, "macos")),
			a.detailRow(th, "Agent Version", nonEmpty(vm.Agent.Version, "unknown")),
			a.detailRow(th, "Features", features),
		).Spacing(8).Padding(14).
			BackgroundColor(th.ConsoleBackground.SwiftUIColor()).
			CornerRadius(CornerRadiusCompact).
			Overlay(ui.RoundedRectangle(CornerRadiusCompact).Stroke(th.Stroke.SwiftUIColor(), StrokeWidthHairline)),
		ui.VStack(
			ui.Text("$ cove ssh "+vm.Name).
				Font(ui.FontBody).
				Monospaced(true).
				ForegroundStyle(th.ConsoleForeground.SwiftUIColor()).
				FillWidthAligned(ui.AlignLeading),
			ui.Text("# Attach interactive guest console over virtio-vsock").
				Font(ui.FontCaption).
				Monospaced(true).
				ForegroundStyle(th.ContentSecondary.SwiftUIColor()).
				FillWidthAligned(ui.AlignLeading),
		).Spacing(6).Padding(14).FillWidth().
			BackgroundColor(th.ConsoleBackground.SwiftUIColor()).
			CornerRadius(CornerRadiusCompact),
		ui.Spacer(),
	).Spacing(14).FillSize()
}

func (a *coveApp) snapshotsTabView(th Theme, vm VMInfo) ui.View {
	return ui.VStack(
		ui.HStack(
			ui.ImageSystem("camera.metering.matrix").ForegroundStyle(th.Accent.SwiftUIColor()).ImageScale(ui.ImageScaleLarge),
			ui.Text("Snapshots & Checkpoints").
				Font(ui.FontTitle3).
				FontWeight(ui.WeightBold).
				ForegroundStyle(th.Content.SwiftUIColor()),
			ui.Spacer(),
		).Spacing(8),
		ui.Divider(),
		ui.VStack(
			a.detailRow(th, "VM Bundle", vm.Name),
			a.detailRow(th, "Parent Lineage", nonEmpty(vm.ParentVM, "Root image")),
			a.detailRow(th, "Checkpoint CLI", fmt.Sprintf("cove snapshot create %s", vm.Name)),
			a.detailRow(th, "List Snapshots", fmt.Sprintf("cove snapshot list %s", vm.Name)),
		).Spacing(8).Padding(14).
			BackgroundColor(th.SurfaceRaised.SwiftUIColor()).
			CornerRadius(CornerRadiusCompact).
			Overlay(ui.RoundedRectangle(CornerRadiusCompact).Stroke(th.StrokeSubtle.SwiftUIColor(), StrokeWidthHairline)),
		ui.Text("APFS copy-on-write forks and VM state checkpoints preserve disk and memory state with minimal overhead.").
			Font(ui.FontCallout).
			ForegroundStyle(th.ContentSecondary.SwiftUIColor()).
			FillWidthAligned(ui.AlignLeading),
		ui.Spacer(),
	).Spacing(14).FillSize()
}

func (a *coveApp) sharesTabView(th Theme, vm VMInfo) ui.View {
	rows := make([]ui.Viewable, 0, max(len(vm.Volumes), 1))
	if len(vm.Volumes) == 0 {
		rows = append(rows,
			ui.Text("No VirtioFS host shares configured for this VM.").
				Font(ui.FontCallout).
				ForegroundStyle(th.ContentSecondary.SwiftUIColor()).
				Padding(12),
		)
	} else {
		for _, vol := range vm.Volumes {
			modeBadge := a.badge(":rw", "pencil", th.WarningContainer, th.WarningOnContainer, th.WarningBorder)
			if vol.ReadOnly {
				modeBadge = a.badge(":ro", "lock.fill", th.InfoContainer, th.InfoOnContainer, th.InfoBorder)
			}
			rows = append(rows,
				ui.HStack(
					ui.VStack(
						ui.Text(vol.Tag).
							Font(ui.FontCallout).
							FontWeight(ui.WeightSemibold).
							ForegroundStyle(th.Content.SwiftUIColor()),
						ui.Text(vol.HostPath).
							Font(ui.FontCaption).
							Monospaced(true).
							ForegroundStyle(th.ContentSecondary.SwiftUIColor()),
					).Alignment(ui.HorizontalLeading).Spacing(2),
					ui.Spacer(),
					modeBadge,
				).Padding(12).FillWidth().
					BackgroundColor(th.SurfaceRaised.SwiftUIColor()).
					CornerRadius(CornerRadiusCompact).
					Overlay(ui.RoundedRectangle(CornerRadiusCompact).Stroke(th.StrokeSubtle.SwiftUIColor(), StrokeWidthHairline)),
			)
		}
	}

	return ui.VStack(
		ui.HStack(
			ui.ImageSystem("folder.badge.gearshape").ForegroundStyle(th.Accent.SwiftUIColor()).ImageScale(ui.ImageScaleLarge),
			ui.Text("VirtioFS Host → Guest Shares").
				Font(ui.FontTitle3).
				FontWeight(ui.WeightBold).
				ForegroundStyle(th.Content.SwiftUIColor()),
			ui.Spacer(),
			ui.Textf("%d :ro · %d :rw", vm.ReadOnlyShares, vm.ReadWriteShares).
				Font(ui.FontCaption).
				Monospaced(true).
				ForegroundStyle(th.ContentSecondary.SwiftUIColor()),
		).Spacing(8),
		ui.Divider(),
		ui.ScrollView(
			ui.VStack(rows...).Spacing(8).FillWidth(),
		).FillHeight(),
	).Spacing(14).FillSize()
}

func (a *coveApp) metricTile(th Theme, icon, label, value string) ui.View {
	return ui.VStack(
		ui.HStack(
			ui.ImageSystem(icon).ImageScale(ui.ImageScaleSmall).ForegroundStyle(th.Accent.SwiftUIColor()),
			ui.Text(label).Font(ui.FontCaption).ForegroundStyle(th.ContentSecondary.SwiftUIColor()),
			ui.Spacer(),
		).Spacing(6),
		ui.Text(value).
			Font(ui.FontTitle2).
			FontWeight(ui.WeightBold).
			Monospaced(true).
			ForegroundStyle(th.Content.SwiftUIColor()).
			FillWidthAligned(ui.AlignLeading),
	).Spacing(6).Padding(12).FillWidth().
		BackgroundColor(th.SurfaceRaised.SwiftUIColor()).
		CornerRadius(CornerRadiusCompact).
		Overlay(ui.RoundedRectangle(CornerRadiusCompact).Stroke(th.StrokeSubtle.SwiftUIColor(), StrokeWidthHairline))
}

func (a *coveApp) detailRow(th Theme, label, value string) ui.View {
	return ui.HStack(
		ui.Text(label).
			Font(ui.FontCallout).
			ForegroundStyle(th.ContentSecondary.SwiftUIColor()),
		ui.Spacer(),
		ui.Text(value).
			Font(ui.FontCallout).
			Monospaced(true).
			ForegroundStyle(th.Content.SwiftUIColor()).
			LineLimit(1),
	).View
}

func (a *coveApp) settingsView() ui.View {
	th := a.theme()
	isLight := a.appearance.Get() == appearanceLight

	darkStyle := ui.ButtonStyleBorderedProminent
	lightStyle := ui.ButtonStyleBordered
	if isLight {
		darkStyle = ui.ButtonStyleBordered
		lightStyle = ui.ButtonStyleBorderedProminent
	}

	content := ui.VStack(
		ui.Text("Appearance").
			Font(ui.FontHeadline).
			ForegroundStyle(th.Content.SwiftUIColor()).
			FillWidthAligned(ui.AlignLeading),
		ui.HStack(
			ui.Button("Dark", func() {
				a.appearance.Set(appearanceDark)
			}).ButtonStyle(darkStyle),
			ui.Button("Light", func() {
				a.appearance.Set(appearanceLight)
			}).ButtonStyle(lightStyle),
			ui.Spacer(),
		).Spacing(8),
		ui.Text("Uses native Liquid Glass on macOS 26+ with automatic material fallback.").
			Font(ui.FontCaption).
			ForegroundStyle(th.ContentSecondary.SwiftUIColor()).
			FillWidthAligned(ui.AlignLeading),
		ui.Divider(),
		ui.Text("Workspace & Isolation").
			Font(ui.FontHeadline).
			ForegroundStyle(th.Content.SwiftUIColor()).
			FillWidthAligned(ui.AlignLeading),
		ui.VStack(
			a.detailRow(th, "VM Directory", DefaultVMsDir()),
			a.detailRow(th, "Default Share Mode", "VirtioFS :ro (read-only)"),
			a.detailRow(th, "Control Socket", "0600 Unix socket + bearer token"),
			a.detailRow(th, "Runtime", "Pure Go · Apple Virtualization"),
		).Spacing(8).Padding(12).
			BackgroundColor(th.SurfaceRaised.SwiftUIColor()).
			CornerRadius(CornerRadiusCompact).
			Overlay(ui.RoundedRectangle(CornerRadiusCompact).Stroke(th.StrokeSubtle.SwiftUIColor(), StrokeWidthHairline)),
		ui.Spacer(),
	).Spacing(12).Padding(20).FillSize().BackgroundColor(th.Canvas.SwiftUIColor())

	if th.IsDark {
		return content.ColorScheme(ui.ColorSchemeDark)
	}
	return content.ColorScheme(ui.ColorSchemeLight)
}

func nonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}
