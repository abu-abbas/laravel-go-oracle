# Lapisan dan diagram

```mermaid
flowchart TD
    App[Aplikasi Laravel Go] --> Builder[db query builder<br/>query.go, read.go, write.go, json.go]
    App --> Schema[schema builder<br/>schema.go, schema_grammar.go]
    Builder --> Dialect[db.Dialect<br/>Postgres, MySQL, MariaDB, SQLite, Oracle]
    Schema --> Dialect
    Dialect -->|Oracle| Grammar[cabang Oracle<br/>rebind :1, quoting huruf besar,<br/>offset/fetch, dbms_random, decode]
    Dialect -->|belum didukung| Unsupported[db.ErrOracleUnsupported]
    Grammar --> DB[db.DB / database/sql]
    DB --> Driver[db/oracle.Driver<br/>Schemes, Open, Failure, Code]
    Driver --> Session[alter session<br/>time_zone, nls_date_format]
    Driver --> Lower[nama kolom ke huruf kecil]
    Driver --> GoOra[go-ora v2<br/>thin, tanpa Instant Client]
    GoOra --> Server[(Oracle 19c+ / 23ai<br/>termasuk verifier 10G)]
```

## Alur query

1. Builder menyusun SQL dengan placeholder `?` dan identifier mentah.
2. `dialect.go` menulis identifier sebagai `"USERS"."NAME"` dan mengganti `?` menjadi `:1, :2, ...`.
3. `read.go` menulis batas baris sebagai `offset N rows fetch next M rows only`.
4. `db/oracle` membuka koneksi lewat go-ora, menjalankan `alter session` sekali per koneksi, dan membungkus hasil query supaya nama kolom kembali huruf kecil.
5. Error dari server dipetakan ke `db.Failure` lewat kode ORA.

## Kenapa identifier huruf besar

Oracle melipat nama tanpa kutip ke huruf besar. Tabel yang dibuat dengan `create table users (...)` bernama `USERS`. Dengan menulis identifier dalam kutip dan huruf besar, query builder cocok dengan tabel yang dibuat tanpa kutip, yang merupakan kebiasaan umum di skema Oracle.
