package resources

import _ "embed"

// IconICO embeds resources/ggclaim.ico directly into the binary so both the
// Windows PE executable resource (.syso) and the Windows 11 System Tray icon
// share the exact same multi-resolution icon asset.
//
//go:embed ggclaim.ico
var IconICO []byte
