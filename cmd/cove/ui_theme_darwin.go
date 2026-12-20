//go:build darwin

package main

import (
	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/corefoundation"
	"github.com/tmc/apple/objc"
)

type coveColor struct {
	r, g, b, a float64
}

const (
	coveHexCanvas = "#07111b"
	coveHexAccent = "#47e0c2"

	coveCornerRadiusCompact = 10.0
	coveCornerRadiusCard    = 12.0
	coveBorderWidthSubtle   = 0.7
)

var (
	coveColorCanvas           = coveColor{0.028, 0.066, 0.108, 1.0}
	coveColorSurface          = coveColor{0.046, 0.082, 0.122, 1.0}
	coveColorSurfaceRaised    = coveColor{0.089, 0.128, 0.172, 1.0}
	coveColorStrokeSubtle     = coveColor{0.745, 0.812, 0.858, 0.16}
	coveColorStroke           = coveColor{0.745, 0.812, 0.858, 0.28}
	coveColorContent          = coveColor{0.745, 0.812, 0.858, 1.0}
	coveColorContentSecondary = coveColor{0.745, 0.812, 0.858, 0.66}
	coveColorAccent           = coveColor{0.318, 0.888, 0.765, 1.0}
	coveColorSuccess          = coveColor{0.351, 0.793, 0.595, 1.0}
	coveColorWarning          = coveColor{0.820, 0.701, 0.379, 1.0}
	coveColorDanger           = coveColor{0.866, 0.406, 0.399, 1.0}
)

func (c coveColor) withAlpha(alpha float64) coveColor {
	c.a = alpha
	return c
}

func nsColorDisplayP3(c coveColor) objc.ID {
	cls := objc.ID(objc.GetClass("NSColor"))
	if cls == 0 {
		return 0
	}
	selP3 := objc.Sel("colorWithDisplayP3Red:green:blue:alpha:")
	if objc.Send[bool](cls, objc.Sel("respondsToSelector:"), selP3) {
		if id := objc.Send[objc.ID](cls, selP3, c.r, c.g, c.b, c.a); id != 0 {
			return id
		}
	}
	return objc.Send[objc.ID](cls, objc.Sel("colorWithSRGBRed:green:blue:alpha:"), c.r, c.g, c.b, c.a)
}

func cgColorDisplayP3(c coveColor) objc.ID {
	color := nsColorDisplayP3(c)
	if color == 0 {
		return 0
	}
	return objc.Send[objc.ID](color, objc.Sel("CGColor"))
}

func newHUDVisualEffectView(frame corefoundation.CGRect) appkit.NSVisualEffectView {
	vev := appkit.NewVisualEffectViewWithFrame(frame)
	vev.SetMaterial(appkit.NSVisualEffectMaterialHUDWindow)
	vev.SetBlendingMode(appkit.NSVisualEffectBlendingModeWithinWindow)
	vev.SetState(appkit.NSVisualEffectStateActive)
	objc.Send[objc.ID](vev.ID, objc.Sel("setWantsLayer:"), true)
	if appearance := objc.Send[objc.ID](
		objc.ID(objc.GetClass("NSAppearance")),
		objc.Sel("appearanceNamed:"),
		objc.String("NSAppearanceNameVibrantDark"),
	); appearance != 0 {
		objc.Send[objc.ID](vev.ID, objc.Sel("setAppearance:"), appearance)
	}
	return vev
}

func styleDeepHarborCard(view appkit.NSView, fill, border coveColor, cornerRadius, borderWidth float64) {
	objc.Send[objc.ID](view.ID, objc.Sel("setWantsLayer:"), true)
	layer := objc.Send[objc.ID](view.ID, objc.Sel("layer"))
	if layer == 0 {
		return
	}
	objc.Send[objc.ID](layer, objc.Sel("setBackgroundColor:"), cgColorDisplayP3(fill))
	objc.Send[objc.ID](layer, objc.Sel("setCornerRadius:"), cornerRadius)
	objc.Send[objc.ID](layer, objc.Sel("setBorderWidth:"), borderWidth)
	objc.Send[objc.ID](layer, objc.Sel("setBorderColor:"), cgColorDisplayP3(border))
	objc.Send[objc.ID](layer, objc.Sel("setMasksToBounds:"), true)
}

func newDeepHarborSpinner(frame corefoundation.CGRect) appkit.NSProgressIndicator {
	spinner := appkit.NewProgressIndicatorWithFrame(frame)
	spinner.SetStyle(appkit.NSProgressIndicatorStyleSpinning)
	spinner.SetControlSize(appkit.NSControlSizeSmall)
	spinner.SetIndeterminate(true)
	spinner.SetDisplayedWhenStopped(false)
	spinner.StartAnimation(nil)
	return spinner
}

func newTemplateSFSymbol(symbolName, description string) appkit.NSImage {
	if symbolName == "" {
		return appkit.NSImage{}
	}
	img := appkit.NewImageWithSystemSymbolNameAccessibilityDescription(symbolName, description)
	if img.ID == 0 {
		return appkit.NSImage{}
	}
	objc.Send[struct{}](img.ID, objc.Sel("setTemplate:"), true)
	return img
}
