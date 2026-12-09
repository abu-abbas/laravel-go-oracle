# Branch, tag, dan rilis

## Branch

- `main`: kode Laravel Go terbaru ditambah driver Oracle. Semua PR masuk ke sini.
- `upstream`: kode laravel/go-framework murni, acuan saat menarik versi baru.
- `0.3.x` dan seterusnya: branch per versi upstream bila perlu perbaikan untuk versi lama.

Menarik versi upstream baru:

```
git fetch https://github.com/laravel/go-framework.git main
git checkout upstream && git merge --ff-only FETCH_HEAD && git push origin upstream
git checkout -b chore/upstream-vX.Y.Z main && git merge upstream
```

## Tag

Pola tag: `v<versi upstream>-oracle.<N>`, misalnya `v0.3.0-oracle.1`, `v0.3.0-oracle.2`. Versi upstream diambil dari tag `v*` terakhir yang sudah ada di riwayat commit, dan `N` naik setiap rilis.

Tag dibuat otomatis oleh `.github/workflows/release.yml`:

1. Workflow `Tests` lolos untuk push ke `main` atau branch versi.
2. `.github/scripts/oracle-version.sh` menghitung tag berikutnya; commit yang sudah bertag dilewati.
3. `gh release create` membuat tag dan rilis GitHub dengan catatan perubahan dari `.github/scripts/oracle-release-notes.sh`.

Judul PR mengikuti Conventional Commits (`feat(oracle): ...`, `fix(db): ...`) dan dicek oleh `.github/workflows/pr.yml`.
