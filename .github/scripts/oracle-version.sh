#!/usr/bin/env bash
# Menentukan tag rilis berikutnya untuk HEAD: v<versi Laravel Go>-oracle.<N>,
# mis. v0.3.0-oracle.1. Versi Laravel Go = tag rilis upstream terdekat di
# riwayat HEAD (tag upstream diambil dulu, tidak didorong ke repo ini).
# N = nomor oracle tertinggi untuk versi itu + 1.
#
# Keluaran (key=value, untuk $GITHUB_OUTPUT):
#   tag=<tag baru>      kosong kalau HEAD sudah punya tag oracle
#   previous=<tag>      tag oracle sebelumnya di riwayat HEAD, atau tag upstream
#
# Dijalankan dari checkout dengan riwayat lengkap (fetch-depth: 0).
set -euo pipefail

upstream="${UPSTREAM_URL:-https://github.com/laravel/go-framework.git}"
if [ "${SKIP_UPSTREAM_FETCH:-}" != "1" ]; then
  git fetch --quiet --no-tags "$upstream" '+refs/tags/v*:refs/tags/v*'
fi

if existing=$(git tag --points-at HEAD -l 'v*-oracle.*' | head -n 1) && [ -n "$existing" ]; then
  echo "HEAD sudah bertag $existing, tidak ada rilis baru." >&2
  echo "tag="
  echo "previous=$existing"
  exit 0
fi

base=$(git describe --tags --abbrev=0 --match 'v[0-9]*' --exclude '*-*' HEAD 2>/dev/null || true)
if [ -z "$base" ]; then
  echo "::error::Tidak ada tag rilis Laravel Go di riwayat HEAD" >&2
  exit 1
fi

last=$(git tag -l "$base-oracle.*" | sed "s/^$base-oracle\.//" | grep -E '^[0-9]+$' | sort -n | tail -n 1 || true)
next=$(( ${last:-0} + 1 ))

previous=$(git tag -l 'v*-oracle.*' --merged HEAD --sort=-v:refname | head -n 1 || true)

echo "tag=$base-oracle.$next"
echo "previous=${previous:-$base}"
