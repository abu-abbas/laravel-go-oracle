# Rencana tahap

| Tahap | Isi | Status |
| --- | --- | --- |
| 1 | Konstanta `db.Oracle`, paket `db/oracle` (go-ora, NLS, zona UTC), error ORA, rebind `:1`, quoting, limit/offset, fitur yang belum ada gagal dengan jelas, uji Oracle Free | PR ini |
| 2 | Grammar tulis: insert, update, delete, `returning ... into` untuk id, upsert lewat `merge`, `In` lebih dari 1000 nilai dipecah | Berikutnya |
| 3 | Grammar baca sisanya: `WhereDate` dan kawan-kawan (`trunc`, `extract`), union, exists, `''` sama dengan `NULL`, bool sebagai `NUMBER(1)` | |
| 4 | Schema builder dan inspeksi: `IDENTITY`, nama sampai 128 karakter, index, foreign key, `HasTable`/`HasColumn` lewat `user_tables`/`user_tab_columns`, migrator lock | |
| 5 | Paket lain yang memakai SQL langsung: cache database, queue database, session database, `laraveltest` | |
| 6 | JSON (`json_value`, `json_exists`), full-text (Oracle Text), uji seluruh suite framework ke Oracle di CI | Ditunda |

Prinsip setiap tahap:

- Fitur yang belum didukung mengembalikan `db.ErrOracleUnsupported` dengan nama fiturnya, tidak pernah jatuh ke SQL dialect lain.
- Setiap cabang Oracle punya uji SQL hasil kompilasi dan, bila menyentuh server, uji integrasi di CI (Oracle Free 23ai).
- Perubahan kecil dan dekat dengan kode upstream supaya rebase ke `upstream` mudah.
