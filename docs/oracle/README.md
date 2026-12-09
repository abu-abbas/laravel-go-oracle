# Laravel Go Oracle

Fork Laravel Go (`go.laravel.com`) dengan dialect Oracle lewat [go-ora](https://github.com/sijms/go-ora), driver Go murni tanpa Instant Client. Target server: Oracle 19c ke atas, termasuk akun lama yang hanya punya password verifier 10G.

- [Rencana tahap](plan.md)
- [Lapisan dan diagram](architecture.md)
- [Branch, tag, dan rilis](releases.md)

## Cara pakai

Modul fork tetap bernama `go.laravel.com`, jadi aplikasi cukup menambahkan `replace`:

```
require go.laravel.com v0.3.0

replace go.laravel.com => github.com/abu-abbas/laravel-go-oracle v0.3.0-oracle.1
```

Daftarkan driver dan pakai URL `oracle://`:

```go
import "go.laravel.com/db/oracle"

conn, err := db.Open(db.Config{
	URL: "oracle://laravel:password@127.0.0.1:1521/FREEPDB1",
}, oracle.Driver)
```

Opsi URL:

- `timezone`: zona waktu sesi, bawaan `UTC`.
- Opsi go-ora lain (misalnya `SSL`, `TRACE FILE`) diteruskan apa adanya; opsi yang tidak dikenal go-ora ditolak saat `Open`.

Setiap koneksi baru menjalankan `alter session` untuk `time_zone`, `nls_date_format = 'YYYY-MM-DD HH24:MI:SS'`, dan format timestamp yang sejalan.

## Yang sudah jalan (tahap 1)

- Konstanta `db.Oracle`, rebind `?` ke `:1, :2, ...`, quoting identifier huruf besar (`"USERS"."NAME"`).
- `Limit`/`Offset` jadi `offset N rows fetch next M rows only`, alias tabel tanpa `as`, `InRandomOrder` lewat `dbms_random.value`, `lockForUpdate`.
- Nama kolom hasil query yang dilipat Oracle ke huruf besar dikembalikan ke huruf kecil, supaya scan ke struct tetap cocok.
- Pemetaan error ORA ke `db.Failure` (unique, foreign key, deadlock, lock timeout, nilai tidak valid, koneksi gagal/putus).
- Akun dengan verifier 10G saja sudah diuji ke Oracle XE 18c.

## Yang belum

Fitur di bawah mengembalikan error `db.ErrOracleUnsupported`, bukan SQL dialect lain:

- Insert, update, dan delete lewat query builder (pakai `Exec` dulu).
- Schema builder dan inspeksi schema (migrasi).
- `WhereDate`/`WhereTime`/`WhereYear`/`WhereMonth`/`WhereDay`, path JSON, full-text search, shared lock.

Paket lain yang memakai SQL MySQL/Postgres langsung (cache, queue, migrator lock) belum disesuaikan.

## Uji lokal

```
docker run -d --name oracle -p 1521:1521 \
  -e ORACLE_PASSWORD=password -e APP_USER=laravel -e APP_USER_PASSWORD=password \
  gvenzl/oracle-free:23-slim-faststart

LARAVEL_TEST_ORACLE_URL="oracle://laravel:password@127.0.0.1:1521/FREEPDB1" go test ./db/...
```

Oracle 23ai menolak akun yang hanya punya verifier 10G (ORA-02153). Untuk menguji akun lama, pakai `gvenzl/oracle-xe:18-slim` dengan `SQLNET.ALLOWED_LOGON_VERSION_SERVER=8`.
