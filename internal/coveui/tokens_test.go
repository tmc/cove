package coveui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestAllThemes(t *testing.T) {
	want := []struct {
		id     string
		name   string
		isDark bool
	}{
		{id: "deep-harbor", name: "Deep Harbor", isDark: true},
		{id: "slate-dock", name: "Slate Dock", isDark: true},
		{id: "amber-console", name: "Amber Console", isDark: true},
		{id: "seafoam-light", name: "Seafoam Light", isDark: false},
		{id: "porcelain-light", name: "Porcelain Light", isDark: false},
	}

	if len(AllThemes) != len(want) {
		t.Fatalf("len(AllThemes) = %d, want %d", len(AllThemes), len(want))
	}
	if DefaultTheme != DeepHarbor {
		t.Fatalf("DefaultTheme.ID = %q, want %q", DefaultTheme.ID, DeepHarbor.ID)
	}

	for i, w := range want {
		got := AllThemes[i]
		if got.ID != w.id || got.Name != w.name || got.IsDark != w.isDark {
			t.Errorf("AllThemes[%d] = {%q, %q, %v}, want {%q, %q, %v}",
				i, got.ID, got.Name, got.IsDark, w.id, w.name, w.isDark)
		}
	}
}

func TestThemeByID(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		wantID string
	}{
		{name: "deep-harbor", input: "deep-harbor", wantID: "deep-harbor"},
		{name: "slate-dock", input: "slate-dock", wantID: "slate-dock"},
		{name: "amber-console", input: "amber-console", wantID: "amber-console"},
		{name: "seafoam-light", input: "seafoam-light", wantID: "seafoam-light"},
		{name: "porcelain-light", input: "porcelain-light", wantID: "porcelain-light"},
		{name: "unknown falls back to default", input: "nonexistent", wantID: DefaultTheme.ID},
		{name: "empty falls back to default", input: "", wantID: DefaultTheme.ID},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ThemeByID(tc.input)
			if got.ID != tc.wantID {
				t.Errorf("ThemeByID(%q).ID = %q, want %q", tc.input, got.ID, tc.wantID)
			}
		})
	}
}

func TestThemeRGBABounds(t *testing.T) {
	checkRGBA := func(t *testing.T, themeID, field string, c RGBA) {
		t.Helper()
		for _, ch := range []struct {
			name string
			v    float64
		}{
			{"R", c.R}, {"G", c.G}, {"B", c.B}, {"A", c.A},
		} {
			if ch.v < 0 || ch.v > 1 {
				t.Errorf("%s.%s.%s = %v, want in [0, 1]", themeID, field, ch.name, ch.v)
			}
		}
	}

	for _, th := range AllThemes {
		t.Run(th.ID, func(t *testing.T) {
			tokens := map[string]RGBA{
				"Canvas":              th.Canvas,
				"SurfaceSubtle":       th.SurfaceSubtle,
				"SurfaceRaised":       th.SurfaceRaised,
				"Surface":             th.Surface,
				"ConsoleBackground":   th.ConsoleBackground,
				"StrokeSubtle":        th.StrokeSubtle,
				"Stroke":              th.Stroke,
				"ControlHover":        th.ControlHover,
				"Control":             th.Control,
				"ControlOnOverlay":    th.ControlOnOverlay,
				"Content":             th.Content,
				"ContentSecondary":    th.ContentSecondary,
				"ContentTertiary":     th.ContentTertiary,
				"Accent":              th.Accent,
				"AccentSolid":         th.AccentSolid,
				"AccentOnSolid":       th.AccentOnSolid,
				"AccentContainer":     th.AccentContainer,
				"AccentOnContainer":   th.AccentOnContainer,
				"AccentBorder":        th.AccentBorder,
				"Selection":           th.Selection,
				"SelectionForeground": th.SelectionForeground,
				"Success":             th.Success,
				"SuccessContainer":    th.SuccessContainer,
				"SuccessOnContainer":  th.SuccessOnContainer,
				"SuccessBorder":       th.SuccessBorder,
				"Info":                th.Info,
				"InfoContainer":       th.InfoContainer,
				"InfoOnContainer":     th.InfoOnContainer,
				"InfoBorder":          th.InfoBorder,
				"Warning":             th.Warning,
				"WarningContainer":    th.WarningContainer,
				"WarningOnContainer":  th.WarningOnContainer,
				"WarningBorder":       th.WarningBorder,
				"Danger":              th.Danger,
				"DangerContainer":     th.DangerContainer,
				"DangerOnContainer":   th.DangerOnContainer,
				"DangerBorder":        th.DangerBorder,
			}
			for name, rgba := range tokens {
				checkRGBA(t, th.ID, name, rgba)
			}
			for i, rgba := range th.ANSI {
				checkRGBA(t, th.ID, "ANSI", rgba)
				if rgba.A != 1.0 {
					t.Errorf("%s.ANSI[%d].A = %v, want 1.0", th.ID, i, rgba.A)
				}
			}
		})
	}
}

func TestGeometryConstants(t *testing.T) {
	if CornerRadiusMicro != 5 ||
		CornerRadiusCompact != 10 ||
		CornerRadiusCard != 12 ||
		CornerRadiusTabSelection != 16.5 ||
		CornerRadiusWindow != 16.5 ||
		CornerRadiusCapsuleContainer != 40 {
		t.Fatalf("unexpected CornerRadius constants")
	}
	if StrokeWidthHairline != 0.5 ||
		StrokeWidthSubtle != 0.7 ||
		StrokeWidthStandard != 1.0 {
		t.Fatalf("unexpected StrokeWidth constants")
	}
}

func TestMaterialStyle(t *testing.T) {
	tests := []struct {
		style           MaterialStyle
		wantName        string
		wantLiquidGlass bool
		wantOpacity     float64
	}{
		{MaterialStyleModern, "Modern", true, 0.70},
		{MaterialStyleBlendTheme, "Blend Theme", true, 0.80},
		{MaterialStyleUseTheme, "Use Theme", false, 0.85},
		{MaterialStyleSystem, "System", false, 0.72},
		{MaterialStyleSequoia, "Sequoia", false, 0.75},
	}

	if len(AllMaterialStyles) != len(tests) {
		t.Fatalf("len(AllMaterialStyles) = %d, want %d", len(AllMaterialStyles), len(tests))
	}

	for _, tc := range tests {
		t.Run(string(tc.style), func(t *testing.T) {
			if got := tc.style.DisplayName(); got != tc.wantName {
				t.Errorf("DisplayName() = %q, want %q", got, tc.wantName)
			}
			if got := tc.style.UsesLiquidGlass(); got != tc.wantLiquidGlass {
				t.Errorf("UsesLiquidGlass() = %v, want %v", got, tc.wantLiquidGlass)
			}
			if got := tc.style.InactivePaneOpacity(); got != tc.wantOpacity {
				t.Errorf("InactivePaneOpacity() = %v, want %v", got, tc.wantOpacity)
			}
			if tc.style.Summary() == "" {
				t.Errorf("Summary() is empty")
			}
		})
	}
}

func TestTokensMatchJSONSource(t *testing.T) {
	jsonPath := filepath.Join("..", "..", "swift", "CoveUI", "Tokens", "cove-themes.json")
	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("read %s: %v", jsonPath, err)
	}

	var doc struct {
		DefaultTheme string `json:"defaultTheme"`
		Themes       []struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			IsDark bool   `json:"isDark"`
			Tokens struct {
				Canvas [4]float64   `json:"canvas"`
				Accent [4]float64   `json:"accent"`
				Danger [4]float64   `json:"danger"`
				ANSI   [][4]float64 `json:"ansi"`
			} `json:"tokens"`
		} `json:"themes"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal %s: %v", jsonPath, err)
	}

	if DefaultTheme.ID != doc.DefaultTheme {
		t.Errorf("DefaultTheme.ID = %q, want %q", DefaultTheme.ID, doc.DefaultTheme)
	}
	if len(AllThemes) != len(doc.Themes) {
		t.Fatalf("len(AllThemes) = %d, want %d", len(AllThemes), len(doc.Themes))
	}

	toRGBA := func(v [4]float64) RGBA {
		return RGBA{R: v[0], G: v[1], B: v[2], A: v[3]}
	}

	for i, jt := range doc.Themes {
		gt := AllThemes[i]
		if gt.ID != jt.ID || gt.Name != jt.Name || gt.IsDark != jt.IsDark {
			t.Errorf("theme[%d] metadata mismatch: got {%q, %q, %v}", i, gt.ID, gt.Name, gt.IsDark)
		}
		if gt.Canvas != toRGBA(jt.Tokens.Canvas) {
			t.Errorf("%s.Canvas = %+v, want %+v", gt.ID, gt.Canvas, toRGBA(jt.Tokens.Canvas))
		}
		if gt.Accent != toRGBA(jt.Tokens.Accent) {
			t.Errorf("%s.Accent = %+v, want %+v", gt.ID, gt.Accent, toRGBA(jt.Tokens.Accent))
		}
		if gt.Danger != toRGBA(jt.Tokens.Danger) {
			t.Errorf("%s.Danger = %+v, want %+v", gt.ID, gt.Danger, toRGBA(jt.Tokens.Danger))
		}
		for aIdx, aVal := range jt.Tokens.ANSI {
			if gt.ANSI[aIdx] != toRGBA(aVal) {
				t.Errorf("%s.ANSI[%d] = %+v, want %+v", gt.ID, aIdx, gt.ANSI[aIdx], toRGBA(aVal))
			}
		}
	}
}
