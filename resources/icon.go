package resources

import _ "embed"

// IconPNG holds the authoritative application icon PNG shared by packaging,
// the system tray, Studio chrome, and the native updater dialog.
//
//go:embed icon.png
var IconPNG []byte
