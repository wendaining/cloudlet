#!/bin/sh
set -eu
find scripts -name '*.mjs' -exec node --check {} \;
node --test scripts/development/*.test.mjs
node --test scripts/issue-task.test.mjs
node --test scripts/pull-request-policy.test.mjs
node --check commitlint.config.js
node --check examples/vote/counter.mjs
shellcheck .githooks/commit-msg scripts/*.sh runtimes/agent/start.sh
