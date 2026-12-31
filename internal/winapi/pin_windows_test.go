//go:build windows

package winapi

import "testing"

func TestResolvePinDWMConfigWin10VsWin11(t *testing.T) {
	tests := []struct {
		name    string
		rounded bool
		shadow  bool
		win11   bool
		want    pinDWMConfig
	}{
		{
			name:    "Win10 rounded card disables DWM NC frame to avoid square corner artifacts",
			rounded: true,
			shadow:  true,
			win11:   false,
			want: pinDWMConfig{
				ncPolicy:        dwmncrpDisabled,
				setWin11Attrs:   false,
				extendTopMargin: 0,
			},
		},
		{
			name:    "Win10 square shadow keeps DWM NC shadow without top frame extension",
			rounded: false,
			shadow:  true,
			win11:   false,
			want: pinDWMConfig{
				ncPolicy:        dwmncrpUseWindowStyle,
				setWin11Attrs:   false,
				extendTopMargin: 0,
			},
		},
		{
			name:    "Win10 seamless disables DWM NC frame",
			rounded: false,
			shadow:  false,
			win11:   false,
			want: pinDWMConfig{
				ncPolicy:        dwmncrpDisabled,
				setWin11Attrs:   false,
				extendTopMargin: 0,
			},
		},
		{
			name:    "Win11 rounded card enables DWM round corners borderless shadow",
			rounded: true,
			shadow:  true,
			win11:   true,
			want: pinDWMConfig{
				ncPolicy:        dwmncrpUseWindowStyle,
				setWin11Attrs:   true,
				cornerPref:      dwmwcpRound,
				borderColor:     dwmColorNone,
				extendTopMargin: 1,
			},
		},
		{
			name:    "Win11 square shadow disables rounding and suppresses border",
			rounded: false,
			shadow:  true,
			win11:   true,
			want: pinDWMConfig{
				ncPolicy:        dwmncrpUseWindowStyle,
				setWin11Attrs:   true,
				cornerPref:      dwmwcpDoNotRound,
				borderColor:     dwmColorNone,
				extendTopMargin: 1,
			},
		},
		{
			name:    "Win11 seamless disables DWM NC frame and top extension",
			rounded: false,
			shadow:  false,
			win11:   true,
			want: pinDWMConfig{
				ncPolicy:        dwmncrpDisabled,
				setWin11Attrs:   true,
				cornerPref:      dwmwcpDoNotRound,
				borderColor:     dwmColorNone,
				extendTopMargin: 0,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := resolvePinDWMConfig(tc.rounded, tc.shadow, tc.win11)
			if got != tc.want {
				t.Fatalf("resolvePinDWMConfig(rounded=%v, shadow=%v, win11=%v) = %+v, want %+v",
					tc.rounded, tc.shadow, tc.win11, got, tc.want)
			}
		})
	}
}
