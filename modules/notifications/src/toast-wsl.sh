#!/bin/sh
# A Windows toast from WSL, called like notify-send:
#   sh src/toast-wsl.sh [--sound] [-a APP] [-u URGENCY] [--] TITLE [BODY]
# Use it with `module.notifier.command = "sh src/toast-wsl.sh"`. The PowerShell
# program below is constant; the texts travel on stdin as base64 and enter the
# toast as text nodes, so no text can become code or markup.
# Toasts are silent, because the module has its own sound, limit and mute;
# --sound lets Windows play its sound with every toast.
set -eu
app=Kombinat
sound=silent
while [ $# -gt 0 ]; do
  case $1 in
    --sound) sound=sound; shift ;;
    -a) app=${2:?-a needs a name}; shift 2 ;;
    -u) shift; [ $# -eq 0 ] || shift ;; # Windows has no urgency of this kind
    --) shift; break ;;
    -*) printf 'toast-wsl: unknown option: %s\n' "$1" >&2; exit 2 ;;
    *) break ;;
  esac
done
if [ $# -lt 1 ] || [ $# -gt 2 ]; then
  echo 'usage: toast-wsl.sh [--sound] [-a APP] [-u URGENCY] [--] TITLE [BODY]' >&2
  exit 2
fi
ps=$(command -v powershell.exe) || ps=/mnt/c/Windows/System32/WindowsPowerShell/v1.0/powershell.exe
[ -x "$ps" ] || { echo 'toast-wsl: powershell.exe not found: this works only under WSL' >&2; exit 127; }

# No double quotes in here: the program is one argument of a Windows command line.
# The sender is Windows PowerShell itself, a name Windows already knows.
program=$(cat <<'EOF'
$ErrorActionPreference = 'Stop'
function Read-Text { [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String([Console]::In.ReadLine())) }
$sound = Read-Text; $title = Read-Text; $body = Read-Text
$manager = [Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime]
$kind = [Windows.UI.Notifications.ToastTemplateType, Windows.UI.Notifications, ContentType = WindowsRuntime]
$xml = $manager::GetTemplateContent($kind::ToastText02)
$lines = $xml.GetElementsByTagName('text')
[void]$lines.Item(0).AppendChild($xml.CreateTextNode($title))
[void]$lines.Item(1).AppendChild($xml.CreateTextNode($body))
if ($sound -ne 'sound') {
  $audio = $xml.CreateElement('audio'); $audio.SetAttribute('silent', 'true')
  [void]$xml.DocumentElement.AppendChild($audio)
}
$toast = New-Object Windows.UI.Notifications.ToastNotification $xml
$manager::CreateToastNotifier('{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe').Show($toast)
EOF
)

line() { printf '%s' "$1" | tr -d '\000-\010\013\014\016-\037' | base64 | tr -d '\n'; echo; }
cd "$(dirname "$ps")" # a Windows program cannot start in every Linux directory
{ line "$sound"; line "$app: $1"; line "${2:-}"; } |
  "$ps" -NoProfile -NonInteractive -Command "$program" >/dev/null
