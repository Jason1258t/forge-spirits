#!/bin/sh
# Inspect the whole candidate, including earlier pushes to the release branch.
set -eu
base=$(git merge-base "$1" HEAD)
if git diff --quiet "$base" HEAD -- . ':(exclude)frontend/**' &&
   ! git diff --quiet "$base" HEAD -- frontend; then
  echo panel
else
  echo full
fi
