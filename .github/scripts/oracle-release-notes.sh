#!/usr/bin/env bash
# Catatan rilis: commit (tanpa merge) sejak tag sebelumnya sampai HEAD.
#
# Pemakaian: oracle-release-notes.sh <tag sebelumnya>
set -euo pipefail

previous="${1:?tag sebelumnya wajib diisi}"
notes=$(git log --no-merges --pretty='- %s' "$previous..HEAD")
echo "Perubahan sejak $previous:"
echo
if [ -n "$notes" ]; then
  printf '%s\n' "$notes"
else
  echo "- Tidak ada perubahan kode sejak $previous."
fi
