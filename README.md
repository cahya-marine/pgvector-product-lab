# Lab pencarian produk dengan Go dan pgvector

## Dataset SKU barang kapal

Jalankan `make marine-lab` untuk mengambil seluruh URL produk publik Wilhelmsen
yang tercantum pada sitemap, menjalankan service lokal, membuat embedding 384
dimensi, dan mengimpor langsung ke satu tabel `master_barang`.
Data lama dipertahankan. Impor ulang memperbarui baris sumber dengan ID yang
sama tanpa membuat salinan barang pada tabel lain.

```bash
make marine-lab
# Atau lanjutkan tahap terpisah setelah unduhan selesai:
make marine-import
```

Dataset lengkap disimpan pada `data/marine/products.jsonl` dan `products.csv`.
`manifest.json` mencatat waktu pengambilan, jumlah URL, SKU unik, halaman tanpa
nomor produk, dan kegagalan. HTML tersimpan pada `data/marine/cache` agar
unduhan yang terputus bisa dilanjutkan; jalankan kembali `make marine-fetch`.
Halaman yang gagal diunduh menyebabkan proses keluar dengan error dan dataset
belum boleh diimpor. Cache tidak diperbarui otomatis; gunakan direktori output
baru untuk mengambil snapshot terbaru. Dataset tidak dimasukkan ke Git.

SKU internal memakai `WSS-` diikuti nomor produk asli pemasok. Kolom `asin`
memakai ID teknis `WSS0` + enam digit nomor produk agar sesuai skema lab;
**ini bukan ASIN Amazon**. Tabel `master_barang` juga menyimpan SKU asli,
URL sumber, waktu pengambilan, dan deskripsi lengkap. Deskripsi pada tabel
pencarian dibatasi 1.500 karakter oleh importer yang sudah ada. Harga kosong
karena katalog tidak menyediakan harga publik. Lihat sumber di
[Wilhelmsen](https://www.wilhelmsen.com/product-catalogue/).

Dataset ini mencakup katalog pemasok tersebut, bukan seluruh barang kapal di
dunia atau seluruh IMPA. Katalog IMPA lengkap tersedia melalui
[lisensi data Excel/CSV resmi](https://www.marinestoresguide.com/data-licence).
Jumlah dan kategori katalog dihitung dari tabel master yang sama. Untuk jumlah marine aktual:

```sql
SELECT count(*) FROM master_barang WHERE source = 'Wilhelmsen';
SELECT category, count(*) FROM master_barang
WHERE source = 'Wilhelmsen' GROUP BY category;
```

Lab ini bisa mengimpor **hingga 3.000.000 produk unik** dari metadata Amazon Reviews 2023 di Hugging Face. Kuota default dibagi antara Electronics, Home and Kitchen, serta Clothing, Shoes and Jewelry. `parent_asin` dipakai sebagai identitas global produk. Embedding dihitung lokal dari judul, kategori, dan cuplikan fitur atau deskripsi. Gunakan query bahasa Inggris agar sesuai dengan katalog dan model.

Rujukan [dataset Amazon Reviews 2023](https://huggingface.co/datasets/McAuley-Lab/Amazon-Reviews-2023/tree/cc1738074a1806e611755be24d10d9a7ee0926c4), [model all-MiniLM-L6-v2](https://huggingface.co/sentence-transformers/all-MiniLM-L6-v2/tree/1110a243fdf4706b3f48f1d95db1a4f5529b4d41), dan [dokumentasi pgvector](https://github.com/pgvector/pgvector).

[Master barang](#master-barang) · [Mulai cepat](#mulai-cepat) · [Lab Ranking](#lab-ranking) · [Kredensial PostgreSQL](#kredensial-postgresql) · [Skala data](#skala-data) · [Arsitektur](#arsitektur) · [API Go](#api-go) · [Benchmark](#uji-arsitektur) · [Troubleshooting](#troubleshooting)

## Mulai cepat

Butuh Docker Desktop atau Docker Engine dengan Compose V2, `make`, koneksi ke registry dan Hugging Face, serta Python 3 pada host untuk smoke test dan benchmark. Gunakan 6 vCPU, 8–12 GB RAM untuk Docker, dan 25 GB ruang bebas sebagai anggaran awal untuk lab penuh. Ukur pemakaian aktual dengan `make stats` dan `docker system df -v`.

Jalankan dari root proyek. Mulai dengan 30.000 produk untuk mengikuti tutorial dan menguji algoritma, atau pakai `TARGET=3000` untuk smoke test katalog baru.

```bash
docker compose version
make lab TARGET=30000
make stats
make smoke
```

`make lab` menjalankan service, mengimpor produk, membangun indeks, dan memublikasikan katalog. Buka [pencarian](http://127.0.0.1:8080/search) atau [Lab Arsitektur](http://127.0.0.1:8080/architecture). Jika volume sudah berisi katalog yang siap, jalankan `make up` untuk membuka UI dan API.

```bash
curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:8080/readyz
```

`/healthz` memeriksa proses API. `/readyz` baru mengembalikan HTTP 200 setelah katalog dipublikasikan dan versi model di embedder cocok.

## Swagger API

Buka [Swagger UI](http://127.0.0.1:8080/docs) atau unduh [OpenAPI JSON](http://127.0.0.1:8080/openapi.json) untuk Postman. Swagger dilayani oleh API Go dan menggunakan origin yang sama untuk **Try it out**. Aset UI ikut dalam binary.

Mulai dengan `POST /v1/items/check` untuk memeriksa draft produk. Gunakan `POST /v1/items` untuk menyimpan. Pemeriksaan bersifat opsional. Status `review` menandai saran barang serupa. Pada endpoint trace, respons berupa baris NDJSON.

## Master barang

Semua data barang disimpan satu kali di `public.master_barang`: SKU, nama, kategori,
deskripsi, harga, embedding, serta metadata sumber. `products` adalah view pencarian
yang membaca baris master dengan embedding siap; bukan tabel salinan. Migrasi
`007_master_barang.sql` menggabungkan tabel lama dalam satu transaksi dan
mempertahankan ID, SKU, serta barang manual. Endpoint `/v1/procurement/*` lama
tetap tersedia sebagai alias kompatibilitas untuk `/v1/items*`.

Halaman utama [Input barang](http://127.0.0.1:8080/) memakai field dari `master_barang`. Masukkan **judul, kategori, deskripsi dan harga (USD)**. **ASIN** mengaitkan barang dengan produk asal jika diketahui. **SKU internal** adalah kode yang dipakai dalam master barang. Data kategori disarankan dari katalog aktif dan dapat diisi jika kategorinya di luar dataset referensi.

| Di form | Kolom katalog | Disimpan pada `master_barang` |
|---|---|---|
| Judul produk | `title` | `name` |
| Kategori | `category` | `category` |
| Deskripsi | `description` | `description` |
| Harga (USD) | `price` | `price` |
| ASIN katalog opsional | `asin` | `catalog_asin` |
| SKU internal | — | `sku` |

Pemeriksaan berjalan saat form lengkap atau saat **Periksa barang** diklik. Klik **Simpan barang** segera setelah field wajib lengkap. Jika ada kecocokan di master barang, **Abaikan saran** menyembunyikan daftar dan **Tampilkan saran** membukanya kembali. Kedua tindakan mempertahankan isi draft. SKU internal harus unik. SKU berbeda boleh memakai ASIN, judul, atau spesifikasi yang sama. ASIN opsional yang diisi harus ada di katalog. **Perluas pencarian dengan kemiripan makna** menjalankan pencarian Hybrid.

Setelah **Simpan barang** berhasil, form menampilkan bukti simpan berisi judul, SKU, ID dan waktu dari PostgreSQL. Panel **Master barang** membaca ulang paling banyak 10 baris master dengan ID terbesar, termasuk ketika halaman dibuka kembali. Klik **Muat ulang** untuk melihat penyimpanan dari tab lain. Jika koneksi terputus saat menyimpan, periksa daftar dan SKU sebelum mengulang permintaan.

API `POST /v1/items` mengembalikan HTTP 201 beserta baris yang disimpan. `GET /v1/items` mengembalikan daftar dalam properti `items`. Data tersimpan di `public.master_barang` pada volume PostgreSQL yang digunakan Compose.

### Kalibrasi skor dari katalog aktif

Di halaman **Input barang**, buka **Tuning skor saran**. Bobot awal untuk judul, deskripsi, dan kategori adalah **45/50/5**. Judul memuat nama dan model, deskripsi membantu membedakan varian, dan kategori biasanya dipakai bersama banyak produk. Harga hanya menjadi informasi pembanding. Pada kategori pakaian, target seperti `for adult`, `for men`, `for women`, atau `untuk anak` membatasi kandidat sebelum SQL memilih 12 hasil. Untuk `winter clothes`, kata `winter` tetap wajib dan kata umum `clothes` juga mencakup jenis pakaian seperti `coat` dan `jacket`. Untuk `men`, `men’s`, atau `pria`, katalog harus menyebut pemakai pria dewasa pada judul atau deskripsi. Produk bertajuk wanita atau anak tidak lolos hanya karena deskripsinya menyebut pria. Label `unisex` saja belum cukup untuk memastikan usia. Untuk `for adult`, produk pria dan wanita sama-sama memenuhi syarat. ASIN yang identik mendapat prioritas di antara kandidat yang memenuhi syarat. Jika produk yang ditunjuk ASIN gagal memenuhi syarat, UI menampilkan peringatan terpisah. Produk tanpa bukti target yang diminta juga tersaring. Setiap kandidat memiliki rincian skor dan kontribusi field. Ambang prioritas tinjau adalah kebijakan manual.

Jika deskripsi memuat fitur, SQL memakai indeks teks katalog untuk mengambil hingga 48 kandidat. Pencarian umum juga menerima kandidat dalam kategori yang cocok melalui deskripsi, termasuk ketika judul pemasok berbeda. Pencarian pakaian dengan target pemakai mempertahankan syarat judul dan target, lalu mengutamakan fitur deskripsi di dalam kelompok tersebut. Maksimal 16 kata fitur unik dipakai untuk pengambilan kandidat, sedangkan penilaian berikutnya membandingkan seluruh kata fitur. API memilih 12 hasil menggunakan bobot awal. Slider mengurutkan kembali 12 hasil tersebut.

Misalnya, untuk `winter clothes` dengan deskripsi `waterproof fleece lining for men`, target pria menentukan kelayakan. Skor deskripsi menghitung berapa dari tiga kata fitur yang muncul di judul atau deskripsi katalog. Kata yang muncul di kedua kolom mendapat poin satu kali. Jika deskripsi hanya berisi target, bukti target dipakai sebagai sinyal deskripsi. Setiap kartu hasil menampilkan kata yang cocok serta kata yang belum ditemukan. Pencocokan fitur berbasis kata tidak membuktikan spesifikasi teknis produk.

**Peringkat dan confidence.** Setiap kartu di daftar master dan katalog menampilkan peringkat mulai #1 dan skor kecocokan 0–100. Skor dihitung sebagai `100 × Σ(bobot × kecocokan field) / Σ(bobot aktif)`, dibulatkan ke satu desimal. Field yang tidak diisi dikeluarkan dari penyebut. Jika seluruh bobot aktif nol, skor ditampilkan sebagai garis pisah. Skala ini mengukur kecocokan atribut, dan belum dikalibrasi sebagai probabilitas duplikat.

Daftar master mendahulukan SKU identik, kemudian ASIN identik, lalu spesifikasi identik. Daftar katalog mendahulukan ASIN identik yang lolos filter. Dalam kelompok yang sama, skor tertinggi mendapat peringkat pertama dan nilai seri mempertahankan urutan sebelumnya dari API. Pergeseran bobot langsung memperbarui kedua daftar. Buka **Rincian skor** untuk melihat kontribusi judul, deskripsi, dan kategori. Respons pemeriksaan memuat `rank`, `confidence_score`, dan `signals` pada tiap kandidat menggunakan bobot awal.

### Pgvector saat menyimpan barang

Saat pengguna menekan **Simpan**, Go mengirim judul, kategori, dan maksimal 320 karakter pertama deskripsi ke encoder MiniLM yang juga digunakan untuk katalog impor. Encoder membaca maksimal 96 token dan menghasilkan 384 angka. SKU, ASIN dan harga disimpan sebagai kolom tersendiri.

1. Jika encoder merespons dalam anggaran maksimum 600 ms, API menyimpan barang, vektor, dan versi model dalam satu INSERT. Respons HTTP 201 memuat `embedding_status: ready`.
2. Jika encoder gagal atau terlambat, INSERT tetap menyimpan barang dengan status `pending`. Worker mengambil baris yang belum memiliki vektor, termasuk barang dari sebelum migrasi. Klaim menggunakan `FOR UPDATE SKIP LOCKED` dan kedaluwarsa setelah 30 detik. Worker mengisi vektor dan versi secara atomik. Muat ulang daftar barang untuk melihat status terbaru.
3. Saat draft berikutnya diperiksa, API memprioritaskan aturan SKU, ASIN, judul, dan spesifikasi. Jika masih tersedia slot dari delapan saran master, pgvector mencari tetangga melalui jarak kosinus pada embedding versi yang sama. Kategori yang diisi dan aturan audiens pakaian membatasi kandidat. Nilai kosinus minimal **0,70** adalah ambang awal untuk saran, belum dikalibrasi pada pasangan duplikat berlabel. UI menampilkan kosinus terpisah dari confidence berbobot per kolom. Barang serupa dengan SKU baru tetap bisa disimpan.
4. Migrasi `005_procurement_vectors.sql` menambahkan indeks HNSW ke master barang. Katalog impor di `products` tidak perlu diimpor ulang. Model yang diganti memerlukan re-embedding barang lama agar kembali tercakup pada pencarian versi baru.

Periksa status di DataGrip setelah menyimpan barang:

```sql
SELECT id, sku, name, vector_dims(embedding) AS dimensi,
       embedding_version, created_at
FROM public.master_barang
ORDER BY id DESC
LIMIT 10;
```

Kolom dimensi berisi 384 setelah embedding selesai. Terapkan migrasi dan jalankan API beserta encoder dengan `docker compose up -d --build embed api`.

Klik **Kalibrasi dari database** untuk membandingkan 231 profil bobot dengan langkah 5 poin dan total bobot 100. Endpoint `POST /v1/items/calibrate` membaca sampel halaman tabel `master_barang` dengan seed tetap, lalu mengambil hingga 240 produk secara bergiliran per kategori yang muncul di sampel. API menyembunyikan ASIN, membuat draft dengan sebagian teks produk, dan mengambil hingga 96 kandidat marine sebelum menilai posisi 12 hasil teratas. Sebagian draft memindahkan kata antara judul dan deskripsi, sebagian lagi mengosongkan deskripsi.

Setiap produk menghasilkan tiga draft tanpa ASIN atau SKU pemasok. Keluarga produk ditentukan dari kategori dan tiga kata judul tanpa angka. Semua varian ukuran dari keluarga yang sama masuk kelompok yang sama; sekitar dua pertiga keluarga dipakai untuk memilih profil dengan MRR@12 tertinggi. Pada keluarga validasi, posisi pertama bernilai 1, posisi kedua ½, dan ASIN yang tidak ditemukan bernilai 0. Profil baru diterapkan jika MRR@12 mengungguli bobot awal pada kedua kelompok, tanpa menurunkan Top-1 dan Recall@12 validasi. Pengujian memerlukan setidaknya enam kasus latih dan tiga kasus validasi yang menemukan ASIN asal beserta kandidat pesaing. Jika sampel belum cukup, UI mempertahankan bobot pengguna. UI menampilkan jumlah target yang ditemukan dan skor validasi. Ukuran ini menilai pencarian ulang ASIN asal. Penilaian akurasi duplikat antar-SKU membutuhkan pasangan barang yang telah ditinjau tim pengadaan.

Bobot kalibrasi yang lolos disimpan di `catalog_state`, digunakan oleh API, dan dimuat lagi setelah restart atau halaman dibuka ulang. Slider manual hanya mengurutkan kandidat pada halaman terbuka. Menggeser slider mengurutkan ulang kandidat tanpa query tambahan. Sinyal dari draft yang kosong dikeluarkan dari penyebut. Judul dan deskripsi memakai cakupan kata bermakna setelah membuang kata penghubung umum. Pada pencarian pakaian dengan target pemakai, sinonim jenis pakaian dan bukti target di judul ikut dihitung. Kategori memakai kecocokan nama kategori. Kalibrasi berjalan atas permintaan, membaca barang dan menyimpan konfigurasi bobot, memakai satu slot diagnostik dan mengikuti `EXACT_TIMEOUT`.

Untuk memperbarui instalasi, jalankan:

```bash
docker compose up -d --build api
```

Migrasi `004_procurement_suggestions.sql` memperbarui aturan unik ASIN dan spesifikasi serta mengizinkan kolom lama kosong untuk barang katalog. Compose menjalankan migrasi sebelum API. Data katalog impor tetap dibaca dari `public.products`. Di DataGrip, akun `catalog_reader` dapat membaca keduanya. Penyimpanan memakai role `procurement_writer` dengan izin SELECT/INSERT untuk master dan UPDATE terbatas pada kolom pemrosesan embedding.

Gunakan `POST /v1/items/check` dan `POST /v1/items`:

```json
{"sku": "PROC-001", "title": "Wireless travel headphones", "category": "Electronics", "description": "Bluetooth headphones with a folding headband.", "price": "49.00"}
```

Panggilan lama bisa mengirim `name` sebagai judul. API menerima `POST /v1/items` langsung. Token tinjauan dari klien lama tetap diterima dan alasan varian bersifat opsional. PostgreSQL menjamin keunikan SKU saat dua permintaan datang bersamaan. Penyimpanan yang berhasil mengembalikan HTTP 201 dan SKU yang sudah digunakan mengembalikan HTTP 409.

## Lab Ranking

Buka [Lab Ranking](http://127.0.0.1:8080/ranking). Mulai di **Simulasi · 3 produk**. Pilih satu baris untuk melihat vektornya, ganti query untuk membandingkan skor cosine, lalu aktifkan bonus harga untuk melihat urutan sebelum dan sesudah. Angka 2D dihitung di browser dari data ilustrasi. Pilih **Uji pengaturan ini di katalog** untuk menyalin query, mode Exact, tiga kandidat, dan aturan contoh ke form pencarian aktual. Klik **Ambil kandidat** untuk menjalankannya. Tab **Coba katalog PostgreSQL** juga bisa dibuka langsung menggunakan [tautan ini](http://127.0.0.1:8080/ranking#katalog). Pencarian aktual memakai katalog terpublikasi dengan embedding 384 dimensi. Untuk belajar tanpa Docker, ekstrak seluruh ZIP lalu buka `cmd/api/web/ranking.html` langsung di browser. File langsung membuka panel tuning dengan data ilustrasi. Pilih **Simulasi · 3 produk** untuk mengikuti panduan vektor. Tombol menuju katalog memakai alamat Docker default di port 8080. Untuk memperbarui aplikasi pada instalasi yang sudah ada, jalankan dari direktori proyek:

```bash
docker compose up -d --build api
```

HTML, CSS, dan JavaScript disematkan dengan `go:embed` ke binary API saat image dibangun. Browser mengambil UI dan API dari service `api` di port yang sama. PostgreSQL dan embedder tetap dikelola oleh Compose. Perintah di atas memakai volume katalog yang ada.

**Periksa SQL di DataGrip.** Setelah pencarian aktual selesai, buka **SQL yang dijalankan PostgreSQL**. Panel menampilkan template dan parameter dari eksekusi yang menghasilkan daftar kandidat tersebut. Klik **Salin SQL untuk DataGrip** dan jalankan seluruh blok di konsol database `catalog`. Pada ANN dan Hybrid, blok ikut menetapkan pengaturan HNSW dalam transaksi read-only. Waktu di UI mencakup pengambilan koneksi dan transaksi pencarian oleh API. Hasil di konsol berisi kandidat sebelum aturan bisnis Go diterapkan.

**Di Pencarian Produk.** Aktifkan **Tuning ranking** di bawah metode pencarian, lalu klik **Cari produk**. Setelah kandidat diterima, slider **Judul** dan **Deskripsi** memperbarui urutan hasil langsung di halaman yang sama. Buka **Rincian skor** pada produk untuk melihat perpindahan posisi dan poin dari setiap kolom. Tuning mengambil hingga 50 kandidat dan mengikuti batas kandidat pada mode ANN dan Hybrid. Pencarian biasa memakai endpoint GET. Tuning memakai endpoint ranking, sedangkan perbandingan ANN vs Exact tetap mengukur retrieval.

**Tuning ranking per kolom.** Buka tab **Tuning ranking**. Slider dapat dicoba pada data ilustrasi. Isi query dan klik **Ambil kandidat** untuk mengganti ilustrasi dengan produk katalog. Geser bobot judul dan deskripsi atau pilih preset untuk melihat dua daftar urutan dengan aturan bisnis yang sama. Daftar pertama memakai bobot 0/0. Daftar kedua dihitung ulang di browser dari kandidat yang sama saat slider berubah. Poin per kolom adalah bobot maksimum dikalikan bagian kata unik query yang cocok, dibulatkan ke poin terdekat. Buka **Rincian skor** untuk melihat kata yang cocok dan poin tiap kolom. Klik **Ambil kandidat** lagi setelah mengubah query, mode, window, atau aturan bisnis. Untuk mencoba konsepnya tanpa database, buka **Coba bobot antar kolom tanpa database** di tab simulasi.

Pada body API, `"column_weights":{"title":7,"description":3}` mengatur maksimum poin masing-masing kolom. `"include_candidates":true` mengembalikan seluruh window dalam `tuning_candidates` sebagai snapshot untuk tuning, selain Top K biasa di `items`. Waktu request awal di UI berasal dari API.

**Eksperimen pertama.** Cari `wireless headphones` dengan Hybrid, window 50, dan Top K 10. Beri +5 untuk harga hingga USD 50. Tambahkan aturan kedua dengan judul memuat `refurbished` dan −8 poin. Bandingkan posisi awal dan akhir dari satu pengambilan kandidat. Jumlah kecocokan dihitung pada seluruh window. Buka detail produk untuk melihat skor retrieval, kontribusi tiap aturan, dan deskripsi tersimpan. Hapus seluruh aturan untuk menjalankan baseline.

| Lapisan | Keputusan dan konsekuensi |
|---|---|
| Retrieval PostgreSQL | Pilih Lexical, Exact, ANN, atau Hybrid. Hybrid memakai RRF untuk menggabungkan peringkat teks dan vektor. Filter wajib kategori dan harga di query string berlaku saat pengambilan kandidat. |
| Window | Pilih antara Top K dan 250 kandidat. Kandidat di luar window tidak dapat dipromosikan. Pada ANN dan Hybrid, `candidates` harus mencukupi window. UI memakai nilai terbesar antara 100 dan window untuk kedalaman retrieval. |
| Penilaian Go | Poin dasar = jumlah kandidat aktual − peringkat awal + 1. Produk menerima poin setiap aturan yang semua kondisinya cocok. Urutkan total menurun, pecahkan seri memakai peringkat awal, lalu ambil Top K. |
| Evaluasi | Lihat waktu embedding, SQL, ranking Go, total API serta perubahan posisi. Window yang lebih besar dapat mengubah hasil dan menambah waktu retrieval. Ukur relevansi terhadap penilaian manusia dan p95 dengan beban representatif sebelum memilih konfigurasi. |

Poin berbasis posisi membuat satuan boost konsisten di empat mode. Konsekuensinya, selisih skor mentah antara dua produk berurutan hilang. Misalnya, dari 50 kandidat, produk awal nomor 8 mulai dengan 43 poin. Tambahan 5 menjadikannya 48, seri dengan nomor 3 bila nomor 3 tidak mendapat tambahan. Nomor 3 tetap lebih dahulu. Jika semua kandidat menerima tambahan yang sama, urutannya tetap.

```bash
curl -sS 'http://127.0.0.1:8080/v1/search/rank?q=wireless%20headphones&mode=hybrid&limit=10&candidates=100' \
  -H 'Content-Type: application/json' \
  -d '{"window":50,"rules":[{"category":"Electronics","max_usd":50,"points":5},{"title_contains":"refurbished","points":-8}]}'
```

Setiap request menerima hingga delapan aturan. Kondisi opsional meliputi `title_contains` (substring literal), `category` (nama lengkap), serta `min_usd` dan `max_usd` (inklusif). Teks mengabaikan kapitalisasi. Harga kosong gagal memenuhi kondisi harga. Setiap aturan memerlukan minimal satu kondisi dan bilangan bulat −100 hingga +100 selain nol. Aturan bersifat per request. `matched_rules` dan `rule_match_counts` mengikuti urutan aturan yang dikirim, dengan nomor aturan mulai dari 1. `score` adalah skor asli metode retrieval. `base_points` dan `final_points` dipakai untuk menjelaskan penyesuaian. Dalam endpoint ini `timing_ms.total` juga mencakup reranking. Statistik proses menggabungkan request pencarian biasa dan ranking menurut mode retrieval.

Rujukan desain: [pgvector hybrid search](https://github.com/pgvector/pgvector#hybrid-search), [Elasticsearch rescore window](https://www.elastic.co/docs/reference/elasticsearch/rest-apis/rescore-search-results), dan [filtered functions dan bobot](https://www.elastic.co/docs/reference/query-languages/query-dsl/query-dsl-function-score-query). Algoritma poin posisi di lab merupakan pilihan implementasi lokal.

## Kredensial PostgreSQL

Kredensial bawaan **untuk lab lokal** berasal dari [compose.yaml](compose.yaml). Gunakan akun reader untuk melihat katalog melalui DBeaver, DataGrip, atau psql.

| Pengaturan | Reader untuk inspeksi | Owner untuk administrasi |
|---|---|---|
| Host dari komputer | `127.0.0.1` | `127.0.0.1` |
| Port dari komputer | `55432` | `55432` |
| Host dan port antar-container | `db:5432` | `db:5432` |
| Database | `catalog` | `catalog` |
| User | `catalog_reader` | `catalog_owner` |
| Password default | `local-reader-password` | `local-owner-password` |
| Variabel override | `PG_READER_PASSWORD` | `PG_ADMIN_PASSWORD` |
| Dipakai oleh | API dan klien SQL read-only | Migrasi, importer, dan pembangunan indeks |

```bash
psql -h 127.0.0.1 -p 55432 -U catalog_reader -d catalog -W
```

Setelah masuk, lihat jumlah produk dan beberapa contoh baris.

```sql
SELECT committed_products, seed_target, published, category_counts
FROM catalog_overview;

SELECT asin, title, category, price
FROM products
ORDER BY asin
LIMIT 5;
```

Buka **Lab Arsitektur → Dataset dan database → Tampilkan kredensial** untuk melihat konfigurasi reader aktif. Panel berjalan dari localhost dan bisa dinonaktifkan dengan `LAB_DB_CONNECTION_UI=0`. Jika menggunakan port atau password kustom, ikuti konfigurasi aktif.

Untuk instalasi baru, isi `PG_ADMIN_PASSWORD` dan `PG_READER_PASSWORD` di `.env` sebelum menjalankan Compose. Pada volume yang sudah berisi database, perubahan `PG_ADMIN_PASSWORD` juga perlu diterapkan pada role PostgreSQL yang ada dan diselaraskan dengan konfigurasi service. Variabel inisialisasi image berlaku saat direktori data masih kosong. [Dokumentasi image PostgreSQL](https://hub.docker.com/_/postgres)

## Skala data

| Target produk unik | Kegunaan |
|---:|---|
| 3.000 | Smoke test import, indeks, UI, dan API. |
| 30.000 | Belajar alur algoritma dan memeriksa filter serta skor. |
| 300.000 | Mengamati perbedaan waktu database dan recall saat katalog tumbuh. |
| 1.000.000 | Menguji recall dan throughput dengan beberapa tingkat concurrency. |
| 3.000.000 | Menguji skala penuh, waktu impor, ukuran indeks, dan p95. |

Untuk membandingkan skala dalam volume yang sama, jalankan setiap tahap secara berurutan dan ukur sebelum menambah data.

```bash
make lab TARGET=30000
make stats
make bench

make seed TARGET=300000
make index
make stats
make bench

make seed TARGET=3000000
make index
```

Target bersifat absolut. Importer membagi kuota menurut kategori dan melanjutkan dari checkpoint per shard. Ulangi `make seed TARGET=...` dengan target yang sama setelah interupsi. Pada impor awal, bahkan uji kecil bisa mengunduh satu shard Parquet penuh per kategori. Pada laju hipotetis 100 produk/detik, encoding dan impor 3 juta produk memerlukan sekitar 8 jam 20 menit, ditambah waktu unduh awal dan pembangunan indeks.

Untuk menguji ukuran yang lebih kecil ketika katalog utama sudah besar, gunakan project dan port terpisah.

```bash
COMPOSE_PROJECT_NAME=pgvector-smoke API_PORT=8081 DB_PORT=55433 make lab TARGET=3000
API_PORT=8081 make smoke
COMPOSE_PROJECT_NAME=pgvector-smoke make stop
```

`make index` membangun indeks yang belum ada atau gagal, menjalankan `ANALYZE`, dan mengaktifkan katalog untuk API. `make stop` menghentikan service dan mempertahankan volume. Pakai project name baru jika ingin mengganti urutan kategori, revisi dataset, atau versi model.

### Percepat impor 1 juta produk

Jika sudah ada impor yang berjalan, hentikan dengan Ctrl+C di terminal impor, lalu lanjutkan dengan konfigurasi baru. Impor melanjutkan checkpoint dari transaksi terakhir yang berhasil.

```bash
INGEST_INFERENCE_WORKERS=2 make seed TARGET=1000000
make index
make stats
```

Untuk instalasi baru, gunakan `INGEST_INFERENCE_WORKERS=2 make lab TARGET=1000000`. Importer mengelompokkan teks berdasarkan panjang token untuk mengurangi padding dan memakai batch penulisan hingga 384 baris. Model, dimensi vektor, dan versi embedding tetap kompatibel dengan katalog yang sudah dibuat. Sesuaikan jumlah pemanggilan model serentak dengan CPU dan RAM yang tersedia untuk Docker, lalu bandingkan `rate` pada beberapa laporan progres.

Log importer menunjukkan `embedding_s`, `database_s`, dan `shard_fetch_s` kumulatif selama proses. `estimated_remaining_min` memperkirakan sisa waktu berdasarkan laju impor yang sudah terukur. Pembangunan indeks berjalan setelah seed selesai. Jika volume sudah memiliki indeks, PostgreSQL juga memperbarui indeks ketika setiap batch dimasukkan.

## Konfigurasi

Lihat [.env.example](.env.example) untuk nilai awal. Contoh di bawah menunjukkan variabel yang sering digunakan.

| Variabel | Default | Fungsi |
|---|---|---|
| `API_PORT`, `DB_PORT` | `8080`, `55432` | Port API dan PostgreSQL pada loopback host. |
| `LAB_DB_CONNECTION_UI` | `1` | Mengaktifkan panel kredensial lokal untuk reader. |
| `TARGET`, `BATCH` | `2000000`, `384` | Target absolut dan ukuran batch importer lewat Makefile. |
| `CATEGORIES` | `Electronics,Home_and_Kitchen,Clothing_Shoes_and_Jewelry` | Nama kategori sumber dan urutan pembagian kuota. |
| `INFERENCE_BATCH`, `INGEST_INFERENCE_WORKERS` | `64`, `1` | Maksimum input per pemanggilan model dan jumlah pemanggilan serentak saat impor. |
| `INGEST_THREADS`, `SERVE_THREADS` | `4`, `2` | Thread inferensi untuk impor dan pencarian. |
| `SERVE_CONCURRENCY` | `2` | Batas request embedding serentak. |
| `PG_SHARED_BUFFERS`, `PG_SHM_SIZE` | `512MB`, `2gb` | Buffer PostgreSQL dan shared memory container. |
| `INDEX_MEMORY_MB`, `INDEX_WORKERS` | `768`, `2` | Memory budget dan worker pembangunan indeks. |
| `SEARCH_MAX_INFLIGHT`, `SEARCH_DB_CONNECTIONS` | `12`, `12` | Batas request aktif dan jumlah koneksi database. |
| `SEARCH_TIMEOUT`, `EXACT_TIMEOUT` | `3s`, `30s` | Deadline pencarian biasa dan Exact. |

Teruskan port API saat memakai Make agar perintah startup, smoke test, dan benchmark memakai alamat yang sama.

```bash
API_PORT=8081 DB_PORT=55433 make up
API_PORT=8081 make smoke
```

## Antarmuka browser

Buka [Pencarian Produk](http://127.0.0.1:8080/search) setelah `make up`. Untuk project uji dengan `API_PORT=8081`, gunakan [port 8081](http://127.0.0.1:8081/search). Halaman pencarian menampilkan status katalog selama impor. HTML, CSS, dan JavaScript ditanam dalam binary Go dan dilayani dari origin yang sama dengan API.

- **Pencarian** dimulai dengan mengetik query atau menekan contoh untuk langsung menjalankannya. Mode menjelaskan sinyal yang dipakai. Filter kategori/harga dan pengaturan lanjutan bisa dibuka sesuai kebutuhan. Jika pencarian dengan filter tidak menemukan produk, gunakan **Cari tanpa filter** untuk mengulang query yang sama.
- **Performa pencarian** menunjukkan waktu browser dari awal fetch sampai JSON terbaca. Waktu API diukur di server sebelum serialisasi respons. Waktu database mencakup akuisisi koneksi, transaksi, dan SQL. Embedding dilewati pada mode Lexical.
- **ANN vs Exact** menjalankan kedua mode berurutan dengan query dan filter yang sama. Recall membagi irisan ASIN dengan jumlah hasil Exact yang tersedia. Lakukan perbandingan saat data stabil.
- **Performa per mode** memakai maksimal 256 request sukses terakhir per mode untuk p50, p95, dan p99. Request selesai, gagal, pembatalan, dan penolakan karena kapasitas dihitung sejak proses Go mulai. Metrik ini berlaku per instance dan kembali kosong setelah restart.
- **Metrik sistem dan riwayat** membuka ringkasan runtime dan riwayat pengujian. Riwayat merekam 40 pengukuran di tab aktif dengan delapan terakhir ditampilkan. Status runtime diperbarui tiap delapan detik saat halaman terlihat dan pencarian UI sedang tidak berjalan.

Di **Dataset dan database**, jumlah produk dan target aktif dibaca dari PostgreSQL. Pilih ukuran uji untuk menyalin perintah impor yang sesuai dengan kondisi katalog saat ini.

### Belajar dan mengambil keputusan arsitektur

Panel **Under the hood** menyorot bagian SQL saat kamu memilih langkah algoritma. **Lihat SQL** memakai pembuat query yang sama dengan API dan dapat digunakan saat katalog belum siap. **Lihat execution plan** meminta estimasi PostgreSQL, atau mengeksekusi query jika **Ukur baris dan buffer aktual** diaktifkan. **Buka di trace** membawa query, mode, kategori, dan Top K yang sama ke trace langsung.

Mulai dari **Pilih cara mencari yang sesuai** untuk membaca langkah Lexical, Exact, HNSW / ANN, dan Hybrid, lalu kirim contoh ke trace. Buka [http://127.0.0.1:8080/architecture](http://127.0.0.1:8080/architecture) atau klik **Arsitektur** dari halaman pencarian. Setelah pencarian berhasil, tautan membawa query, filter, dan parameter ke lab. Isi query, pilih mode, lalu klik **Jalankan trace**. Animasi mengikuti event NDJSON yang dikirim API Go selama pencarian berlangsung. Mode Lexical melewati embedding. Klik tahap setelah selesai untuk melihat parameter yang diterima, delapan komponen pertama vektor query yang dihasilkan model, SQL berparameter, dan hasil yang dikembalikan PostgreSQL. Retrieval dan ranking dijalankan dalam satu statement, sehingga keduanya berbagi waktu DB. Grafik embedding memperlihatkan tanda dan magnitudo relatif dari delapan komponen yang diterima. Papan database menandai SQL yang disiapkan, eksekusi, dan jumlah baris hanya saat event-nya tersedia. **Putar ulang trace** memutar event yang direkam. Gunakan pengatur kecepatan atau geser posisi ke satu event. Angka waktu tetap berasal dari server.

Hasil trace menampilkan ASIN, judul, kategori, harga, skor, dan nilai deskripsi tersimpan. Deskripsi adalah gabungan fitur serta deskripsi dari metadata Amazon Reviews 2023 setelah pembersihan, maksimal 1.500 karakter. Pada ingest, judul, kategori, dan maksimal 320 karakter deskripsi menjadi input embedding sebelum pemotongan tokenizer. Kolom deskripsi yang kosong ditampilkan sebagai kosong. Katalog dan embedder harus siap untuk menjalankan trace semantik. Bagian penjelasan arsitektur masih bisa dibuka sebelum database siap.

Untuk eksperimen langsung, pilih Exact vs ANN, perbandingan `ef_search`, selektivitas filter, atau Lexical vs Hybrid. Lab mengirim tiga request reguler per varian secara berurutan dengan urutan varian bergantian. Tabel menampilkan median dari sampel sukses, jumlah hasil, serta recall terhadap Exact jika skenario relevan. Ukur p95 dan QPS dengan benchmark beban. Nilai kualitas Hybrid pada query berlabel, misalnya dengan NDCG@10.

Setelah pengukuran reguler, endpoint diagnostik menjalankan `EXPLAIN (FORMAT JSON)` untuk SQL dan parameter yang sama. Opsi actual rows dan buffers mengeksekusi ulang SQL melalui `EXPLAIN (ANALYZE, BUFFERS, TIMING OFF)`, terpisah dari pengukuran latensi. Tersedia satu slot diagnostik di tiap proses API. SQL tampil dengan placeholder, dan pohon plan memuat operator, nama indeks, estimasi, jumlah baris aktual per loop, serta data buffer yang tersedia. Estimasi cost planner bukan waktu dalam milidetik. Jangan menjumlahkan buffer node induk dan anak.

Sisipkan bukti ke draf ADR, lalu tulis keputusan, alternatif yang dipertimbangkan, dan pemicu evaluasi ulang. Catat kondisi beban serta distribusi query yang diwakili eksperimen.

## Arsitektur

```mermaid
flowchart LR
    HF["Hugging Face"] --> W["Importer batch"]
    W -->|"COPY dan checkpoint"| P["PostgreSQL + pgvector"]
    C["Klien"] --> A["API Go"]
    A -->|"Embedding query"| E["MiniLM / ONNX"]
    A -->|"Filter dan ranking"| P
```

| Bagian | Pilihan dan konsekuensinya |
|---|---|
| Importer | Membaca kolom yang diperlukan dari Parquet per batch. `COPY` ke tabel staging sementara, `INSERT ... ON CONFLICT DO NOTHING`, dan checkpoint dilakukan dalam satu transaksi. Jika gagal di tengah batch, produk dan offset batch itu ikut rollback. |
| Versi | Dataset, model, strategi pooling, dan panjang token dipatok. API mengecek versi model embedder terhadap katalog. Impor dan endpoint embedding memakai implementasi encoder yang sama. |
| Vector | `vector(384)` menyimpan float32. Indeks HNSW memakai ekspresi `embedding::halfvec(384)`. Kandidat diranking ulang dengan cosine distance float32. |
| Teks | GIN mengindeks `tsvector` bahasa Inggris. ASIN dan judul berbobot lebih tinggi dari deskripsi. Hybrid menggabungkan urutan lexical dan ANN dengan Reciprocal Rank Fusion. |
| Filter | Indeks B-tree mendukung kategori dan harga. Planner bisa memilih filter B-tree + sort untuk subset kecil. Saat memakai HNSW, iterative scan membantu ketika banyak kandidat gugur karena filter. Batas scan dapat membuat hasil kurang dari `limit`. |
| Operasional | Readiness menunggu indeks dan embedder. API memakai akun DB hanya-baca, pool dan batas request, timeout, dan shutdown teratur. Satu request exact diizinkan pada satu waktu per instance. |
| Batas lab | Docker Compose memakai satu primary PostgreSQL dan satu embedder. Keduanya merupakan titik kegagalan tunggal. Port API dipublikasikan ke localhost dan memakai konfigurasi lab. |

Pada seed pertama, API memberi HTTP 503 sampai indeks siap. Jika katalog sudah dipublikasikan, batch tambahan langsung terlihat setelah commit dan indeks dipelihara saat insert. Karena itu, untuk benchmark skala penuh gunakan volume baru, selesaikan seed dulu, lalu bangun indeks. Untuk katalog yang dilayani sambil tumbuh, hentikan perubahan data selama benchmark recall agar exact dan ANN melihat dataset yang sama.

### Alur algoritma

| Mode | Alur | Kapan dicoba |
|---|---|---|
| **Lexical** | Query → `tsquery` → cocokkan `tsvector` → urutkan dengan `ts_rank_cd`. | Nama, merek, ASIN, atau istilah yang ada di katalog. |
| **Exact** | Query → embedding 384 dimensi → hitung jarak cosine float32 untuk setiap produk yang lolos filter → Top K. | Baseline recall ANN dan subset kecil yang memenuhi batas latensi. |
| **HNSW / ANN** | Query → embedding → ambil kandidat dengan jarak halfvec → hitung ulang jarak float32 → Top K. | Katalog besar dengan target recall dan latensi yang terukur. Lihat `EXPLAIN` untuk indeks yang dipilih planner. |
| **Hybrid** | Ambil kandidat lexical dan vektor → gabungkan posisi melalui RRF `sum(1 / (60 + rank))` → Top K. | Query campuran yang memerlukan kecocokan istilah dan makna. Bandingkan relevansi dan p95 di bawah beban yang sama. |

## API Go

```bash
curl -fsS http://127.0.0.1:8080/readyz

curl -fsSG http://127.0.0.1:8080/v1/search \
  --data-urlencode 'q=wireless noise cancelling headphones for commuting' \
  --data-urlencode 'mode=hybrid' \
  --data-urlencode 'category=Electronics' \
  --data-urlencode 'max_price=150.00' \
  --data-urlencode 'limit=10'
```

| Endpoint | Kegunaan |
|---|---|
| `GET /healthz` | Cek proses HTTP Go. |
| `GET /` | UI pencarian dan observabilitas. |
| `GET /architecture` | Lab alur sistem, eksperimen A/B, plan dan draf ADR. |
| `GET /v1/search/trace` | Event NDJSON dari pencarian yang sama, termasuk hasil PostgreSQL. Memakai slot diagnostik dan tidak tercampur dengan metrik API reguler. |
| `GET /v1/search/explain` | SQL berparameter dan pohon plan dari query yang sama. Tambahkan `analyze=1` untuk data aktual. |
| `GET /v1/observability` | Jumlah produk, target dan progres per kategori, pool database, serta metrik API. |
| `POST /v1/lab/database` | Detail koneksi reader untuk panel UI di origin localhost yang sama. |
| `GET /readyz` | Cek katalog terpublikasi dan kesesuaian versi model. |
| `GET /v1/products/{asin}` | Ambil produk berdasarkan ID unik. |
| `POST /v1/search/rank?q=...` | Ranking bersyarat, penjelasan per produk, timing aktual, dan SQL kandidat yang dieksekusi. |
| `GET /v1/search?q=...` | Cari produk dan dapatkan `items` serta `timing_ms`. |

| Parameter | Nilai |
|---|---|
| `q` | 1–256 karakter setelah trim. |
| `mode` | `hybrid` (default), `ann`, `exact`, atau `lexical`. |
| `limit` | 1–50, default 10. |
| `category` | Cocok persis dengan nama kategori Hugging Face, misalnya `Home_and_Kitchen`. |
| `min_price`, `max_price` | USD inklusif. Produk dengan harga kosong tersaring jika salah satu batas dipakai. |
| `candidates` | Kandidat per cabang ANN atau hybrid. Default 100, minimal sebesar `limit`, maksimum 250. |
| `ef_search` | Ukuran pencarian awal HNSW, default 100, rentang 1–1.000. |

Skor ANN dan exact adalah cosine similarity. Lexical mengembalikan `ts_rank_cd`, dan hybrid mengembalikan skor RRF. Skala skor berlaku per mode. Saat layanan embedding bermasalah, panggilan `mode=lexical` tetap dapat berjalan selama katalog dan database tersedia.

Contoh bentuk respons dengan angka dan produk ilustratif.

```json
{
  "mode": "hybrid",
  "items": [
    {
      "asin": "B000000000",
      "title": "Example wireless headphones",
      "category": "Electronics",
      "description": "Example catalog description",
      "price_usd": 79.99,
      "score": 0.0325
    }
  ],
  "timing_ms": { "embedding": 7.2, "search_db": 9.8, "total": 18.4 }
}
```

Untuk mengikuti event langsung dan memeriksa rencana, gunakan query dan filter yang sama.

```bash
curl -fsSN -G http://127.0.0.1:8080/v1/search/trace \
  --data-urlencode 'q=wireless headphones' \
  --data-urlencode 'mode=ann' \
  --data-urlencode 'category=Electronics'

curl -fsSG http://127.0.0.1:8080/v1/search/explain \
  --data-urlencode 'q=wireless headphones' \
  --data-urlencode 'mode=ann' \
  --data-urlencode 'category=Electronics'
```

Trace mengirim satu objek JSON per baris dengan `stage`, `state`, `elapsed_ms`, dan `data` bila tersedia. Setelah stream dibuka, kegagalan muncul sebagai event `state=failed`. Request biasa mengembalikan objek `code` dan `message` saat gagal.

| Status | Penyebab umum |
|---|---|
| 400 | Query atau parameter tidak valid. |
| 404 | ASIN tidak ditemukan atau panel kredensial dinonaktifkan. |
| 403 | Permintaan kredensial berasal dari host atau origin yang berbeda. |
| 503 | Katalog, database, atau embedder belum siap, atau slot sedang penuh. |
| 504 | Pencarian melewati deadline. |

## Uji arsitektur

1. Bandingkan rencana PostgreSQL dan pemakaian buffer. Skrip memakai vektor satu produk sebagai input yang bisa diulang.

   ```bash
   docker compose exec -T db psql -X -U catalog_owner -d catalog -v ON_ERROR_STOP=1 < sql/explain.sql
   ```

2. Ukur pengaruh `ef_search` pada recall dan latensi database. Benchmark membandingkan top-K ASIN ANN terhadap exact dengan filter identik. Hasil menyertakan jumlah hasil aktual per query.

   ```bash
   python3 bench/bench.py --recall-only --ef 40
   python3 bench/bench.py --recall-only --ef 100
   python3 bench/bench.py --recall-only --ef 200
   ```

3. Naikkan concurrency dan bandingkan p95, throughput sukses, error, waktu embedding, dan waktu DB.

   ```bash
   python3 bench/bench.py --skip-recall --mode hybrid --concurrency 2 --requests 200
   python3 bench/bench.py --skip-recall --mode hybrid --concurrency 8 --requests 200
   python3 bench/bench.py --skip-recall --mode lexical --concurrency 8 --requests 200
   ```

   Benchmark memakai beban closed-loop dan mencatat latensi untuk request sukses secara terpisah dari error. Bandingkan pada hardware, dataset, dan keadaan cache yang sama. Untuk menilai relevansi hybrid, gunakan query belanja berlabel dan ukur misalnya NDCG@10. Recall ANN terhadap exact hanya mengukur kedekatan hasil vektor.

4. Interupsi seed, jalankan ulang dengan target yang sama, lalu periksa `make stats`. Ulangi `make seed TARGET=2000000` setelah sukses untuk menguji idempotensi. Amati progres indeks saat `make index` berjalan di terminal lain.

## Troubleshooting

Mulai dengan `docker compose ps -a`, `make logs`, dan `make stats`.

| Gejala | Tindakan |
|---|---|
| UI tidak bisa dibuka | Pastikan Docker aktif dan `curl -fsS http://127.0.0.1:8080/healthz` berhasil. Sesuaikan URL jika `API_PORT` berubah. |
| Katalog belum siap | Cek `seed_target` dan jumlah yang tersimpan dengan `make stats`. Selesaikan `make seed TARGET=...` lalu jalankan `make index`. |
| Embedder belum siap | Periksa `docker compose logs embed` untuk status model. Jika katalog siap, Lexical bisa dipakai untuk menguji jalur database. |
| Login PostgreSQL gagal | Cek host, port, dan akun di tabel kredensial. Jika database memakai volume lama, pastikan password role PostgreSQL cocok dengan konfigurasi aktif. |
| Target lebih rendah dari katalog yang ada | Jalankan target tersebut pada project Compose terpisah dengan port berbeda. |
| HNSW mengembalikan sedikit hasil | Periksa filter dan query plan. Bandingkan dengan Exact untuk melihat berapa produk yang memenuhi filter dan uji `ef_search` pada query yang sama. |
| Exact mencapai timeout | Uji filter yang representatif dan pakai filter yang sama untuk ANN. Untuk baseline skala besar, sesuaikan `EXACT_TIMEOUT` dan `--timeout` pada benchmark. |
| Banyak respons 503 dengan kode `busy` | Bandingkan concurrency, pool, dan slot embedding dengan konfigurasi aktif. Turunkan concurrency pengujian untuk mendapatkan titik awal. |

## Struktur kode

| Path | Isi |
|---|---|
| `cmd/api/` | HTTP server, validasi, SQL, observabilitas, dan tes Go. |
| `cmd/api/web/` | UI pencarian, Lab Arsitektur, dan replay trace. |
| `worker/` | ONNX encoder, layanan embedding, importer, dan tes metadata/checkpoint Parquet. |
| `sql/` | Skema, role database, statistik, dan rencana query. |
| `bench/` | Smoke test dan benchmark HTTP. |

Jalankan tes Go dengan `go test ./...`. Setelah image dibangun, tes Python dengan `docker compose run --rm --no-deps --entrypoint python worker -m unittest -v test_metadata`.

### Tuning dataset kapal

Migrasi `008_catalog_tuning.sql` menambahkan indeks teks yang menormalkan tanda
baca pada nama dan deskripsi, sehingga format dimensi seperti `1/2`, `2.5`, dan
`BSP-T` tetap bisa dicari ketika pemisahnya berubah. Kecocokan judul marine
memperhitungkan cakupan dan ketepatan kata agar varian dengan tambahan ukuran
atau coating tidak selalu mendapat skor judul sempurna. Ranking semantik dan
lexical mengikuti bobot yang sama; SKU identik tetap didahulukan.

`GET /v1/items/tuning` membaca bobot aktif. `POST /v1/items/calibrate` mengukur
dan menyimpan profil yang lolos validasi. Respons memuat Top-1, Recall@12,
MRR@12, jumlah profil, produk sampel, dan status penyimpanan. Ini mengukur
pencarian ulang SKU dari draft sintetis, bukan probabilitas duplikat atau
kesetaraan teknis komponen kapal.

Benchmark berulang yang membaca API form tanpa menulis barang:

```bash
python3 bench/marine_tuning.py --output /private/tmp/marine-tuning.json
```

Pengukuran lokal pada 166 draft sintetis yang sama menghasilkan Top-1
93,4% → 98,8%, Recall@12 98,8% → 100%, dan MRR@12 0,9545 → 0,9940.
Kalibrasi memakai 240 produk / 720 draft; 258 draft validasi keluarga mencapai
Top-1 98,1% dan Recall@12 100%. Bobot 45/50/5 dipertahankan karena alternatif
tidak mengunggulinya pada validasi. Laporan rinci tersimpan di
`data/marine/tuning-summary.json`, `tuning-before.json`, dan `tuning-after.json`.
Angka ini berlaku untuk pengujian sintetis tersebut, bukan jaminan semua query nyata.
