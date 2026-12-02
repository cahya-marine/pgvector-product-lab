'use strict';

(() => {
  const byId = (id) => document.getElementById(id);
  const lessonInputs = [...document.querySelectorAll('[name="lesson"]')];
  const number = new Intl.NumberFormat('id-ID');
  const lessons = {
    lexical: {
      title: 'Lexical · cocokkan kata',
      summary: 'Cari produk yang memuat istilah dari query, seperti nama model atau kode produk.',
      steps: [
        ['Normalisasi teks', 'PostgreSQL membuat tsquery dari masukan, dan memakai tsvector produk dari ASIN, judul, dan deskripsi.'],
        ['Temukan kecocokan', 'Filter produk yang cocok. Planner dapat memakai indeks GIN.'],
        ['Urutkan dan batasi', 'Pakai ts_rank_cd untuk mengurutkan kecocokan teks, lalu ambil Top K.'],
      ],
      fit: 'Nama, merek, model, ASIN, dan istilah yang seharusnya muncul di katalog.',
      cost: 'Sinonim dan deskripsi kebutuhan bisa menghasilkan sedikit kecocokan.',
      test: 'Bandingkan dengan Hybrid pada query kode produk dan query deskripsi kebutuhan.',
      query: 'usb c hub',
    },
    exact: {
      title: 'Exact · hitung semua kandidat',
      summary: 'Gunakan vektor untuk mengukur kemiripan makna antara query dan setiap produk yang memenuhi filter.',
      steps: [
        ['Buat vektor query', 'MiniLM mengubah query menjadi embedding 384 dimensi.'],
        ['Ukur jarak cosine', 'Hitung jarak ke vektor float32 setiap produk yang lolos filter.'],
        ['Urutkan dan batasi', 'Ambil Top K dengan jarak terendah. Gunakan hasil ini sebagai acuan recall ANN.'],
      ],
      fit: 'Baseline untuk mengukur recall ANN atau pencarian pada subset kecil yang memenuhi target latensi.',
      cost: 'Jumlah perhitungan naik seiring banyaknya produk yang lolos filter.',
      test: 'Bandingkan waktu database dan hasil terhadap ANN memakai query dan filter yang sama.',
      query: 'wireless headphones for commuting',
    },
    ann: {
      title: 'HNSW / ANN · cari kandidat lewat indeks',
      summary: 'Persempit produk yang perlu diperiksa sebelum menghitung ulang jarak vektornya.',
      steps: [
        ['Buat vektor query', 'Gunakan model yang sama dengan embedding produk.'],
        ['Jelajahi kandidat', 'SQL mengurutkan berdasarkan jarak halfvec. Planner dapat memilih indeks graf HNSW atau jalur lain jika filter sangat selektif.'],
        ['Hitung ulang jarak', 'Urutkan kandidat dengan cosine float32, lalu ambil Top K.'],
      ],
      fit: 'Katalog besar yang membutuhkan latensi rendah dan punya target recall yang bisa diukur.',
      cost: 'Produk yang terlewat dari kumpulan kandidat tidak bisa kembali pada tahap rerank.',
      test: 'Uji recall@K terhadap Exact, cek nama indeks di plan, lalu ubah ef_search dan ukur dampaknya.',
      query: 'lightweight waterproof jacket for hiking',
    },
    hybrid: {
      title: 'Hybrid · gabungkan dua peringkat',
      summary: 'Gunakan kecocokan kata dan kemiripan makna untuk query yang membutuhkan keduanya.',
      steps: [
        ['Siapkan dua sinyal', 'Pertahankan teks query untuk Lexical dan buat embedding untuk cabang vektor.'],
        ['Ambil kandidat per cabang', 'Lexical mengurutkan dengan ts_rank_cd. Cabang ANN meranking ulang kandidat dengan cosine float32.'],
        ['Gabungkan posisi', 'Jumlahkan 1 / (60 + rank) dari tiap cabang yang menemukan produk, lalu ambil Top K.'],
      ],
      fit: 'Katalog yang melayani campuran nama model, kata kunci, dan deskripsi kebutuhan.',
      cost: 'Dua cabang menambah pekerjaan database. Peningkatan kualitas bergantung pada pola query dan kandidat yang masuk.',
      test: 'Bandingkan relevansi pada query berlabel dengan Lexical dan ANN. Periksa p95 di bawah beban yang sama.',
      query: 'sony wireless headphones for a noisy commute',
    },
  };

  function selectedMode() {
    return lessonInputs.find((input) => input.checked).value;
  }

  const sqlClues = {
    lexical: ['websearch_to_tsquery', '@@', 'ts_rank_cd'],
    exact: [null, '<=>', 'ORDER BY'],
    ann: [null, 'halfvec(384)', 'dense AS MATERIALIZED'],
    hybrid: ['websearch_to_tsquery', 'lexical AS MATERIALIZED', '1.0 / (60 + row_number()'],
  };
  const inspectForm = byId('lesson-inspect-form');
  const lessonQuery = byId('lesson-query');
  const category = byId('lesson-category');
  const status = byId('lesson-inspect-status');
  const sqlBlock = byId('lesson-sql-block');
  const planResult = byId('lesson-plan-result');
  let selectedStep = 0;
  let statement = '';
  let requestController = null;

  function drawSQL() {
    const clue = sqlClues[selectedMode()][selectedStep];
    const code = byId('lesson-sql');
    code.replaceChildren();
    if (clue && statement.includes(clue)) {
      const segments = statement.split(clue);
      segments.forEach((segment, index) => {
        if (index) {
          const mark = document.createElement('mark');
          mark.textContent = clue;
          code.append(mark);
        }
        code.append(segment);
      });
    } else {
      code.textContent = statement;
    }
    const note = clue ? `Cari ${clue} pada SQL. Placeholder seperti $1 diisi oleh API.`
      : 'API membuat embedding sebelum menjalankan SQL. Buka trace untuk melihat durasi dan contoh komponen vektor.';
    byId('lesson-sql-note').textContent = note;
  }

  function drawLesson() {
    const lesson = lessons[selectedMode()];
    for (const key of ['title', 'summary', 'fit', 'cost', 'test']) byId('lesson-' + key).textContent = lesson[key];
    const steps = lesson.steps.map(([title, description], index) => {
      const row = document.createElement('li');
      const heading = document.createElement('button');
      heading.type = 'button';
      heading.className = 'lesson-step';
      heading.setAttribute('aria-pressed', String(index === selectedStep));
      heading.textContent = title;
      heading.addEventListener('click', () => {
        selectedStep = index;
        for (const button of byId('lesson-steps').querySelectorAll('button')) {
          button.setAttribute('aria-pressed', String(button === heading));
        }
        if (statement) drawSQL();
        else if (!requestController) inspectSQL(false);
      });
      const text = document.createElement('p');
      text.textContent = description;
      row.append(heading, text);
      return row;
    });
    byId('lesson-steps').replaceChildren(...steps);
  }

  function clearInspection() {
    requestController?.abort();
    requestController = null;
    statement = '';
    sqlBlock.hidden = true;
    planResult.hidden = true;
    status.textContent = '';
  }

  function inspectorParams() {
    const query = lessonQuery.value.trim();
    lessonQuery.setCustomValidity(Array.from(query).length > 256 || !query ? 'Masukkan query 1–256 karakter.' : '');
    if (!inspectForm.reportValidity()) return null;
    const params = new URLSearchParams({ q: query, mode: selectedMode(), limit: '5' });
    if (category.value) params.set('category', category.value);
    return params;
  }

  async function inspectSQL(withPlan) {
    const params = inspectorParams();
    if (!params) return;
    requestController?.abort();
    planResult.hidden = true;
    const controller = new AbortController();
    requestController = controller;
    const actual = withPlan && byId('lesson-analyze').checked;
    const path = withPlan ? '/v1/search/explain' : '/v1/search/sql';
    if (actual) params.set('analyze', '1');
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(withPlan && params.get('mode') === 'exact' ? 310000 : 70000)]);
    status.textContent = withPlan ? 'Meminta plan dari PostgreSQL…' : 'Memuat SQL dari API…';
    try {
      const response = await fetch(path + '?' + params, { signal });
      const data = await response.json();
      if (!response.ok) throw new Error(withPlan ? traceError(data) : data.message);
      if (controller.signal.aborted) return;
      statement = data.sql_template;
      sqlBlock.hidden = false;
      drawSQL();
      if (withPlan) {
        planResult.replaceChildren(drawPlan(lessons[params.get('mode')].title, data, null, false));
        planResult.hidden = false;
      }
      status.textContent = withPlan ? (actual ? 'Plan aktual tersedia.' : 'Estimasi planner tersedia.') : 'SQL dari pembuat query API.';
    } catch (error) {
      if (!controller.signal.aborted) {
        status.textContent = withPlan
          ? `Plan belum tersedia. ${error.message} Kamu tetap bisa membuka SQL.`
          : `Gagal memuat SQL. ${error.message}`;
      }
    } finally {
      if (requestController === controller) requestController = null;
    }
  }

  const initial = new URLSearchParams(location.search);
  for (const input of lessonInputs) {
    if (input.value === initial.get('mode')) input.checked = true;
    input.addEventListener('change', () => {
      selectedStep = 0;
      clearInspection();
      drawLesson();
    });
  }
  lessonQuery.value = initial.get('q') || lessons[selectedMode()].query;
  category.value = initial.get('category') || '';
  inspectForm.addEventListener('input', () => {
    lessonQuery.setCustomValidity('');
    clearInspection();
  });
  inspectForm.addEventListener('submit', (event) => {
    event.preventDefault();
    inspectSQL(false);
  });
  byId('lesson-plan').addEventListener('click', () => inspectSQL(true));
  byId('lesson-try').addEventListener('click', () => {
    const params = inspectorParams();
    if (!params) return;
    const field = byId('journey-mode');
    if (field.disabled) {
      location.hash = 'alur';
      byId('journey-play').focus();
      return;
    }
    const form = byId('journey-form');
    form.reset();
    field.value = params.get('mode');
    field.dispatchEvent(new Event('change'));
    const input = byId('journey-query');
    input.value = params.get('q');
    form.elements.namedItem('category').value = params.get('category') || '';
    form.elements.namedItem('limit').value = params.get('limit');
    location.hash = 'alur';
    byId('journey-play').focus();
  });
  drawLesson();

  async function copyField(input, status) {
    try {
      await navigator.clipboard.writeText(input.value);
      status.textContent = 'Disalin.';
    } catch {
      input.select();
      status.textContent = 'Teks dipilih. Gunakan pintasan salin.';
    }
  }

  const size = byId('dataset-size');
  const command = byId('dataset-command');
  const commandStatus = byId('dataset-command-status');
  let currentCount = null;
  let currentCatalog = null;

  function updateCommand() {
    const selected = Number(size.value);
    command.value = 'make lab TARGET=' + selected;
    const guidance = byId('dataset-guidance');
    const categories = currentCatalog?.categories || [];
    const quota = Math.floor(selected / (categories.length || 1));
    const remainder = selected % (categories.length || 1);
    const overQuota = categories.some((category, index) =>
      (currentCatalog.category_counts?.[category] ?? 0) > quota + Number(index < remainder));
    if (currentCount > selected || overQuota) {
      guidance.textContent = 'Target ini di bawah jumlah yang sudah tersimpan, secara total atau per kategori. Perintah ini membuka katalog terpisah di port 8081.';
      command.value = 'COMPOSE_PROJECT_NAME=catalog-' + selected + ' API_PORT=8081 DB_PORT=55433 ' + command.value;
    } else {
      guidance.textContent = 'Uji tiap ukuran setelah impor dan indeks selesai. Target yang lebih besar melanjutkan impor dari checkpoint.';
    }
    commandStatus.textContent = 'Jalankan perintah di terminal dari folder proyek.';
  }
  size.addEventListener('change', updateCommand);
  byId('copy-dataset-command').addEventListener('click', () => copyField(command, commandStatus));
  updateCommand();

  document.addEventListener('catalog-status', (event) => {
    const catalog = event.detail;
    currentCatalog = catalog;
    currentCount = catalog?.committed_products ?? null;
    const target = catalog?.seed_target;
    const progress = byId('dataset-progress');
    byId('dataset-count').textContent = Number.isFinite(currentCount) ? number.format(currentCount) : '—';
    byId('dataset-target').textContent = Number.isFinite(target) ? number.format(target) : '—';
    progress.hidden = !(Number.isFinite(currentCount) && Number.isFinite(target) && target > 0);
    if (!progress.hidden) {
      progress.max = target;
      progress.value = currentCount;
    }
    const status = byId('dataset-status');
    if (!Number.isFinite(currentCount)) status.textContent = 'Status database belum tersedia.';
    else if (target && currentCount < target) status.textContent = 'Target belum tercapai. Jalankan kembali impor jika proses berhenti.';
    else if (!catalog.published) status.textContent = currentCount ? 'Produk tersimpan. Jalankan make index untuk memublikasikan katalog.' : 'Katalog masih kosong.';
    else status.textContent = 'Katalog siap diuji.';
    updateCommand();
  });

  const dbToggle = byId('show-db-connection');
  const dbPanel = byId('db-connection');
  const dbStatus = byId('db-connection-status');
  const password = byId('db-password');
  const psql = byId('db-psql');

  dbToggle.addEventListener('click', async () => {
    if (!dbPanel.hidden) {
      dbPanel.hidden = true;
      password.value = '';
      dbToggle.textContent = 'Tampilkan kredensial';
      dbToggle.setAttribute('aria-expanded', 'false');
      dbStatus.textContent = '';
      return;
    }
    dbToggle.disabled = true;
    try {
      const response = await fetch('/v1/lab/database', {
        method: 'POST', headers: { 'X-CatalogLab-Local': '1' }, signal: AbortSignal.timeout(3500),
      });
      if (!response.ok) {
        dbStatus.textContent = response.status === 403 ? 'Buka CatalogLab melalui localhost untuk melihat kredensial.'
          : 'Kredensial lokal belum tersedia. Periksa LAB_DB_CONNECTION_UI dan versi API.';
        return;
      }
      const data = await response.json();
      for (const [id, key] of [['db-host', 'host'], ['db-port', 'port'], ['db-name', 'database'], ['db-user', 'user']]) {
        byId(id).textContent = data[key];
      }
      password.value = data.password;
      const shellQuote = (value) => "'" + value.replaceAll("'", "'\\''") + "'";
      psql.value = `psql -h ${data.host} -p ${data.port} -U ${shellQuote(data.user)} -d ${shellQuote(data.database)} -W`;
      dbPanel.hidden = false;
      dbToggle.textContent = 'Sembunyikan kredensial';
      dbToggle.setAttribute('aria-expanded', 'true');
      dbStatus.textContent = '';
    } catch {
      dbStatus.textContent = 'API lokal belum dapat dihubungi.';
    } finally {
      dbToggle.disabled = false;
    }
  });
  byId('copy-db-password').addEventListener('click', () => copyField(password, dbStatus));
  byId('copy-db-psql').addEventListener('click', () => copyField(psql, dbStatus));
})();
