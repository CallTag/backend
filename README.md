# CallTag Indonesia — Backend API & Panel Admin

Layanan REST API, mesin agregasi reputasi nomor komunitas, penyimpanan lampiran bukti moderasi, dan panel admin/moderator tersemat (`/admin`) untuk ekosistem **CallTag Indonesia**, dibangun menggunakan Go (`net/http`) dan MongoDB di bawah lisensi **GNU GPLv3**.

## Fitur Utama

- **Identifikasi & Reputasi Nomor**: normalisasi E.164 Indonesia/internasional, deteksi konteks operator/PSTN/negara, skor risiko terboboti (`PINJOL_DC`, `APK_SNIFFING`, `IMPERSONATION`, `JUDOL`, `SOCIAL_ENG`, `TELEMARKETING`, serta `INFO_TAG` berbobot 0), dan pelindungan nomor resmi terverifikasi (`verified_numbers`).
- **Laporan Komunitas & Retensi Bukti UU PDP**: validasi & re-encode JPEG tanpa EXIF (maks. 512 KiB / 2048 px), deduplikasi anti-Sybil, pembatas kuota (3/5 menit, 10/24 jam), serta pembersihan otomatis lampiran bukti (*scheduler* 6 jam): maksimal **90 hari** untuk kasus terbuka, **30 hari** setelah keputusan moderasi, dan **langsung terhapus** saat pengguna memanggil `DELETE /api/v1/me`.
- **Direktori Tag Kontak Komunitas (`contact_tags`)**: sinkronisasi batch opsional berbasis persetujuan (`POST /api/v1/contacts/sync`, `GET /api/v1/contacts/sync/status`, `DELETE /api/v1/contacts/sync`) tanpa duplikasi kontributor `(contributor_id, phone_e164)`, aman dari kebocoran PII, tidak memengaruhi skor spam, hanya tampil untuk akun masuk (`CONTACT_TAG_MIN_SAVERS`), serta perlindungan penarikan tag (`DISPUTE → ACCEPT` / `CLEAR_CONTACT_TAGS`).
- **Sanggahan (Dispute) & Sinkronisasi Delta**: pengajuan dan pelacakan sanggahan pemilik nomor (`X-Tracking-Token` + pembatas laju IP tamu), direktori darurat nasional/lokal, kanal resmi pemerintah, daftar layanan resmi & kampus (`GET /api/v1/verified-numbers`, mendukung `CAMPUS`), serta jurnal perubahan `GET /api/v1/sync/changes` untuk cache SQLite offline Android.
- **Panel Admin & Moderator Tersemat (`/admin`)**: autentikasi staf terpisah (`bcrypt` + TOTP 6 digit + cookie sesi `HttpOnly` + CSRF + `TRUSTED_PROXY_CIDRS`), antrean moderasi (`DISPUTE`, `REPORT_REVIEW`, `DANGER_REVIEW`), lightbox bukti gambar, override reputasi nomor (`ADMIN`), kurasi direktori publik, audit log append-only, ekspor bebas PII, dan tab **Keamanan & Staf** (`/admin/staff`) untuk manajemen akun staf, reset TOTP, serta ganti sandi mandiri.

## Menjalankan Secara Lokal

```bash
cp .env.example .env
APP_ENV=dev MONGOSTRING=mongodb://127.0.0.1:27017 go run .
curl -fsS http://127.0.0.1:8080/readyz
```

- `APP_ENV` wajib diisi (`dev` atau `prod`).
- Untuk demo cepat tanpa MongoDB, jalankan `APP_ENV=dev STAFF_ALLOW_MEMORY=true go run .` (data hanya tersimpan di memori).
- Jika `MONGOSTRING`/`MONGODB_URI` diisi, backend gagal memulai jika koneksi atau inisialisasi index MongoDB tidak siap.

## Menjalankan dengan Docker & Docker Compose

```bash
cp .env.example .env
# Edit .env: isi APP_ENV=prod, JWT_SECRET (>=32 byte), HASH_SALT (>=16 byte), GOOGLE_CLIENT_ID, CORS_ALLOWED_ORIGINS
docker compose up -d --build
```

Untuk menyertakan reverse proxy TLS otomatis (Caddy + Let's Encrypt) berdasarkan `deploy/Caddyfile`:

```bash
CALLTAG_DOMAIN=api.domain-anda.id docker compose --profile tls up -d --build
```

Pastikan `TRUSTED_PROXY_CIDRS` di `.env` mencakup subnet container reverse proxy (misalnya `172.16.0.0/12`) agar pembatas laju membaca IP klien asli dengan aman.

## Akun Staf Awal (`seedstaff`) & Panel `/admin`

Buat akun `ADMIN` pertama melalui CLI (kredensial dikirim lewat `stdin` atau variabel lingkungan `STAFF_SEED_*`, bukan argumen CLI):

```bash
read -rsp 'Kata sandi admin (min. 8 karakter): ' CALLTAG_ADMIN_PASSWORD && echo
printf '%s\n' 'admin' "$CALLTAG_ADMIN_PASSWORD" 'ADMIN' | \
  MONGOSTRING="mongodb://127.0.0.1:27017" DB_NAME="calltag_db" go run ./cmd/seedstaff -enroll
unset CALLTAG_ADMIN_PASSWORD
```

Setelah masuk di `/admin` menggunakan username, kata sandi, dan kode TOTP 6 digit, admin dapat menambah moderator/admin baru (sandi min. 12 karakter), mengubah peran/status aktif, atau mereset TOTP langsung dari tab **Keamanan & Staf** (`/admin/staff`). Rincian autentikasi staf tersedia di `STAFF-AUTH.md`.

## Variabel Lingkungan Utama

| Variabel | Wajib di `prod` | Keterangan |
| --- | --- | --- |
| `APP_ENV` | Ya | `dev` atau `prod` (`production`) |
| `PORT` | Tidak | Port HTTP server (bawaan `8080`) |
| `MONGOSTRING` / `MONGODB_URI` | Ya | URI koneksi MongoDB |
| `DB_NAME` | Tidak | Nama database MongoDB (bawaan `calltag_db`) |
| `JWT_SECRET` | Ya | Kunci tanda tangan JWT pengguna (minimal 32 karakter) |
| `HASH_SALT` | Ya | Salt HMAC hashing identitas perangkat/subjek (minimal 16 karakter) |
| `GOOGLE_CLIENT_ID` | Direkomendasikan | Web OAuth Client ID yang cocok dengan build Android |
| `CORS_ALLOWED_ORIGINS` | Direkomendasikan | Daftar origin diizinkan dipisah koma (kosong = `*` di lokal) |
| `TRUSTED_PROXY_CIDRS` | Jika di balik proxy | Daftar CIDR reverse proxy tepercaya untuk header `X-Forwarded-For` |
| `STAFF_ALLOW_MEMORY` | Tidak (`false`) | Izinkan penyimpanan staf di memori khusus `APP_ENV=dev` |
| `CONTACT_TAG_MIN_SAVERS` | Tidak (`1`) | Ambang minimal penyimpan unik agar tag buku kontak tampil di lookup |

## Pengujian

Jalankan seluruh unit test dan tes integrasi dengan `-race` pada instans MongoDB terisolasi (tanpa menyentuh database lokal):

```bash
go vet ./...
CALLTAG_TEST_MONGO_URI="mongodb://127.0.0.1:27029" go test -race -count=1 ./...
node --check controller/adminweb/admin.js
```

Kontrak REST API lengkap tersedia di repositori [`CallTag/apidocs`](https://github.com/CallTag/apidocs) (`openapi.json` v1.3.0).
