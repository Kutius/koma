# AGENTS.md — Koma

Native Windows screenshot and annotation app (Go + MyGo Direct3D 11, `CGO_ENABLED=0`).

## Commands & Verification

```powershell
# Fast targeted package check (use for localized constant/color/optical tweaks)
$env:CGO_ENABLED="0"; go test -count=1 ./internal/glasswork

# Full unit, headless UI, and static architecture invariant tests + vet
$env:CGO_ENABLED="0"; go test -count=1 ./...
go tool mygo vet .

# Visual QA PNG previews (always use absolute path; runs settled shaders with ReduceMotion: true)
$env:KOMA_PREVIEW_DIR = "$PWD\scratch\previews"; go test -count=1 -run TestKomaGlassworkAndToolbarClicks ./internal/app

# Build Koma.exe + installer (stop resident tray instance first or Koma.exe is locked)
Get-Process -Name Koma -ErrorAction SilentlyContinue | Stop-Process -Force
go tool mygo build
```

**Verification discipline**:
- Match verification scope to change risk: pure color/optical constant tweaks only need targeted package tests (e.g. `go test -count=1 ./internal/glasswork`) and optional visual inspection; structural shader, layout, interaction, or cross-package changes need full `go test ./...`, `go tool mygo vet .`, and `KOMA_PREVIEW_DIR` PNG inspection (`Home`, `QQ overlay`, `100% fullscreen overlay`, `Studio`, `Scroll overlay`).
- Reserve automated tests for durable invariants (compilation, crash-freedom, contracts, layout bounds, input isolation, memory/GC leaks) rather than brittle one-off aesthetic/pixel-taste assertions.

## Design & UX Discipline

- **Quiet optical instrument**: QQ截图-style zero-window-switching capture. Let layout explain itself; never add instructional banners, footer hint strips, or empty helper-text bars. Keep features focused (no decorative Beautify backdrops/frames, screen recording, cloud sync, or WebView).
- **Accessibility & motion**: Give every interactive control `.Role(ui.RoleButton).Label(...)` and concise `.Tooltip(...)`. Never animate keyboard-initiated actions; respect `ReduceMotion` and `ReduceTransparency`.
- **Solar Icons**: Pair `Line Duotone` (idle, `1.72` stroke) with `Bold Duotone` (active/pressed/CTA) via `ic.For(active || pressed)` + `.ContentTransition(ui.ContentTransition{})`. Use `.Active` on primary blue CTAs and the theme switcher.

## Non-Obvious Architecture Rules

*(Static AST & unit guards in `arch_invariants_test.go`, `internal/glasswork/invariants_test.go`, `internal/icons/icons_test.go`, and `internal/app/invariants_test.go` already enforce `CGO_ENABLED=0`, no `DragWindow`+`Clicked`/`RightClicked`, `SpringOptions` mixing, zero `Motion.Blur`, no `Fly: true` on `LensMatch`, no `VibrancyMica`, `Transparent: true` root clearing, glass border/rim rules, straight-alpha `AppIconPNG`, undo caps, version sync, and Markdown links.)*

- **Input isolation**: Keep overlay surfaces and floating toolbars as siblings inside root `ui.Box(c).Fill()` (never toolbar inside surface). Call `bar.Clicked()` on every floating glass bar to absorb stray clicks. Keep the Studio `DragWindow()` strip underneath the top glass capsules.
- **Fullscreen overlay toolbar**: Pass measured widths (`measuredMainW`, `measuredSubW`) into `ComputeToolbarLayout` and call `c.Invalidate()` on frame 0 when unmeasured so `完成` never clips off-screen.
- **Native window chrome & memory**: Call `a.SyncWindowTheme()` on new windows and theme toggles so Windows caption buttons keep contrast. Keep history as compressed `PNG []byte` (12 entries / 24 MiB cap), clear image/GPU bitmap refs on close/park, call `reclaimMemoryAsync()`, and back new release paths with `weak.Pointer` GC tests.
- **Headless UI tests**: Default interaction/layout `ui.Tester` tests to `ReduceMotion: true, ReduceTransparency: true` (avoids 20-frame CPU Kage shader stalls on CI) while preserving `TestLiquidGlassShadersRenderSmoke` and `TestGlassSelectClickKeyboardAndEscape`.

## Changelog (`CHANGELOG.md`)

Each `## <version>` section renders verbatim in Koma's compact `620x440` native update dialog and GitHub Releases. Write for everyday users deciding in 3 seconds:
- **Format**: 2–4 bullets, each `- **自明短标题**：35~55 字大白话` (natural, self-explanatory title without rigid character-count truncation; 1–2 short sentences, no semicolons, no `—`/`–`).
- **Outcomes only**: State user-visible capabilities or fixed symptoms, never internal APIs, shaders, GC, or root causes. Mention at most one primary trigger per feature. Diff against the previous release only; never rewrite published versions.
