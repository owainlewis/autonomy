#!/bin/sh
set -eu
printf '%s\n' 'First synthetic line'
/bin/sleep 2
printf '%s\n' 'Last synthetic line' >&2
