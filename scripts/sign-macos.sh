#!/bin/sh
# Signs a macOS .app bundle for `mygo build` (macos.signCommand).
#
# - With KOMA_MACOS_SIGN_IDENTITY set: signs with that certificate so macOS TCC
#   (Screen Recording / Accessibility) binds to identifier + certificate leaf hash
#   instead of volatile cdhash, keeping permissions intact across app upgrades.
#   Developer ID identities enable hardened runtime & timestamp; self-signed
#   identities use --timestamp=none so Apple's TSA does not reject them.
# - Without KOMA_MACOS_SIGN_IDENTITY: falls back to ad-hoc signing ("-").
set -eu

app="${1:?missing .app bundle path}"

if [ "$(uname -s)" != "Darwin" ]; then
  exit 0
fi

identity="${KOMA_MACOS_SIGN_IDENTITY:-}"
keychain="${KOMA_MACOS_SIGN_KEYCHAIN:-}"

if [ -n "$identity" ]; then
  set -- --force --deep --sign "$identity"
  if [ -n "$keychain" ]; then
    set -- "$@" --keychain "$keychain"
  fi
  case "$identity" in
    "Developer ID Application:"*)
      set -- "$@" --options runtime --timestamp
      ;;
    *)
      set -- "$@" --timestamp=none
      ;;
  esac
  codesign "$@" "$app"
else
  codesign --force --deep --sign - "$app"
fi

codesign -d -r- "$app" 2>&1 || true
