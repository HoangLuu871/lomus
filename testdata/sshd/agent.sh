#!/bin/bash
# Stand-in for a coding agent. Shows the same on-screen cues as the real one.
# FAKE_STATE: idle, working or waiting. Echoes what it is given.
state=$(cat ~/.fake-state 2>/dev/null || echo idle)
case $state in
  working) printf '\033]2;⠂ Fix login\007'; echo '✻ Pondering… (12s · esc to interrupt)' ;;
  waiting) echo 'Do you want to proceed?'; echo ' ❯ 1. Yes'; echo '   2. No' ;;
  *) echo "$(basename "$0") ready" ;;
esac
while read -r line; do echo "got: $line"; done
