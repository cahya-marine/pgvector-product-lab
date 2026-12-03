-- Ganti baris VALUES dengan data barang Anda. Baris di bawah adalah contoh.
-- Jalankan ulang untuk menambahkan SKU baru. SKU yang sudah ada dilewati.
-- ASIN internal dan kolom title dibuat otomatis oleh database.
-- API lokal membuat embedding secara otomatis untuk baris yang masih pending.

BEGIN;

WITH input_barang (sku, nama, kategori, deskripsi, harga_usd) AS (
    VALUES
        ('DEMO-SKU-001', 'Marine centrifugal pump 2 inch',
         'Marine_Air_Tools', 'Pompa sentrifugal kapal, sambungan 2 inci.', NULL::numeric),
        ('DEMO-SKU-002', 'Marine centrifugal pump 3 inch',
         'Marine_Air_Tools', 'Pompa sentrifugal kapal, sambungan 3 inci.', NULL::numeric),
        ('DEMO-SKU-003', 'Stainless steel bolt M12 x 50 mm',
         'Marine_Deck_Equipment', 'Baut stainless steel M12, panjang 50 mm.', NULL::numeric)
)
INSERT INTO public.master_barang (
    sku, name, category, description, price,
    family, family_key, material, material_key
)
SELECT
    upper(btrim(sku)), btrim(nama), btrim(kategori), btrim(deskripsi), harga_usd,
    '', '', '', ''
FROM input_barang
ON CONFLICT (sku) DO NOTHING
RETURNING
    id, sku, name, category, price, asin,
    CASE WHEN embedding IS NULL THEN 'pending' ELSE 'ready' END AS embedding_status;

COMMIT;
