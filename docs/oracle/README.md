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

## Yang sudah jalan (tahap 2)

- `Insert` satu baris pakai `values`; banyak baris jadi `insert into ... select ... from dual union all select ...`, karena Oracle 19c belum punya multi-row `values`. `insert all` sengaja tidak dipakai: semua barisnya dapat id identity yang sama.
- `InsertGetID` membaca id lewat `returning "ID" into :n`. Kolom id harus bernama `id`.
- `InsertOrIgnore` menjalankan satu blok PL/SQL yang melewati baris yang kena `dup_val_on_index` (ORA-00001) dan menghitung baris yang masuk. Error lain membatalkan seluruh blok.
- `Upsert` dan `UpsertSet` jadi `merge into ... using (select ... from dual union all ...) "LARAVEL_SOURCE"`. `db.Excluded("kolom")` menunjuk `"LARAVEL_SOURCE"."KOLOM"`. Kolom unik yang ikut daftar update dengan nilai masuknya sendiri dibuang dari `update set`, karena Oracle menolak update kolom di klausa `on` (ORA-38104). Jumlah yang dikembalikan adalah baris yang di-insert ditambah baris yang di-update.
- `Update`, `Delete`, `Increment`, `Decrement`, `UpdateOrInsert`, `InsertUsing` memakai grammar bawaan.
- `InsertReturning`, `UpdateReturning`, `DeleteReturning` jalan di dalam transaksi (atau savepoint): baris di-insert satu per satu dengan `returning rowid into`, atau dikunci dulu dengan `select rowid ... for update`, lalu dibaca ulang lewat rowid. `select *` ditulis sebagai `"TABEL".*`. Urutan baris hasil update/delete mengikuti urutan baris yang dikunci.
- `Truncate` menjalankan `truncate table` lalu mengembalikan kolom identity ke 1 (`alter table ... modify (... generated ... as identity (start with 1))`), dengan jenis generated yang sama. Truncate adalah DDL, jadi transaksi yang sedang jalan ikut ter-commit.
- `WhereIn` dengan lebih dari 1000 nilai dipecah jadi `(kolom in (...) or kolom in (...))`, dan `WhereNotIn` jadi `(kolom not in (...) and kolom not in (...))`, supaya tidak kena ORA-01795. `db.In` di dalam `db.Raw` belum dipecah.
- Savepoint di Oracle tidak punya `release savepoint`, jadi transaksi bersarang tidak menjalankannya.
- Nilai `bool` disimpan sebagai `1`/`0` di kolom `NUMBER(1)` dan terbaca balik sebagai `bool`.

Perilaku yang perlu diketahui:

- Oracle menyimpan `''` sebagai `NULL`. Insert `''` ke kolom `not null` gagal dengan ORA-01400, dan update ke `''` menghasilkan `NULL`. Penanganan resminya di tahap 3.
- Satu batch `Upsert` yang memuat key unik yang sama dua kali ditolak driver sebelum SQL jalan, dengan error yang menyebut nomor kedua barisnya. Tanpa cek ini Oracle memberi ORA-30926 bila barisnya sudah ada dan ORA-00001 bila belum. Key yang berisi `db.Raw` tidak dibandingkan.

## Yang belum

Fitur di bawah mengembalikan error `db.ErrOracleUnsupported`, bukan SQL dialect lain:

- Schema builder dan inspeksi schema (migrasi).
- `WhereDate`/`WhereTime`/`WhereYear`/`WhereMonth`/`WhereDay`, path JSON (baca maupun update), full-text search, shared lock.

Paket lain yang memakai SQL MySQL/Postgres langsung (cache, queue, migrator lock) belum disesuaikan.

## Uji lokal

```
docker run -d --name oracle -p 1521:1521 \
  -e ORACLE_PASSWORD=password -e APP_USER=laravel -e APP_USER_PASSWORD=password \
  gvenzl/oracle-free:23-slim-faststart

LARAVEL_TEST_ORACLE_URL="oracle://laravel:password@127.0.0.1:1521/FREEPDB1" go test ./db/...
```

Oracle 23ai menolak akun yang hanya punya verifier 10G (ORA-02153). Untuk menguji akun lama, pakai `gvenzl/oracle-xe:18-slim` dengan `SQLNET.ALLOWED_LOGON_VERSION_SERVER=8`.
