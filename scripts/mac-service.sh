#!/bin/sh
set -eu
umask 077
cd "$(dirname "$0")/.."
root=$PWD
label=local.telegram-gpt.bot
domain="gui/$(id -u)"
plist="$HOME/Library/LaunchAgents/$label.plist"
case "${1:-status}" in
  install)
    test -x "$root/bin/bot"
    mkdir -p "$HOME/Library/LaunchAgents"
    python3 - "$root" "$plist" "$label" <<'PY'
import os,plistlib,sys,tempfile
root,path,label=sys.argv[1:]
job={'Label':label,'ProgramArguments':[root+'/bin/bot'],'WorkingDirectory':root,
     'KeepAlive':True,'RunAtLoad':True,'ThrottleInterval':30,
     'EnvironmentVariables':{'PATH':root+'/.venv/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin'}}
with tempfile.NamedTemporaryFile(dir=os.path.dirname(path), delete=False) as f:
    plistlib.dump(job,f)
os.replace(f.name,path)
PY
    plutil -lint "$plist"
    if launchctl print "$domain/$label" >/dev/null 2>&1; then launchctl bootout "$domain/$label"; fi
    launchctl bootstrap "$domain" "$plist"
    ;;
  stop) launchctl bootout "$domain/$label" ;;
  start) launchctl bootstrap "$domain" "$plist" ;;
  restart) launchctl kickstart -k "$domain/$label" ;;
  status) launchctl print "$domain/$label" | grep -E 'state = |pid = |last exit code'; "$root/bin/bot" health ;;
  uninstall)
    if launchctl print "$domain/$label" >/dev/null 2>&1; then launchctl bootout "$domain/$label"; fi
    rm -f "$plist" ;;
  *) echo 'install | start | stop | restart | status | uninstall' >&2; exit 2 ;;
esac
