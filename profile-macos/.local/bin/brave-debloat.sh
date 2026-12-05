#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(dirname -- "$(realpath -- "${BASH_SOURCE[0]}")")"
readonly SCRIPT_DIR
readonly PROFILE_FILE="$SCRIPT_DIR/../share/brave-debloat/brave-debloat.mobileconfig"
readonly PROFILE_ID="local.dotfiles.brave-debloat"
readonly SETTINGS_PANE="x-apple.systempreferences:com.apple.Profiles-Settings.extension"

die() {
	printf 'Error: %s\n' "$1" >&2
	exit 1
}

(($# == 0)) || die "unexpected argument: $1"
[[ "$(uname -s)" == Darwin ]] || die 'macOS only'
[[ -f "$PROFILE_FILE" ]] || die "profile is missing: $PROFILE_FILE"
plutil -lint -s -- "$PROFILE_FILE" || die "profile is not a valid plist: $PROFILE_FILE"

installed_profiles="$(profiles list -o stdout-xml)" || die 'cannot list installed profiles'
if grep -qF -- "<string>$PROFILE_ID</string>" <<<"$installed_profiles"; then
	printf 'Brave Debloat profile is already installed. Remove it in System Settings before reinstalling.\n'
	exit 0
fi

# macOS does not let command-line tools install profiles, so register the file and open the pane.
open -- "$PROFILE_FILE" || die "cannot open profile: $PROFILE_FILE"
open -- "$SETTINGS_PANE" || die 'cannot open Device Management settings'

printf '%s\n' \
	'1. In System Settings > General > Device Management, select "Brave Debloat" and click Install.' \
	'2. Quit Brave with Cmd+Q and open it again.' \
	'3. Open brave://policy and check that each policy has level "Mandatory".'
