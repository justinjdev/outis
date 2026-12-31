#!/bin/sh
# Copyright the Delistd contributors.
# SPDX-License-Identifier: MIT
#
# Builds dist/Outis.app: double-click to start the server and open it in the
# browser, quit it from the Dock to stop. It is signed for this Mac only.
set -eu
cd "$(dirname "$0")/.."
app=dist/Outis.app
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p dist
rm -rf "$app"

cat > "$work/outis.applescript" <<'APPLESCRIPT'
property site : "http://127.0.0.1:8080"
property serverPID : ""

on isUp()
	try
		do shell script "/usr/bin/curl -fs -m 2 " & site & "/healthz"
		return true
	end try
	return false
end isUp

on run
	set serverPID to ""
	if not isUp() then
		set binary to quoted form of (POSIX path of (path to me) & "Contents/Resources/outis")
		set logFile to "\"$HOME/Library/Logs/Outis.log\""
		set serverPID to do shell script binary & " serve --port 8080 > " & logFile & " 2>&1 & echo $!"
		repeat 40 times
			if isUp() then exit repeat
			delay 0.25
		end repeat
		if not isUp() then
			display alert "Outis could not start" message "Another program may be using port 8080. Details are in Library/Logs/Outis.log in your home folder."
			quit
			return
		end if
	end if
	open location site
end run

on reopen
	open location site
end reopen

on quit
	if serverPID is not "" then
		try
			do shell script "kill " & serverPID
		end try
		set serverPID to ""
	end if
	continue quit
end quit
APPLESCRIPT
osacompile -s -o "$app" "$work/outis.applescript"
go build -o "$app/Contents/Resources/outis" ./cmd/outis
# A schedule set up by an app from before the rename still starts this path.
ln -s outis "$app/Contents/Resources/delistd"

set="$work/icon.iconset"
mkdir "$set"
sed 's/<svg /<svg width="1024" height="1024" /; s/viewBox="0 0 34 34"/viewBox="-2 -2 38 38"/' internal/web/static/favicon.svg > "$work/icon.svg"
sips -s format png "$work/icon.svg" --out "$work/icon.png" >/dev/null
for size in 16 32 128 256 512; do
	sips -z $size $size "$work/icon.png" --out "$set/icon_${size}x$size.png" >/dev/null
	sips -z $((size * 2)) $((size * 2)) "$work/icon.png" --out "$set/icon_${size}x$size@2x.png" >/dev/null
done
rm -f "$app/Contents/Resources/Assets.car"
iconutil -c icns "$set" -o "$app/Contents/Resources/applet.icns"

plist="$app/Contents/Info.plist"
plutil -replace CFBundleIdentifier -string io.github.justinjdev.outis "$plist"
plutil -replace CFBundleName -string Outis "$plist"
plutil -remove CFBundleIconName "$plist" 2>/dev/null || true
codesign --force --deep --sign - "$app"
echo "Built $app"
