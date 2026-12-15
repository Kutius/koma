#!/bin/sh
# Signs a macOS .app bundle for `mygo build` (macos.signCommand).
#
# - On macOS: uses Apple `codesign` (KOMA_MACOS_SIGN_IDENTITY or ad-hoc "-").
# - On Linux/other: uses `rcodesign` when KOMA_MACOS_P12_FILE is set (or when
#   `rcodesign` is available on PATH), enabling zero-macOS-runner CI releases.
# - Without a signing certificate or `rcodesign` on non-macOS (e.g. local dev
#   or CI compile checks), exits 0 cleanly.
set -eu

app="${1:?missing .app bundle path}"

if [ "$(uname -s)" = "Darwin" ]; then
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
  exit 0
fi

rcodesign_bin="${RCODESIGN:-rcodesign}"
p12_file="${KOMA_MACOS_P12_FILE:-}"
p12_pass_file="${KOMA_MACOS_P12_PASSWORD_FILE:-}"

if [ -n "$p12_file" ]; then
  if ! command -v "$rcodesign_bin" >/dev/null 2>&1; then
    echo "sign-macos.sh: KOMA_MACOS_P12_FILE is set but '$rcodesign_bin' was not found in PATH" >&2
    exit 1
  fi
  set -- sign --p12-file "$p12_file"
  if [ -n "$p12_pass_file" ]; then
    set -- "$@" --p12-password-file "$p12_pass_file"
  fi
  if [ "${KOMA_MACOS_APPLE_DEVELOPER_ID:-0}" = "1" ]; then
    set -- "$@" --code-signature-flags runtime
  else
    set -- "$@" --timestamp-url none
  fi
  "$rcodesign_bin" "$@" "$app"
  "$rcodesign_bin" print-signature-info "$app" | grep -E 'identifier:|designated|signature_verifies:' || true
elif command -v "$rcodesign_bin" >/dev/null 2>&1; then
  "$rcodesign_bin" sign "$app"
fi
