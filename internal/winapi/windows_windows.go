//go:build windows

package winapi

import (
	"image"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type procAppMeta struct {
	name   string
	isGame bool
}

var (
	win11CheckOnce sync.Once
	win11Detected  bool

	enumWindowsOnce    sync.Once
	enumWindowsCB      uintptr
	enumWindowsMu      sync.Mutex
	enumWindowsSelfPID uintptr
	enumWindowsOut     *[]WindowInfo
	enumWindowsPIDMap  map[uint32]procAppMeta

	procGetForegroundWindow = user32.NewProc("GetForegroundWindow")
	procGetClassNameW       = user32.NewProc("GetClassNameW")
)

func initEnumWindowsCB() {
	enumWindowsOnce.Do(func() {
		enumWindowsCB = syscall.NewCallback(func(hwnd, lParam uintptr) uintptr {
			out := enumWindowsOut
			if out == nil {
				return 1
			}
			vis, _, _ := procIsWindowVisible.Call(hwnd)
			if vis == 0 {
				return 1
			}
			iconic, _, _ := procIsIconic.Call(hwnd)
			if iconic != 0 {
				return 1
			}

			// Skip our own app's windows (editor, overlays, pins).
			var pid uint32
			procGetWindowThreadProcess.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
			if uintptr(pid) == enumWindowsSelfPID {
				return 1
			}

			// Skip cloaked UWP/virtual-desktop windows.
			var cloaked uint32
			r, _, _ := procDwmGetWindowAttribute.Call(
				hwnd,
				dwmwaCloaked,
				uintptr(unsafe.Pointer(&cloaked)),
				unsafe.Sizeof(cloaked),
			)
			if r == 0 && cloaked != 0 {
				return 1
			}

			// Skip click-through overlays (desktop pets, lyrics, HUDs) and non-activating tool ghosts.
			exIdx := int32(gwlExStyle)
			exStyle, _, _ := procGetWindowLongPtrW.Call(hwnd, uintptr(exIdx))
			if shouldSkipWindowExStyle(exStyle) {
				return 1
			}

			// Prefer DWMWA_EXTENDED_FRAME_BOUNDS so invisible drop-shadow borders aren't included!
			var wr winRect
			r2, _, _ := procDwmGetWindowAttribute.Call(
				hwnd,
				dwmwaExtendedFrameBounds,
				uintptr(unsafe.Pointer(&wr)),
				unsafe.Sizeof(wr),
			)
			if r2 != 0 {
				procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr)))
			}

			bounds := image.Rect(int(wr.Left), int(wr.Top), int(wr.Right), int(wr.Bottom))
			if bounds.Dx() < 24 || bounds.Dy() < 24 {
				return 1
			}

			title := windowTitle(hwnd)
			if title == "" || title == "Program Manager" || title == "Windows Input Experience" {
				return 1
			}

			maximized := false
			if z, _, _ := procIsZoomed.Call(hwnd); z != 0 {
				maximized = true
			}
			cornerRadius := detectWindowCornerRadius(hwnd, maximized)

			var pm procAppMeta
			if enumWindowsPIDMap != nil {
				if cached, ok := enumWindowsPIDMap[pid]; ok {
					pm = cached
				} else {
					pm = processAppMeta(pid)
					enumWindowsPIDMap[pid] = pm
				}
			}

			*out = append(*out, WindowInfo{
				Handle:       hwnd,
				Title:        title,
				AppName:      pm.name,
				IsGame:       pm.isGame,
				Bounds:       bounds,
				CornerRadius: cornerRadius,
				Maximized:    maximized,
			})
			return 1
		})
	})
}

// ListVisibleWindows returns all visible, uncloaked, non-minimized top-level
// windows belonging to other processes, ordered front-to-back for smart window
// snapping during capture.
func ListVisibleWindows() []WindowInfo {
	initEnumWindowsCB()
	selfPID, _, _ := procGetCurrentProcessId.Call()
	enumWindowsMu.Lock()
	var results []WindowInfo
	enumWindowsSelfPID = selfPID
	enumWindowsOut = &results
	enumWindowsPIDMap = make(map[uint32]procAppMeta, 16)
	procEnumWindows.Call(enumWindowsCB, 0)
	enumWindowsOut = nil
	enumWindowsPIDMap = nil
	enumWindowsMu.Unlock()
	return results
}

// ForegroundWindowInfo returns metadata (AppName, Title, IsGame, Bounds) for the
// current non-Koma foreground window, falling back to the top visible window.
func ForegroundWindowInfo() WindowInfo {
	selfPID, _, _ := procGetCurrentProcessId.Call()
	hwnd, _, _ := procGetForegroundWindow.Call()
	if hwnd != 0 {
		vis, _, _ := procIsWindowVisible.Call(hwnd)
		iconic, _, _ := procIsIconic.Call(hwnd)
		var pid uint32
		procGetWindowThreadProcess.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if vis != 0 && iconic == 0 && pid != 0 && uintptr(pid) != selfPID {
			var cloaked uint32
			rCloak, _, _ := procDwmGetWindowAttribute.Call(hwnd, dwmwaCloaked, uintptr(unsafe.Pointer(&cloaked)), unsafe.Sizeof(cloaked))
			exIdx := int32(gwlExStyle)
			exStyle, _, _ := procGetWindowLongPtrW.Call(hwnd, uintptr(exIdx))
			cls := windowClassName(hwnd)
			if (rCloak != 0 || cloaked == 0) && !shouldSkipWindowExStyle(exStyle) && !isDesktopOrShellChromeClass(cls) {
				var wr winRect
				if r2, _, _ := procDwmGetWindowAttribute.Call(hwnd, dwmwaExtendedFrameBounds, uintptr(unsafe.Pointer(&wr)), unsafe.Sizeof(wr)); r2 != 0 {
					procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr)))
				}
				bounds := image.Rect(int(wr.Left), int(wr.Top), int(wr.Right), int(wr.Bottom))
				title := windowTitle(hwnd)
				if bounds.Dx() >= 24 && bounds.Dy() >= 24 &&
					title != "Program Manager" && title != "Windows Input Experience" {
					pm := processAppMeta(pid)
					if !isShellHostProcessName(pm.name) && (title != "" || pm.name != "") {
						maximized := false
						if z, _, _ := procIsZoomed.Call(hwnd); z != 0 {
							maximized = true
						}
						return WindowInfo{
							Handle:    hwnd,
							Title:     title,
							AppName:   pm.name,
							IsGame:    pm.isGame,
							Bounds:    bounds,
							Maximized: maximized,
						}
					}
				}
			}
		}
	}
	if wins := ListVisibleWindows(); len(wins) > 0 {
		return wins[0]
	}
	return WindowInfo{}
}

func windowClassName(hwnd uintptr) string {
	var buf [64]uint16
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 || int(n) > len(buf) {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

func isDesktopOrShellChromeClass(cls string) bool {
	switch cls {
	case "Progman", "WorkerW", "Shell_TrayWnd", "Shell_SecondaryTrayWnd":
		return true
	}
	return false
}

func isShellHostProcessName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "searchhost", "shellexperiencehost", "startmenuexperiencehost", "textinputhost":
		return true
	}
	return false
}

func processAppMeta(pid uint32) procAppMeta {
	if pid == 0 {
		return procAppMeta{}
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return procAppMeta{}
	}
	defer windows.CloseHandle(h)

	buf := make([]uint16, 512)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil || size == 0 {
		return procAppMeta{}
	}
	full := syscall.UTF16ToString(buf[:size])
	name, isGame := ParseProcessImagePath(full)
	if name == "" {
		base := filepath.Base(full)
		ext := filepath.Ext(base)
		if strings.EqualFold(ext, ".exe") {
			base = base[:len(base)-len(ext)]
		}
		name = strings.TrimSpace(base)
	}
	return procAppMeta{name: name, isGame: isGame}
}

func windowTitle(hwnd uintptr) string {
	n, _, _ := procGetWindowTextLengthW.Call(hwnd)
	if n == 0 || n > 512 {
		return ""
	}
	buf := make([]uint16, n+1)
	procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), n+1)
	return strings.TrimSpace(syscall.UTF16ToString(buf))
}

func isWindows11OrLater() bool {
	win11CheckOnce.Do(func() {
		major, _, build := windows.RtlGetNtVersionNumbers()
		win11Detected = major > 10 || (major == 10 && build >= 22000)
	})
	return win11Detected
}

func detectWindowCornerRadius(hwnd uintptr, maximized bool) int {
	if maximized || hwnd == 0 {
		return 0
	}
	var pref uint32
	if r, _, _ := procDwmGetWindowAttribute.Call(hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&pref)), unsafe.Sizeof(pref)); r == 0 {
		switch pref {
		case dwmwcpDoNotRound:
			return 0
		case dwmwcpRoundSmall:
			return 4
		case dwmwcpRound:
			return 8
		}
	}
	if !isWindows11OrLater() {
		return 0
	}
	styleIdx := int32(gwlStyle)
	if style, _, _ := procGetWindowLongPtrW.Call(hwnd, uintptr(styleIdx)); (style&(wsCaption|wsThickFrame)) != 0 || (style&wsPopup) == 0 {
		return 8
	}
	return 0
}
